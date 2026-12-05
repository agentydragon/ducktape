"""The Sandbox Controller (agentplane/environments) reconciles state and optional workspace
PVCs, WorkloadCredentials and Pod or VM incarnations for Sandboxes using their referenced Identities."""

from __future__ import annotations

from collections.abc import Iterable
from dataclasses import dataclass, replace

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import (
    ContainerResources,
    Cpu,
    CpuResources,
    DeploymentStrategy,
    EnvValue,
    MemoryResources,
    Role,
    RoleBinding,
    RolePolicyRule,
    ServiceAccount,
)
from constructs import Construct
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor

from agentplane.crd_group import GROUP
from agentplane.environments.settings import (
    EnvironmentService,
    IdentityClaimsEnabled,
    RecordStore,
    RuntimeProxy,
    Settings,
)
from agentplane.identity.auth.delegation import ServiceDelegation, ServiceDelegator
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    GATEWAY_RUNTIME_PROXY_URI,
    GATEWAY_SESSIONS_URI,
    MTLS,
    NOTIFICATIONS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    PolicyServicePeer,
    ServiceSPIFFEID,
)
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import (
    actions,
    app as app_component,
    central_sampler,
    database,
    egress,
    environment_sandbox,
    environment_service,
    notifications,
    policy_controller,
    runner_gateway,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_workload import ServiceWorkload, add_service_workload
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.probes import http_probe
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = environment_service.NAME
_METRICS_PORT = Port(name="metrics", number=8080)
_HEALTH_PORT = 8081
_ENVIRONMENT_SERVICE = "/agentplane.environments.v1.EnvironmentService/"
_ENVIRONMENT_SERVICE_DELEGATED_METHODS = (
    f"{_ENVIRONMENT_SERVICE}ListEnvironments",
    f"{_ENVIRONMENT_SERVICE}GetEnvironment",
    f"{_ENVIRONMENT_SERVICE}WatchEnvironment",
    f"{_ENVIRONMENT_SERVICE}ResumeEnvironment",
)
OPERATOR_SERVICE_CALLERS = frozenset({APP_URI})
# Service requesters whose sends may wake a Sandbox: the App and Notifications, Action-attributed sends (the Actions
# broker grant), and the Session Dispatcher's own mailbox notices.
WAKE_SERVICE_CALLERS = frozenset({APP_URI, NOTIFICATIONS_URI, ACTIONS_URI, GATEWAY_SESSIONS_URI})


@dataclass(frozen=True)
class EnvironmentServiceAuthority:
    """The service identity grants for the EnvironmentService receiver."""

    service_readers: frozenset[ServiceSPIFFEID]
    service_managers: frozenset[ServiceSPIFFEID]
    service_launchers: frozenset[ServiceSPIFFEID]
    service_operators: frozenset[ServiceSPIFFEID]
    wake_service_callers: frozenset[ServiceSPIFFEID]
    wake_executors: frozenset[ServiceSPIFFEID]
    service_delegation: ServiceDelegation | None


def environment_service_authority(
    env: Environment,
    *,
    launchers: Iterable[ServiceAccountRef],
    operator_service_callers: frozenset[ServiceSPIFFEID],
    wake_service_callers: frozenset[ServiceSPIFFEID],
    delegate_to_actions: bool,
) -> EnvironmentServiceAuthority:
    """Compose only the EnvironmentService slice of the Gateway's existing grants."""
    # orchestration_v1 launches Environments and reads every one an Action addresses.
    orchestration = (
        frozenset({ACTIONS_URI})
        if ServiceAccountRef(namespace=env.namespace, name=actions.NAME) in launchers
        else frozenset()
    )
    return EnvironmentServiceAuthority(
        # The Session Dispatcher reads its Sandbox inventory, bindings and inbox tags here; the Policy Controller reads
        # the Environments its launcher grants, Sandbox grants and registrations name.
        service_readers=frozenset({APP_URI, GATEWAY_SESSIONS_URI, POLICY_CONTROLLER_URI}) | orchestration,
        service_managers=frozenset({APP_URI}),
        service_launchers=orchestration,
        service_operators=operator_service_callers,
        wake_service_callers=wake_service_callers,
        # The Session Dispatcher reserves its wake budget, then asks WakeEnvironment to wake.
        wake_executors=frozenset({GATEWAY_SESSIONS_URI}),
        service_delegation=(
            ServiceDelegation(
                actors=(ServiceDelegator(spiffe_id=ACTIONS_URI),), methods=_ENVIRONMENT_SERVICE_DELEGATED_METHODS
            )
            if delegate_to_actions
            else None
        ),
    )


def action_delegation_actor(env: Environment) -> ServiceAccountRef | None:
    """The Action account that owns optional environment management and Session groups."""
    if env.actions.orchestration_v1 is None and env.actions.session_delegation is None:
        return None
    return ServiceAccountRef(namespace=env.namespace, name=actions.NAME)


_DEFAULT_MEMORY_REQUEST = Size.mebibytes(64)
_DEFAULT_MEMORY_LIMIT = Size.mebibytes(256)
# Per replica: the leader's record mirror and sweep, and with serve_reads every replica's Sandbox reads.
_DATABASE_CONNECTIONS = 4
_RECORD_SWEEP_INTERVAL_SECONDS = 300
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
        container=endpoint.name,
        image=image,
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
            cpu=CpuResources(request=Cpu.millis(10)), memory=MemoryResources(request=memory_request, limit=memory_limit)
        ),
        placement=placement,
        telemetry_enabled=True,
        registry_secret_name=registry_secret_name,
        service_account=service_account,
        # CLEANUP(added 2026-12-05): Return to env.replicas once staging's Environments Pods all run with
        #   `record_store.authoritative`. A replica still treating the custom resources as the records must not lead
        #   or answer writes beside one treating the rows as the records: its mirror would overwrite and sweep rows.
        replica_profile=replace(env.replicas, strategy=DeploymentStrategy.recreate()),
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
        runtime_proxy_readers: Iterable[ServiceSPIFFEID],
        database_url: EnvValue,
        crossplane_provider_agentplane: Pods | None,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = "forgejo-images-creds",
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        """The controller uses its SVID; callers choose the fixture or production Runtime-proxy readers.
        `crossplane_provider_agentplane` writes EnvironmentTemplate records, where the provider runs."""
        super().__init__(scope, id)
        self.env = env
        self.authority = authority
        self.crossplane_provider_agentplane = crossplane_provider_agentplane
        namespace = env.namespace
        environments = environment_service.environments_service(namespace)
        prerequisites = Construct(self, "environments-prerequisites")
        account = ServiceAccount(
            prerequisites,
            "account",
            metadata=ApiObjectMetadata(name=environments.name, namespace=namespace),
            automount_token=True,
        )
        add_rbac(prerequisites, account, namespace, role_name=environments.name)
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
        client = workload_tls.mount_client_certificate(
            environments_scope, container=environments_workload.container, name="environments"
        )
        proxy_client = workload_tls.mount_client_certificate(
            environments_scope, container=environments_workload.container, name="environments-runtime-proxy"
        )
        workload_tls.mount_trust_bundle(environments_scope, environments_workload.container)
        serving = EnvironmentService(
            rpc=client.spiffe_listener(environments.port.number),
            policy_namespace=namespace,
            service_readers=tuple(sorted(authority.service_readers)),
            service_managers=tuple(sorted(authority.service_managers)),
            service_launchers=tuple(sorted(authority.service_launchers)),
            service_operators=tuple(sorted(authority.service_operators)),
            wake_service_callers=tuple(sorted(authority.wake_service_callers)),
            wake_executors=tuple(sorted(authority.wake_executors)),
            service_delegation=authority.service_delegation,
            runtime_proxy=RuntimeProxy(
                runner_security=MTLS(tls=proxy_client),
                readers=tuple(sorted(runtime_proxy_readers)),
                session_callers=(GATEWAY_SESSIONS_URI,),
                controller_callers=(SANDBOX_CONTROLLER_URI,),
                executor_callers=(CENTRAL_SAMPLER_URI,) if env.central_sampler is not None else (),
            ),
            runtime_catalog=env.runtime_catalog,
            template_writers=() if crossplane_provider_agentplane is None else (CROSSPLANE_PROVIDER_AGENTPLANE_URI,),
        )
        environments_settings = Settings(
            environment_service=serving,
            policy_service_workload_writer=env.sandbox_policy_service_workload_writer,
            policy_service=PolicyServicePeer(
                target=policy_controller.tls_service(namespace).authority,
                tls=client.client_tls(POLICY_CONTROLLER_URI, client_uri=SANDBOX_CONTROLLER_URI),
            ),
            runner_gateway_tls=client.client_tls(SANDBOX_CONTROLLER_URI, client_uri=SANDBOX_CONTROLLER_URI),
            runner_security=MTLS(tls=client),
            # The Sandbox Controller SVID maps to the `sandbox` claim kind in claim_owners (policy_controller.py).
            identity_claims=IdentityClaimsEnabled(mode="enabled", request_timeout_s=5, sync_interval_s=60),
            namespace=namespace,
            metrics_bind_address=f":{_METRICS_PORT.number}",
            health_probe_bind_address=f":{_HEALTH_PORT}",
            runner_gateway_target=environments.authority,
            record_store=RecordStore(
                database_max_connections=_DATABASE_CONNECTIONS,
                sweep_interval_s=None if env.sandbox_records_authoritative else _RECORD_SWEEP_INTERVAL_SECONDS,
                serve_reads=True,
                authoritative=env.sandbox_records_authoritative,
            ),
        )
        SettingsFile(
            environments_scope,
            "settings",
            metadata=ApiObjectMetadata(name="environments-settings", namespace=namespace),
            content=yaml_config(environments_settings),
            path="/etc/agentplane-environments/config.yaml",
        ).mount_into(environments_workload.container, env=Settings.config_file_env)

    def add_platform_resources(self) -> None:
        """Add the scoped receiver network policy and metrics scrape."""
        namespace = self.env.namespace
        environments = environment_service.environments_service(namespace)
        environment_callers = [
            egress.proxy(namespace).pods,
            environments.pods,
            runner_gateway.sessions_service(namespace).pods,
            notifications.service(namespace).pods,
            policy_controller.tls_service(namespace).pods,
        ]
        if self.env.central_sampler is not None:
            environment_callers.append(central_sampler.pods(namespace))
        if self.env.app is not None:
            environment_callers.append(app_component.service(namespace).pods)
        if self.authority.service_delegation is not None:
            environment_callers.append(actions.service(namespace).pods)
        inbound = [
            cilium.SCRAPERS.admit(_METRICS_PORT.number),
            *(caller.admit(environments.pod_port) for caller in environment_callers),
        ]
        outbound = [
            cilium.dns_egress(),
            EgressRule.to_entities(Entity.KUBE_APISERVER),
            environments.egress(),
            policy_controller.tls_service(namespace).egress(),
            database.egress(namespace),
            EgressRule.to_endpoints(
                environment_sandbox.pods(namespace).cilium, environment_sandbox.ENVIRONMENT_RUNTIME_SERVICE_PORT
            ),
        ]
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
            # Controller reconciliation and every-replica EnvironmentService management share
            # Sandbox writes; the latter only changes the live object through guarded patches.
            RolePolicyRule(
                resources=[custom_resource(GROUP, "sandboxes")],
                verbs=["get", "list", "watch", "create", "update", "patch", "delete"],
            ),
            # The controller is the only writer of Sandbox status, which holds the runner
            # credential binding; Sandbox writers holding patch must not get this rule.
            RolePolicyRule(resources=[custom_resource(GROUP, "sandboxes/status")], verbs=["update"]),
            # A Pod's controller owner reference sets blockOwnerDeletion, which admission allows
            # only to who may update the owner's finalizers.
            RolePolicyRule(resources=[custom_resource(GROUP, "sandboxes/finalizers")], verbs=["update"]),
            RolePolicyRule(resources=[custom_resource(GROUP, "sandboxtemplates")], verbs=["get", "list", "watch"]),
            RolePolicyRule(
                resources=[custom_resource("", "pods")], verbs=["get", "list", "watch", "create", "update", "delete"]
            ),
            RolePolicyRule(resources=[custom_resource("", "pods/proxy")], verbs=["get"]),
            # Each Sandbox's request for its runner credential; the Policy Controller issues it
            # and alone writes its status.
            RolePolicyRule(
                resources=[custom_resource(GROUP, "workloadcredentials")],
                verbs=["get", "list", "watch", "create", "update", "delete"],
            ),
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
