"""The Environment controller (agentplane/controlplane/environments) reconciles state and optional workspace
PVCs, workload registrations and Pod or VM incarnations for Environments using their referenced Identities."""

from __future__ import annotations

from collections.abc import Iterable
from dataclasses import dataclass, replace

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import Role, RoleBinding, RolePolicyRule, ServiceAccount, k8s
from constructs import Construct
from google.protobuf.duration_pb2 import Duration
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor

from agentplane.controlplane.environments import config_pb2
from agentplane.identity.auth import delegation_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    ENVIRONMENT_CONTROLLER_URI,
    POLICY_CONTROLLER_URI,
    RUNTIME_PROXY_URI,
    SESSIONS_URI,
)
from cluster.cdk8s import cilium
from cluster.cdk8s.agentplane import (
    actions,
    app as app_component,
    egress,
    environment_pod,
    environment_service,
    environment_service_grants,
    environment_vm,
    policy_controller,
    runtime_gateway,
    session_dispatcher,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment, ExposedServiceKey
from cluster.cdk8s.agentplane.service_workload import ServiceWorkload
from cluster.cdk8s.agentplane.subjects import ServiceAccountRef
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.monitoring import mimir
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, NetworkPolicy
from cluster.cdk8s.service_ref import Pods, Port
from cluster.cdk8s.settings_file import SettingsFile

NAME = environment_service.NAME
CONFIG_FILE_ENV = "AGENTPLANE_ENVIRONMENTS_CONFIG_FILE"
_METRICS_PORT = Port(name="metrics", number=8080)
_CONTROLLER_METRICS = Port(name="metrics", number=8084)
_DATABASE_CONNECTIONS = 4
_HEALTH_PORT = 8081
# Delegation covers every EnvironmentService Action method; these are the methods it covers besides those.
_ENVIRONMENT_SERVICE_DELEGATED_METHODS = ("/agentplane.environments.v1.EnvironmentService/WatchEnvironment",)
OPERATOR_SERVICE_CALLERS = frozenset({APP_URI})
# Service requesters whose sends may wake an Environment: the App, Action-attributed sends (the Actions
# broker grant), and the Session Dispatcher's own mailbox notices.
WAKE_SERVICE_CALLERS = frozenset({APP_URI, ACTIONS_URI, SESSIONS_URI})


@dataclass(frozen=True)
class EnvironmentServiceAuthority:
    """The service identity grants for the EnvironmentService receiver."""

    service_readers: frozenset[str]
    service_managers: frozenset[str]
    volume_managers: frozenset[str]
    direct_creators: frozenset[str]
    service_deleters: frozenset[str]
    service_operators: frozenset[str]
    wake_service_callers: frozenset[str]
    wake_executors: frozenset[str]
    service_delegation: delegation_pb2.ServiceDelegation | None


def environment_service_authority(
    env: Environment,
    *,
    operator_service_callers: frozenset[str],
    wake_service_callers: frozenset[str],
    delegate_to_actions: bool,
) -> EnvironmentServiceAuthority:
    """Compose EnvironmentService admission. The service checks Identity grants for Environment
    and Volume mutations, and separately checks delegated admin authority."""
    environments = ExposedServiceKey.ENVIRONMENTS in env.actions.exposed_services
    return EnvironmentServiceAuthority(
        # The Session Dispatcher reads its Environment inventory, bindings and inbox tags here; the Policy Controller reads
        # the Environments its Environment grants and registrations name.
        service_readers=frozenset({APP_URI, SESSIONS_URI, POLICY_CONTROLLER_URI}),
        service_managers=frozenset({APP_URI}),
        volume_managers=env.volume_managers,
        direct_creators=env.direct_creators,
        service_deleters=env.service_deleters,
        service_operators=operator_service_callers,
        wake_service_callers=wake_service_callers,
        # The Session Dispatcher reserves its wake budget, then asks WakeEnvironment to wake.
        wake_executors=frozenset({SESSIONS_URI}),
        service_delegation=(
            delegation_pb2.ServiceDelegation(
                tool_hosts=environments,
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


class ControllerResources(Construct):
    """Controller credentials, metrics and policies for the shared workload."""

    def __init__(
        self, scope: Construct, id: str, env: Environment, *, crossplane_provider_agentplane: Pods | None
    ) -> None:
        super().__init__(scope, id)
        self.env = env
        self.authority = platform_authority(env)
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
            uri=ENVIRONMENT_CONTROLLER_URI,
        )
        workload_tls.certificate(
            prerequisites,
            "proxy",
            env,
            name="environments-runtime-proxy-client-workload",
            secret_name="environments-runtime-proxy-client-workload-tls",
            uri=RUNTIME_PROXY_URI,
        )

        environments_scope = Construct(self, "environments")
        controller = session_dispatcher.sessions_service(namespace).pods.selector
        metrics = _CONTROLLER_METRICS
        k8s.KubeService(
            environments_scope,
            "controller-metrics",
            metadata=k8s.ObjectMeta(name="environments-metrics", namespace=namespace, labels=environments.labels),
            spec=k8s.ServiceSpec(selector=controller, ports=[metrics.k8s_service_port()]),
        )

    def add_platform_resources(self) -> None:
        """Add the scoped receiver network policy and metrics scrape."""
        namespace = self.env.namespace
        environments = environment_service.environments_service(namespace)
        environment_callers = [
            egress.proxy(namespace).pods,
            session_dispatcher.sessions_service(namespace).pods,
            policy_controller.tls_service(namespace).pods,
        ]
        if self.env.app is not None:
            environment_callers.append(app_component.service(namespace).pods)
        if self.authority.service_delegation is not None:
            environment_callers.append(actions.service(namespace).pods)
        shared = session_dispatcher.sessions_service(namespace)
        callers = [*environment_callers, environment_pod.pods(namespace), runtime_gateway.service(namespace).pods]
        for caller in callers:
            name = f"embedded-api-client-{caller.selector['app.kubernetes.io/name']}"
            NetworkPolicy(
                self,
                name,
                metadata=ApiObjectMetadata(name=name, namespace=namespace),
                endpoint_selector=caller.selector,
                egress=[shared.egress()],
            )
        if self.crossplane_provider_agentplane is not None:
            callers.append(self.crossplane_provider_agentplane)
        NetworkPolicy(
            self,
            "embedded-api",
            metadata=ApiObjectMetadata(name="embedded-api", namespace=namespace),
            endpoint_selector=shared.pods.selector,
            ingress=[caller.admit(shared.pod_port) for caller in callers],
        )
        runtime = environment_pod.pods(namespace)
        port = environment_pod.ENVIRONMENT_RUNTIME_SERVICE_PORT
        NetworkPolicy(
            self,
            "embedded-controller",
            metadata=ApiObjectMetadata(name="embedded-controller", namespace=namespace),
            endpoint_selector=shared.pods.selector,
            ingress=[cilium.SCRAPERS.admit(_CONTROLLER_METRICS.number)],
            egress=[EgressRule.to_endpoints(runtime.cilium, port)],
        )
        NetworkPolicy(
            self,
            "embedded-runtime",
            metadata=ApiObjectMetadata(name="embedded-runtime", namespace=namespace),
            endpoint_selector=runtime.selector,
            ingress=[shared.pods.admit(port)],
        )
        ServiceMonitor(
            self,
            "service-monitor",
            metadata=ApiObjectMetadata(name="controlplane", namespace=namespace),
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
            # Update adds and removes the Environment owner reference; patch backfills the durable
            # state-volume layout record on an older controller-owned claim; delete tears a
            # deleted Environment's claims down.
            RolePolicyRule(
                resources=[custom_resource("", "persistentvolumeclaims")],
                verbs=["get", "list", "watch", "create", "update", "patch", "delete"],
            ),
            # A VM Environment's VM, kept halted while it is stopped, and the VMI it reads status from.
            RolePolicyRule(
                resources=[custom_resource("kubevirt.io", "virtualmachines")],
                verbs=["get", "list", "watch", "create", "update", "delete"],
            ),
            RolePolicyRule(
                resources=[custom_resource("kubevirt.io", "virtualmachineinstances")], verbs=["get", "list", "watch"]
            ),
            # Each Environment's launch ConfigMap (its identity and storage scope), kept current while it lives.
            RolePolicyRule(
                resources=[custom_resource("", "configmaps")],
                verbs=["get", "list", "watch", "create", "patch", "delete"],
            ),
            # Resolve the caller's ServiceAccount for SVID revocation.
            RolePolicyRule(resources=[custom_resource("", "serviceaccounts")], verbs=["get", "list", "watch"]),
            # Records its own Events, and watches those about Environment Pods for what a starting one waits on.
            RolePolicyRule(
                resources=[custom_resource("", "events")], verbs=["get", "list", "watch", "create", "patch"]
            ),
        ],
    )
    RoleBinding(
        scope, "role-binding", metadata=ApiObjectMetadata(name=role_name, namespace=namespace), role=role
    ).add_subjects(service_account)

    placement_role = k8s.KubeClusterRole(
        scope,
        "placement-role",
        metadata=k8s.ObjectMeta(name=f"{namespace}-{role_name}-placement"),
        rules=[
            k8s.PolicyRule(api_groups=[""], resources=["persistentvolumes"], verbs=["get"]),
            k8s.PolicyRule(api_groups=[""], resources=["nodes"], verbs=["list"]),
        ],
    )
    k8s.KubeClusterRoleBinding(
        scope,
        "placement-role-binding",
        metadata=k8s.ObjectMeta(name=placement_role.name),
        role_ref=k8s.RoleRef(api_group="rbac.authorization.k8s.io", kind=placement_role.kind, name=placement_role.name),
        subjects=[k8s.Subject(kind="ServiceAccount", name=service_account.name, namespace=namespace)],
    )


def platform_authority(env: Environment) -> EnvironmentServiceAuthority:
    return environment_service_authority(
        env,
        operator_service_callers=OPERATOR_SERVICE_CALLERS,
        wake_service_callers=WAKE_SERVICE_CALLERS,
        delegate_to_actions=environment_service_delegation_actor(env) is not None,
    )


def mount_settings(
    scope: Construct,
    env: Environment,
    workload: ServiceWorkload,
    authority: EnvironmentServiceAuthority,
    runtime_proxy_readers: Iterable[str],
) -> None:
    namespace = env.namespace
    client = workload_tls.mount_client_certificate(scope, container=workload.container, name="environments")
    proxy_client = workload_tls.mount_client_certificate(
        scope, container=workload.container, name="environments-runtime-proxy"
    )
    direct_grants = environment_service_grants.direct_method_grants(
        readers=authority.service_readers,
        managers=authority.service_managers,
        volume_managers=authority.volume_managers,
        volume_provisioners=env.volume_provisioners,
        direct_creators=authority.direct_creators,
        deleters=authority.service_deleters,
        operators=authority.service_operators,
        wake_executors=authority.wake_executors,
        storage_pool_writers=env.storage_pool_writers,
        identity_binders=env.identity_binders,
    )
    serving = config_pb2.EnvironmentService(
        policy_namespace=namespace,
        service_caller_methods=config_pb2.ServiceCallerMethods(
            callers={
                caller: config_pb2.ServiceCallerMethods.Grant(methods=names) for caller, names in direct_grants.items()
            }
        ),
        service_operators=sorted(authority.service_operators),
        wake_service_callers=sorted(authority.wake_service_callers),
        service_delegation=authority.service_delegation,
        runtime_proxy=config_pb2.RuntimeProxy(
            runner_security=proxy_client.mtls(),
            liveness_timeout=Duration(seconds=30),
            identity_executor=(
                config_pb2.RuntimeProxy.IdentityExecutor(
                    # New Executor RPCs require a separate grant review.
                    service_delegation=(
                        delegation_pb2.ServiceDelegation(
                            actors=[delegation_pb2.ServiceDelegator(spiffe_id=CENTRAL_SAMPLER_URI)],
                            methods=[
                                "/agentplane.executor.Executor/OpenSession",
                                "/agentplane.executor.Executor/StartProcess",
                                "/agentplane.executor.Executor/ReadProcess",
                                "/agentplane.executor.Executor/WriteProcess",
                                "/agentplane.executor.Executor/SignalProcess",
                                "/agentplane.executor.Executor/TerminateProcess",
                                "/agentplane.executor.Executor/GetFileMetadata",
                                "/agentplane.executor.Executor/OpenFile",
                                "/agentplane.executor.Executor/ReadFile",
                                "/agentplane.executor.Executor/CloseFile",
                            ],
                        )
                        if env.central_sampler is not None
                        else None
                    ),
                    process_delegation=(
                        delegation_pb2.ServiceDelegation(tool_hosts=True)
                        if ExposedServiceKey.PROCESSES in env.actions.exposed_services
                        else None
                    ),
                )
                if ExposedServiceKey.EXECUTOR in env.actions.exposed_services
                else None
            ),
            readers=sorted(runtime_proxy_readers),
            controller_callers=[ENVIRONMENT_CONTROLLER_URI],
        ),
        runtime_catalog=env.runtime_catalog,
        environment_ownership_duration=env.environment_ownership.duration,
        environment_writer_timeout=env.environment_ownership.writer_timeout,
        watch_write_timeout=Duration(seconds=5),
        minimum_idle_suspend_after=env.minimum_idle_suspend_after,
        resource_metrics=(
            config_pb2.ResourceMetrics(
                url=f"{mimir.GATEWAY_URL}/prometheus",
                request_timeout=Duration(seconds=3),
                max_sample_age=Duration(seconds=150),
            )
            if env.resource_metrics_enabled
            else None
        ),
    )
    environments_settings = config_pb2.Settings(
        environment_service=serving,
        policy_service=peertls_config_pb2.PolicyServicePeer(
            target=policy_controller.tls_service(namespace).authority,
            tls=client.client_tls(POLICY_CONTROLLER_URI, client_uri=ENVIRONMENT_CONTROLLER_URI),
        ),
        runner_gateway_tls=client.client_tls(environment_service.server_uri(), client_uri=ENVIRONMENT_CONTROLLER_URI),
        runner_security=client.mtls(),
        # The Environment controller SVID maps to the `environment` claim kind in claim_owner_kinds (policy_controller.py).
        identity_claims=config_pb2.IdentityClaims(
            enabled=config_pb2.IdentityClaims.Enabled(
                request_timeout=Duration(seconds=5), sync_interval=Duration(seconds=60)
            )
        ),
        namespace=namespace,
        metrics_bind_address=f":{_CONTROLLER_METRICS.number}",
        health_probe_bind_address=f":{_HEALTH_PORT}",
        runtime_watch_heartbeat_timeout=env.runtime_watch_heartbeat_timeout,
        quiesce_timeout=env.quiesce_timeout,
        lifecycle_gateway_target=runtime_gateway.service(namespace).authority,
        pod_setup_config_map=environment_pod.POD_SETUP_NAME,
        pod_node_selector_allowlist=env.pod_node_selector_allowlist,
        vm_setup_config_map=environment_vm.SETUP_NAME if env.vm_environments else None,
        record_store=config_pb2.RecordStore(database_max_connections=_DATABASE_CONNECTIONS),
    )
    SettingsFile(
        scope,
        "settings",
        metadata=ApiObjectMetadata(name="controlplane-environments-settings", namespace=namespace),
        content=yaml_config(environments_settings),
        path="/etc/agentplane-environments/config.yaml",
    ).mount_into(workload.container, env=CONFIG_FILE_ENV)
