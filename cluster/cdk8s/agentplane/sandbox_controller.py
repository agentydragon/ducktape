"""The Sandbox Controller (agentplane/environments) reconciles state and optional workspace
PVCs, workload registrations and Pod or VM incarnations for Sandboxes using their referenced Identities."""

from __future__ import annotations

from collections.abc import Iterable, Set
from dataclasses import dataclass, replace

from cdk8s import ApiObjectMetadata, Duration as CdkDuration, Size
from cdk8s_plus_34 import (
    ContainerResources,
    Cpu,
    CpuResources,
    EnvValue,
    MemoryResources,
    Role,
    RoleBinding,
    RolePolicyRule,
    ServiceAccount,
    k8s,
)
from constructs import Construct
from google.protobuf.duration_pb2 import Duration
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor

from agentplane.environments import config_pb2
from agentplane.identity.auth import delegation_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    GATEWAY_RUNTIME_PROXY_URI,
    GATEWAY_SESSIONS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
)
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import (
    actions,
    app as app_component,
    database,
    egress,
    environment_sandbox,
    environment_service,
    policy_controller,
    runner_gateway,
    runtime_gateway,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_workload import ServiceWorkload, add_service_workload
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.monitoring import mimir
from cluster.cdk8s.probes import http_probe
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = environment_service.NAME
CONFIG_FILE_ENV = "AGENTPLANE_ENVIRONMENTS_CONFIG_FILE"
DATABASE_URL_ENV = "AGENTPLANE_ENVIRONMENTS_DATABASE_URL"
_METRICS_PORT = Port(name="metrics", number=8080)
_EMBEDDED_METRICS = Port(name="metrics", number=8084)
_HEALTH_PORT = 8081
_ENVIRONMENT_SERVICE = "/agentplane.environments.v1.EnvironmentService/"
_ENVIRONMENT_SERVICE_DELEGATED_METHODS = (
    f"{_ENVIRONMENT_SERVICE}ListEnvironments",
    f"{_ENVIRONMENT_SERVICE}GetEnvironment",
    f"{_ENVIRONMENT_SERVICE}WatchEnvironment",
    f"{_ENVIRONMENT_SERVICE}ResumeEnvironment",
)
OPERATOR_SERVICE_CALLERS = frozenset({APP_URI})
# Service requesters whose sends may wake a Sandbox: the App, Action-attributed sends (the Actions
# broker grant), and the Session Dispatcher's own mailbox notices.
WAKE_SERVICE_CALLERS = frozenset({APP_URI, ACTIONS_URI, GATEWAY_SESSIONS_URI})


@dataclass(frozen=True)
class EnvironmentServiceAuthority:
    """The service identity grants for the EnvironmentService receiver."""

    service_readers: frozenset[str]
    service_managers: frozenset[str]
    service_launchers: frozenset[str]
    service_operators: frozenset[str]
    wake_service_callers: frozenset[str]
    wake_executors: frozenset[str]
    service_delegation: delegation_pb2.ServiceDelegation | None


def environment_service_authority(
    env: Environment,
    *,
    launchers: Iterable[ServiceAccountRef],
    operator_service_callers: frozenset[str],
    wake_service_callers: frozenset[str],
    delegate_to_actions: bool,
) -> EnvironmentServiceAuthority:
    """Compose only the EnvironmentService slice of the Gateway's existing grants."""
    # orchestration_v1 launches Environments and reads every one an Action addresses.
    orchestration = (
        frozenset({ACTIONS_URI})
        if ServiceAccountRef(namespace=env.namespace, name=actions.NAME) in launchers
        else frozenset()
    )
    action_service_profiles = (
        frozenset({ACTIONS_URI}) if "environment_service" in actions.service_profile_peers(env) else frozenset()
    )
    return EnvironmentServiceAuthority(
        # The Session Dispatcher reads its Sandbox inventory, bindings and inbox tags here; the Policy Controller reads
        # the Environments its launcher grants, Sandbox grants and registrations name.
        service_readers=frozenset({APP_URI, GATEWAY_SESSIONS_URI, POLICY_CONTROLLER_URI})
        | orchestration
        | action_service_profiles,
        service_managers=frozenset({APP_URI}),
        service_launchers=orchestration,
        service_operators=operator_service_callers
        | (
            frozenset({ACTIONS_URI})
            if (actions.ENVIRONMENTS_GROUP, "resume") in actions.service_profile_actions(env)
            else frozenset()
        ),
        wake_service_callers=wake_service_callers,
        # The Session Dispatcher reserves its wake budget, then asks WakeEnvironment to wake.
        wake_executors=frozenset({GATEWAY_SESSIONS_URI}),
        service_delegation=(
            delegation_pb2.ServiceDelegation(
                actors=(delegation_pb2.ServiceDelegator(spiffe_id=ACTIONS_URI),),
                methods=_ENVIRONMENT_SERVICE_DELEGATED_METHODS,
            )
            if delegate_to_actions
            else None
        ),
    )


def environment_service_delegation_actor(env: Environment) -> ServiceAccountRef | None:
    """The Action account allowed to forward caller Identity to the Environment Service."""
    if not actions.environment_service_delegation_enabled(env):
        return None
    return ServiceAccountRef(namespace=env.namespace, name=actions.NAME)


_DEFAULT_MEMORY_REQUEST = Size.mebibytes(64)
_DEFAULT_MEMORY_LIMIT = Size.mebibytes(256)
# Per replica: the Sandbox record reads and writes, and the leader's reconciles.
_DATABASE_CONNECTIONS = 4
_STARTUP_PERIOD_SECONDS = 5
# migrate.Run allows two minutes to connect and two to migrate; /healthz answers only after both.
_STARTUP_FAILURE_THRESHOLD = 60


def _add_controller_workload(
    scope: Construct,
    env: Environment,
    *,
    endpoint: ServiceRef,
    environment_endpoint: ServiceRef,
    image: str,
    placement: node_scheduling.Placement | None,
    registry_secret_name: str | None,
    memory_request: Size,
    memory_limit: Size | None,
    service_account: ServiceAccount,
    database_url: EnvValue,
) -> ServiceWorkload:
    workload = add_service_workload(
        scope,
        env,
        serves=[environment_endpoint, endpoint],
        create_service=not env.route_environment_api,
        container=endpoint.name,
        image=image,
        extra_ports=[Port(name="health", number=_HEALTH_PORT).container_port()],
        env_variables={DATABASE_URL_ENV: database_url},
        # Allow the manager's 50s graceful shutdown to drain the elected writer.
        termination_grace=CdkDuration.seconds(60),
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
            cpu=CpuResources(request=Cpu.millis(10)), memory=MemoryResources(request=memory_request, limit=memory_limit)
        ),
        placement=placement,
        telemetry_enabled=True,
        registry_secret_name=registry_secret_name,
        service_account=service_account,
        go_memory_limit=True,
    )

    # Preserve the OpenTelemetry service identity across the deployment rename.
    workload.container.env.add_variable("OTEL_SERVICE_NAME", EnvValue.from_value("sandbox-controller"))
    return workload


class SandboxController(Construct):
    """The controller's Deployment and RBAC; fleet network policy and metrics are added separately."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        environments_image: str,
        authority: EnvironmentServiceAuthority,
        runtime_proxy_readers: Iterable[str],
        database_url: EnvValue,
        template_writers: Set[str],
        crossplane_provider_agentplane: Pods | None,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        """The controller uses its SVID; callers choose the fixture or production Runtime-proxy readers.
        `template_writers` write the templates Sandboxes name; `crossplane_provider_agentplane` is admitted to the
        RPC port, where the provider runs."""
        super().__init__(scope, id)
        self.env = env
        self.authority = authority
        self.crossplane_provider_agentplane = crossplane_provider_agentplane
        namespace = env.namespace
        environments = environment_service.environments_service(namespace)
        prerequisites = Construct(self, "environments-prerequisites")
        workload_tls.certificate(
            prerequisites,
            "serving",
            env,
            name="environments-client-workload",
            secret_name="environments-client-workload-tls",
            uri=SANDBOX_CONTROLLER_URI,
        )
        workload_tls.certificate(
            prerequisites,
            "proxy",
            env,
            name="environments-runtime-proxy-client-workload",
            secret_name="environments-runtime-proxy-client-workload-tls",
            uri=GATEWAY_RUNTIME_PROXY_URI,
        )

        environments_scope = Construct(self, "environments")
        if not env.embed_environment_controller:
            account = ServiceAccount(
                prerequisites,
                "account",
                metadata=ApiObjectMetadata(name=environments.name, namespace=namespace),
                automount_token=True,
            )
            add_rbac(prerequisites, account, namespace, role_name=environments.name)
            environments_workload = _add_controller_workload(
                environments_scope,
                env,
                endpoint=replace(environments, port=_METRICS_PORT),
                environment_endpoint=environments,
                image=environments_image,
                placement=placement,
                registry_secret_name=registry_secret_name,
                memory_request=memory_request,
                memory_limit=memory_limit,
                service_account=account,
                database_url=database_url,
            )
            mount_settings(
                environments_scope, env, environments_workload, authority, runtime_proxy_readers, template_writers
            )

        if env.route_environment_api:
            if not env.embed_environment_api:
                raise ValueError("Environment traffic requires embedded API readiness")
            controller = (
                runner_gateway.sessions_service(namespace).pods.selector
                if env.embed_environment_controller
                else environments_workload.deployment.match_labels
            )
            metrics = _EMBEDDED_METRICS if env.embed_environment_controller else _METRICS_PORT
            k8s.KubeService(
                environments_scope,
                "controller-metrics",
                metadata=k8s.ObjectMeta(name="environments-metrics", namespace=namespace, labels=environments.labels),
                spec=k8s.ServiceSpec(selector=controller, ports=[metrics.k8s_service_port()]),
            )
            k8s.KubeService(
                environments_scope,
                "management",
                metadata=k8s.ObjectMeta(name=environments.name, namespace=namespace),
                spec=k8s.ServiceSpec(
                    selector=runner_gateway.sessions_service(namespace).pods.selector,
                    ports=[environments.k8s_service_port()],
                ),
            )

    def add_platform_resources(self) -> None:
        """Add the scoped receiver network policy and metrics scrape."""
        namespace = self.env.namespace
        environments = environment_service.environments_service(namespace)
        environment_callers = [
            egress.proxy(namespace).pods,
            *([] if self.env.embed_environment_controller else [environments.pods]),
            runner_gateway.sessions_service(namespace).pods,
            policy_controller.tls_service(namespace).pods,
        ]
        if self.env.app is not None:
            environment_callers.append(app_component.service(namespace).pods)
        if self.authority.service_delegation is not None:
            environment_callers.append(actions.service(namespace).pods)
        if not self.env.embed_environment_controller:
            inbound = [
                cilium.SCRAPERS.admit(_METRICS_PORT.number),
                *(caller.admit(environments.pod_port) for caller in environment_callers),
            ]
            outbound = [
                cilium.dns_egress(),
                EgressRule.to_entities(Entity.KUBE_APISERVER),
                environments.egress(),
                policy_controller.tls_service(namespace).egress(),
                database.egress(self.env),
                EgressRule.to_endpoints(
                    environment_sandbox.pods(namespace).cilium, environment_sandbox.ENVIRONMENT_RUNTIME_SERVICE_PORT
                ),
            ]
            if self.env.resource_metrics_enabled:
                outbound.append(mimir.GATEWAY.egress())
            NetworkPolicy(
                self,
                "environments-network-policy",
                metadata=ApiObjectMetadata(name=environments.name, namespace=namespace),
                endpoint_selector=environments.pods.selector,
                ingress=[
                    *inbound,
                    environment_sandbox.pods(namespace).admit(environments.pod_port),
                    *(
                        []
                        if self.crossplane_provider_agentplane is None
                        else [self.crossplane_provider_agentplane.admit(environments.pod_port)]
                    ),
                ],
                egress=outbound,
            )
            for caller in [*environment_callers, environment_sandbox.pods(namespace)]:
                NetworkPolicy(
                    self,
                    f"environments-client-{caller.selector['app.kubernetes.io/name']}",
                    metadata=ApiObjectMetadata(
                        name=f"environments-client-{caller.selector['app.kubernetes.io/name']}", namespace=namespace
                    ),
                    endpoint_selector=caller.selector,
                    egress=[environments.egress()],
                )
        if self.env.embed_environment_api:
            # Keep both paths open for pinned connections and traffic rollback.
            embedded = replace(environments, pods=runner_gateway.sessions_service(namespace).pods)
            callers = [
                *environment_callers,
                environment_sandbox.pods(namespace),
                runtime_gateway.service(namespace).pods,
            ]
            for caller in callers:
                name = f"embedded-api-client-{caller.selector['app.kubernetes.io/name']}"
                NetworkPolicy(
                    self,
                    name,
                    metadata=ApiObjectMetadata(name=name, namespace=namespace),
                    endpoint_selector=caller.selector,
                    egress=[embedded.egress()],
                )
            if self.crossplane_provider_agentplane is not None:
                callers.append(self.crossplane_provider_agentplane)
            NetworkPolicy(
                self,
                "embedded-api",
                metadata=ApiObjectMetadata(name="embedded-api", namespace=namespace),
                endpoint_selector=embedded.pods.selector,
                ingress=[caller.admit(embedded.pod_port) for caller in callers],
            )
            if self.env.embed_environment_controller:
                runtime = environment_sandbox.pods(namespace)
                port = environment_sandbox.ENVIRONMENT_RUNTIME_SERVICE_PORT
                NetworkPolicy(
                    self,
                    "embedded-controller",
                    metadata=ApiObjectMetadata(name="embedded-controller", namespace=namespace),
                    endpoint_selector=embedded.pods.selector,
                    ingress=[cilium.SCRAPERS.admit(_EMBEDDED_METRICS.number)],
                    egress=[EgressRule.to_endpoints(runtime.cilium, port)],
                )
                NetworkPolicy(
                    self,
                    "embedded-runtime",
                    metadata=ApiObjectMetadata(name="embedded-runtime", namespace=namespace),
                    endpoint_selector=runtime.selector,
                    ingress=[embedded.pods.admit(port)],
                )
        ServiceMonitor(
            self,
            "service-monitor",
            metadata=ApiObjectMetadata(name="sandbox-controller", namespace=namespace),
            spec=replace(environments, port=_METRICS_PORT).service_monitor_spec(),
        )


def add_rbac(scope: Construct, service_account: ServiceAccount, namespace: str, *, role_name: str) -> None:
    role = Role(
        scope,
        "role",
        metadata=ApiObjectMetadata(name=role_name, namespace=namespace),
        rules=[
            RolePolicyRule(
                resources=[custom_resource("", "pods")], verbs=["get", "list", "watch", "create", "update", "delete"]
            ),
            RolePolicyRule(resources=[custom_resource("", "pods/proxy")], verbs=["get"]),
            # Update adds and removes the Sandbox owner reference; patch backfills the durable
            # state-volume layout record on an older controller-owned claim; delete tears a
            # deleted Sandbox's claims down.
            RolePolicyRule(
                resources=[custom_resource("", "persistentvolumeclaims")],
                verbs=["get", "list", "watch", "create", "update", "patch", "delete"],
            ),
            # A VM Sandbox's VM, kept halted while it is stopped, and the VMI it reads status from.
            RolePolicyRule(
                resources=[custom_resource("kubevirt.io", "virtualmachines")],
                verbs=["get", "list", "watch", "create", "update", "delete"],
            ),
            RolePolicyRule(
                resources=[custom_resource("kubevirt.io", "virtualmachineinstances")], verbs=["get", "list", "watch"]
            ),
            # Each Sandbox's launch ConfigMap (its identity and bootstrap), kept current while it lives.
            RolePolicyRule(
                resources=[custom_resource("", "configmaps")],
                verbs=["get", "list", "watch", "create", "patch", "delete"],
            ),
            # Resolve the caller's ServiceAccount for SVID revocation.
            RolePolicyRule(resources=[custom_resource("", "serviceaccounts")], verbs=["get", "list", "watch"]),
            # Controller-runtime leader election reads, creates, and updates its coordination Lease.
            RolePolicyRule(
                resources=[custom_resource("coordination.k8s.io", "leases")], verbs=["get", "create", "update"]
            ),
            # Records its own Events, and watches those about Sandbox Pods for what a starting one waits on.
            RolePolicyRule(
                resources=[custom_resource("", "events")], verbs=["get", "list", "watch", "create", "patch"]
            ),
        ],
    )
    RoleBinding(
        scope, "role-binding", metadata=ApiObjectMetadata(name=role_name, namespace=namespace), role=role
    ).add_subjects(service_account)


def platform_authority(env: Environment) -> EnvironmentServiceAuthority:
    return environment_service_authority(
        env,
        launchers=actions.orchestration_callers(env),
        operator_service_callers=OPERATOR_SERVICE_CALLERS,
        wake_service_callers=WAKE_SERVICE_CALLERS,
        delegate_to_actions=environment_service_delegation_actor(env) is not None,
    )


PLATFORM_TEMPLATE_WRITERS = frozenset({CROSSPLANE_PROVIDER_AGENTPLANE_URI})


def mount_settings(
    scope: Construct,
    env: Environment,
    workload: ServiceWorkload,
    authority: EnvironmentServiceAuthority,
    runtime_proxy_readers: Iterable[str],
    template_writers: Set[str],
    *,
    embedded: bool = False,
) -> None:
    namespace = env.namespace
    environments = environment_service.environments_service(namespace)
    client = workload_tls.mount_client_certificate(scope, container=workload.container, name="environments")
    proxy_client = workload_tls.mount_client_certificate(
        scope, container=workload.container, name="environments-runtime-proxy"
    )
    if not embedded:
        workload_tls.mount_trust_bundle(scope, workload.container)
    serving = config_pb2.EnvironmentService(
        rpc=client.spiffe_listener(environments.port.number),
        policy_namespace=namespace,
        service_readers=sorted(authority.service_readers),
        service_managers=sorted(authority.service_managers),
        service_launchers=sorted(authority.service_launchers),
        service_operators=sorted(authority.service_operators),
        wake_service_callers=sorted(authority.wake_service_callers),
        wake_executors=sorted(authority.wake_executors),
        service_delegation=authority.service_delegation,
        runtime_proxy=config_pb2.RuntimeProxy(
            runner_security=proxy_client.mtls(),
            readers=sorted(runtime_proxy_readers),
            controller_callers=[SANDBOX_CONTROLLER_URI],
        ),
        runtime_catalog=env.runtime_catalog,
        resource_metrics=(
            config_pb2.ResourceMetrics(
                url=f"{mimir.GATEWAY_URL}/prometheus",
                request_timeout=Duration(seconds=3),
                max_sample_age=Duration(seconds=150),
            )
            if env.resource_metrics_enabled
            else None
        ),
        # Rendered only when set, like the other opt-in keys.
        independent_volume_defaults=env.independent_volume_defaults or None,
        template_writers=sorted(template_writers),
    )
    environments_settings = config_pb2.Settings(
        environment_service=serving,
        policy_service=peertls_config_pb2.PolicyServicePeer(
            target=policy_controller.tls_service(namespace).authority,
            tls=client.client_tls(POLICY_CONTROLLER_URI, client_uri=SANDBOX_CONTROLLER_URI),
        ),
        runner_gateway_tls=client.client_tls(SANDBOX_CONTROLLER_URI, client_uri=SANDBOX_CONTROLLER_URI),
        runner_security=client.mtls(),
        # The Sandbox Controller SVID maps to the `sandbox` claim kind in claim_owner_kinds (policy_controller.py).
        identity_claims=config_pb2.IdentityClaims(
            enabled=config_pb2.IdentityClaims.Enabled(
                request_timeout=Duration(seconds=5), sync_interval=Duration(seconds=60)
            )
        ),
        namespace=namespace,
        metrics_bind_address=f":{_EMBEDDED_METRICS.number}"
        if embedded and env.embed_environment_controller
        else ("0" if embedded else f":{_METRICS_PORT.number}"),
        health_probe_bind_address=f":{_HEALTH_PORT}",
        runner_gateway_target=environments.authority,
        lifecycle_gateway_target=runtime_gateway.service(namespace).authority,
        record_store=config_pb2.RecordStore(database_max_connections=_DATABASE_CONNECTIONS),
    )
    SettingsFile(
        scope,
        "settings",
        metadata=ApiObjectMetadata(
            name="sessions-environments-settings" if embedded else "environments-settings", namespace=namespace
        ),
        content=yaml_config(environments_settings),
        path="/etc/agentplane-environments/config.yaml",
    ).mount_into(workload.container, env=CONFIG_FILE_ENV)
