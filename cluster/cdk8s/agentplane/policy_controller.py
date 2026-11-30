"""The Policy Controller workload: it deletes expired PolicyBindings and keeps the native
RoleBindings and ClusterRoleBindings their Kubernetes rules expand to. Its RBAC is rendered by
policy_controller_rbac.py and binding_delegation.py.
"""

from __future__ import annotations

from collections.abc import Set
from pathlib import Path

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import ContainerResources, Cpu, CpuResources, EnvValue, MemoryResources
from constructs import Construct
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec

from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    EGRESS_PROXY_URI,
    GATEWAY_SESSIONS_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    MCP_EDGE_URI,
    NOTIFICATIONS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    ServerTLSListener,
)
from agentplane.policy_controller.settings import ClaimOwnerKind, IdentityStore, Settings
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import database, workload_tls
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.cert_manager.cluster_ca import WORKLOAD_ISSUER
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.probes import http_probe
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = "policy-controller"
_LABELS = {"app.kubernetes.io/name": NAME}
_IMAGE = "git.allegedly.works/ducktape-ci/agentplane-policy-controller"
_HEALTH_PORT = 8081
_TLS_PORT = 8083
# How long a PolicyBinding may outlive its expiresAt before it alerts: the controller deletes it
# within seconds, so this is the controller being down or its deletes failing.
_OVERDUE_SECONDS = 300
# Per replica, and the service holds no other database connections.
_DATABASE_CONNECTIONS = 8
_BINDING_SWEEP_INTERVAL_SECONDS = 60
_STARTUP_PERIOD_SECONDS = 5
# migrate.Run allows two minutes to connect and two to migrate; /healthz answers only after both.
_STARTUP_FAILURE_THRESHOLD = 60


_DEFAULT_MEMORY_REQUEST = Size.mebibytes(64)
_DEFAULT_MEMORY_LIMIT = Size.mebibytes(256)


def metrics(namespace: str) -> ServiceRef:
    return ServiceRef(
        name=NAME, port=Port(name="metrics", number=8080), pods=Pods(namespace=namespace, labels=tuple(_LABELS.items()))
    )


def tls_service(namespace: str) -> ServiceRef:
    return ServiceRef(
        name=NAME,
        port=Port(name="grpc-tls", number=_TLS_PORT),
        pods=Pods(namespace=namespace, labels=tuple(_LABELS.items())),
    )


class PolicyController(Construct):
    """The controller's workload and service; fleet policy and monitoring are added separately."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        accounts_namespace: str,
        workload_namespaces: Set[str],
        database_url: EnvValue,
        identity_store: IdentityStore,
        identity_provider: Pods | None,
        crossplane_provider_agentplane: Pods | None,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = "forgejo-images-creds",
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        super().__init__(scope, id)
        self.env = env
        namespace = env.namespace
        endpoint = metrics(namespace)
        grpc_tls_service = tls_service(namespace)
        settings = Settings(
            policy_namespace=namespace,
            subject_namespaces=frozenset({namespace}),
            accounts_namespace=accounts_namespace,
            metrics_bind_address=f":{endpoint.port.number}",
            health_probe_bind_address=f":{_HEALTH_PORT}",
            grpc_tls=ServerTLSListener(
                listen=f":{grpc_tls_service.pod_port}",
                cert_file=Path(workload_tls.CERT_FILE),
                key_file=Path(workload_tls.KEY_FILE),
                client_ca_file=Path(workload_tls.TRUST_BUNDLE_FILE),
            ),
            workload_issuer=WORKLOAD_ISSUER.name,
            # policy_controller_rbac.py grants the issuer the same namespaces.
            workload_namespaces=workload_namespaces,
            # The Session Dispatcher reads as the gateway Sessions SVID, its only client certificate.
            reader_services=frozenset(
                {
                    ACTIONS_URI,
                    APP_URI,
                    EGRESS_PROXY_URI,
                    GATEWAY_SESSIONS_URI,
                    HISTORY_SERVICE_URI,
                    LLM_INGRESS_URI,
                    MCP_EDGE_URI,
                    NOTIFICATIONS_URI,
                    SANDBOX_CONTROLLER_URI,
                }
            ),
            # The Action Service's orchestration_v1 launcher creates, binds and rolls back launch
            # Identities through PolicyService.
            writer_services=frozenset({ACTIONS_URI, APP_URI}),
            # Each owner claims the Identities its objects name; the Dispatcher uses the gateway Sessions SVID.
            # The methods answer UNIMPLEMENTED until identity_store is database.
            claim_owners={
                SANDBOX_CONTROLLER_URI: ClaimOwnerKind.SANDBOX,
                GATEWAY_SESSIONS_URI: ClaimOwnerKind.SESSION,
                MCP_EDGE_URI: ClaimOwnerKind.CONNECTION,
            },
            identity_store=identity_store,
            database_max_connections=_DATABASE_CONNECTIONS,
            binding_sweep_interval_seconds=_BINDING_SWEEP_INTERVAL_SECONDS,
            # The Crossplane Identity provider declares and withdraws Identity records; nothing else.
            declaration_services=frozenset()
            if crossplane_provider_agentplane is None
            else frozenset({CROSSPLANE_PROVIDER_AGENTPLANE_URI}),
        )
        self.crossplane_provider_agentplane = crossplane_provider_agentplane
        settings_file = SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name="policy-controller-settings", namespace=namespace),
            content=yaml_config(settings),
            path="/etc/agentplane-policy-controller/config.yaml",
        )
        workload = add_service_workload(
            self,
            env,
            serves=[endpoint, grpc_tls_service],
            container="policy-controller",
            image=f"{_IMAGE}:unset",
            extra_ports=[Port(name="health", number=_HEALTH_PORT).container_port()],
            env_variables={Settings.database_url_env: database_url},
            startup=http_probe(
                "/healthz",
                port=_HEALTH_PORT,
                initial_delay_seconds=0,
                period_seconds=_STARTUP_PERIOD_SECONDS,
                failure_threshold=_STARTUP_FAILURE_THRESHOLD,
            ),
            readiness=http_probe("/readyz", port=_HEALTH_PORT, initial_delay_seconds=3),
            liveness=http_probe("/healthz", port=_HEALTH_PORT, initial_delay_seconds=10, period_seconds=30),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(10)),
                memory=MemoryResources(request=memory_request, limit=memory_limit),
            ),
            placement=placement,
            telemetry_enabled=True,
            registry_secret_name=registry_secret_name,
        )
        workload_tls.service_certificate(self, env, container=workload.container, name=NAME, uri=POLICY_CONTROLLER_URI)
        settings_file.mount_into(workload.container, env=Settings.config_file_env)
        self.account = workload.account

    def add_platform_resources(self) -> None:
        """Add fleet network policy, scraping and expiry alert."""
        namespace = self.env.namespace
        endpoint = metrics(namespace)
        NetworkPolicy(
            self,
            "network-policy",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            endpoint_selector=endpoint.pods.selector,
            ingress=[
                cilium.SCRAPERS.admit(endpoint.pod_port),
                Pods(namespace=namespace, labels=()).admit(tls_service(namespace).pod_port),
                *(
                    []
                    if self.crossplane_provider_agentplane is None
                    else [self.crossplane_provider_agentplane.admit(tls_service(namespace).pod_port)]
                ),
            ],
            egress=[cilium.dns_egress(), EgressRule.to_entities(Entity.KUBE_APISERVER), database.egress(namespace)],
        )
        ServiceMonitor(
            self,
            "service-monitor",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            spec=endpoint.service_monitor_spec(),
        )
        # kube-state-metrics reports every PolicyBinding's expiresAt (monitoring/stack.py), so this
        # fires even while the controller is down.
        PrometheusRule(
            self,
            "prometheus-rule",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            spec=PrometheusRuleSpec(
                groups=[
                    group(
                        NAME,
                        [
                            Rule.alert(
                                "AgentplanePolicyBindingExpiryOverdue",
                                f'time() - kube_customresource_agentplane_policybinding_expires_at{{namespace="{namespace}"}}'
                                f" > {_OVERDUE_SECONDS}",
                                labels={"severity": "warning"},
                                summary="PolicyBinding {{ $labels.name }} still grants after its expiresAt",
                                description=(
                                    "The Policy Controller deletes a PolicyBinding at its expiresAt; this one has "
                                    "outlived it, so its grants are still live. Check the agentplane-policy-controller "
                                    "Deployment and its logs."
                                ),
                            )
                        ],
                    )
                ]
            ),
        )
