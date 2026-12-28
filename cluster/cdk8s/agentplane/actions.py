"""The Action Service: its Deployment, RBAC, ConfigMaps,
Service, NetworkPolicy, and optional PodDisruptionBudget. Staging adds its policy declarations.
"""

from __future__ import annotations

from collections.abc import Mapping

from cdk8s import ApiObjectMetadata, Duration, Size
from cdk8s_plus_34 import (
    ContainerResources,
    Cpu,
    CpuResources,
    EnvValue,
    ImagePullPolicy,
    MemoryResources,
    PathMapping,
    Role,
    RoleBinding,
    RolePolicyRule,
    Secret,
    ServiceAccount,
    Volume,
)
from constructs import Construct
from google.protobuf import duration_pb2
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec

from agentplane.action_service import config_pb2
from agentplane.action_service.api import execution_profile_mode_pb2, executor_kind_pb2
from agentplane.action_service.catalog import EXECUTOR_KIND_BY_GROUP
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    GITHUB_OBSERVER_URI,
    HISTORY_SERVICE_URI,
    MCP_EDGE_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    THREADS_URI,
)
from agentplane.proto import database_pool_pb2
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import (
    central_sampler,
    database,
    github_observer,
    policy_controller,
    threads,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment, OrchestrationProps, ServiceActionGroupProps
from cluster.cdk8s.agentplane.service_workload import ServiceWorkload, add_service_workload
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.probes import TlsGrpcHealth
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

_PLACEHOLDER_TAG = "unset"  # always overridden by image-pins/kustomization.yaml
NAME = "actions"
_ACTIONS_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-action-service"

# Where the Action Service reads linked upstream MCP client credentials from the OAuth Secret.
MCP_OAUTH_DIR = "/etc/agentplane-mcp"
# The orchestration_v1 group's key, which its launcher grants' rules name.
ORCHESTRATION_GROUP = "orchestration_v1"
ENVIRONMENTS_GROUP = "environments"
SESSIONS_GROUP = "sessions"
HISTORY_GROUP = "history"
THREADS_GROUP = "threads"
SANDBOX_GROUP = "sandbox"
_PEER_TIMEOUT_SECONDS = 15
_DELEGATED_PEER_TIMEOUT_SECONDS = 40
CONFIG_FILE_ENV = "AGENTPLANE_ACTIONS_CONFIG_FILE"
DATABASE_URL_ENV = "AGENTPLANE_ACTIONS_DATABASE_URL"
WEB_PUSH_PRIVATE_KEY_ENV = "AGENTPLANE_ACTIONS_WEB_PUSH__PRIVATE_KEY_PEM"
_DEFAULT_MEMORY_REQUEST = Size.mebibytes(128)
_DEFAULT_MEMORY_LIMIT = Size.mebibytes(512)


def _peer(service: ServiceRef, server_uri: str, timeout_seconds: int) -> config_pb2.ServicePeer:
    """`service`, called with the Action Service SVID."""
    return config_pb2.ServicePeer(
        target=service.authority,
        request_timeout=duration_pb2.Duration(seconds=timeout_seconds),
        tls=workload_tls.service_client_tls(server_uri, client_uri=ACTIONS_URI),
    )


def service(namespace: str) -> ServiceRef:
    """The Action Service in one environment's namespace."""
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc", number=8080))


def orchestration_callers(env: Environment) -> dict[ServiceAccountRef, Pods]:
    """The Action Service as a caller of the Session Dispatcher and the History Service, in an
    environment with the orchestration_v1 group."""
    if env.actions.orchestration_v1 is None:
        return {}
    return {ServiceAccountRef(namespace=env.namespace, name=NAME): service(env.namespace).pods}


def configured_service_action_groups(env: Environment) -> dict[str, ServiceActionGroupProps]:
    """Enabled service-backed Action groups in their stable config order."""
    return {
        group: group_props
        for group, group_props in (
            (ENVIRONMENTS_GROUP, env.actions.environments),
            (SESSIONS_GROUP, env.actions.sessions),
            (HISTORY_GROUP, env.actions.history),
            (THREADS_GROUP, env.actions.threads),
        )
        if group_props is not None
    }


def orchestration_caller_identity_profiles(env: Environment) -> bool:
    """Whether orchestration exposes a caller_identity profile to Session operations."""
    return env.actions.orchestration_v1 is not None and any(
        env.actions.execution_profiles[profile].execution_mode
        == execution_profile_mode_pb2.EXECUTION_PROFILE_MODE_CALLER_IDENTITY
        for profiles in env.actions.orchestration_v1.action_profiles.values()
        for profile in profiles
    )


def session_dispatcher_delegation_enabled(env: Environment) -> bool:
    """Whether the Dispatcher accepts forwarded caller Identity from the Action Service."""
    return env.actions.sessions is not None or orchestration_caller_identity_profiles(env)


def history_service_delegation_enabled(env: Environment) -> bool:
    """Whether History accepts forwarded caller Identity from the Action Service."""
    return env.actions.history is not None or orchestration_caller_identity_profiles(env)


def environment_service_delegation_enabled(env: Environment) -> bool:
    """Whether the Environment Service accepts forwarded caller Identity from the Action Service."""
    return (
        env.actions.environments is not None
        or env.actions.sessions is not None
        or orchestration_caller_identity_profiles(env)
    )


def environment_service_required(env: Environment) -> bool:
    """Whether groups, orchestration, or an action-service profile use the Environment Service."""
    return (
        env.actions.orchestration_v1 is not None
        or env.actions.environments is not None
        or env.actions.sessions is not None
        or "environment_service" in service_profile_peers(env)
    )


def session_dispatcher_callers(env: Environment) -> dict[ServiceAccountRef, Pods]:
    """Action Service network identity when it forwards caller Identity to Dispatcher APIs."""
    if not session_dispatcher_delegation_enabled(env):
        return {}
    return {ServiceAccountRef(namespace=env.namespace, name=NAME): service(env.namespace).pods}


def history_service_callers(env: Environment) -> dict[ServiceAccountRef, Pods]:
    """Action Service network identity when it forwards caller Identity to History APIs."""
    if not history_service_delegation_enabled(env):
        return {}
    return {ServiceAccountRef(namespace=env.namespace, name=NAME): service(env.namespace).pods}


def service_enabled(env: Environment, group: str, name: str | None = None, *, exclude: tuple[str, ...] = ()) -> bool:
    """Does the group (or a specific Action) use a service connection?"""
    props = configured_service_action_groups(env).get(group)
    if props is None:
        return False
    if props.service_profile_id and (name is None or name not in props.action_profiles):
        return True
    return any(
        env.actions.execution_profiles[profile].execution_mode
        == execution_profile_mode_pb2.EXECUTION_PROFILE_MODE_ACTION_SERVICE
        for action, profiles in props.action_profiles.items()
        if action not in exclude and (name is None or name == action)
        for profile in profiles
    )


def service_profile_peers(env: Environment) -> set[str]:
    peers = set()
    if service_enabled(env, ENVIRONMENTS_GROUP) or service_enabled(env, SESSIONS_GROUP, "create"):
        peers.add("environment_service")
    if service_enabled(env, SESSIONS_GROUP):
        peers.add("session_service_dispatcher")
    if service_enabled(env, HISTORY_GROUP):
        peers.add("session_service_history")
    return peers


def _profile_definitions(
    allowed_by_action: Mapping[str, frozenset[str]], direct_by_action: Mapping[str, str]
) -> dict[str, config_pb2.Action]:
    if missing := direct_by_action.keys() - allowed_by_action.keys():
        raise ValueError(f"direct tool profiles need an Action profile allowlist for {sorted(missing)}")
    return {
        action: config_pb2.Action(allowed_profiles=sorted(allowed), direct_tool_profile_id=direct_by_action.get(action))
        for action, allowed in allowed_by_action.items()
    }


def _service_action_groups(
    groups: Mapping[str, ServiceActionGroupProps], *, service_profile: bool
) -> dict[str, config_pb2.ActionGroup]:
    """Build the independently configured Environments, Sessions, and History groups."""
    description = (
        "Uses the authority selected for the Action. See its allowed execution profiles."
        if service_profile
        else "Forwards the authenticated caller's Identity to the owning Session APIs."
    )
    group_definitions = {
        ENVIRONMENTS_GROUP: (
            "Environments",
            "Find, refresh, and resume existing environments using each Action's selected authority.",
        ),
        SESSIONS_GROUP: (
            "Sessions",
            "Create and control Sessions using each Action's selected authority. Submit input after creation.",
        ),
        THREADS_GROUP: ("Threads", "Read, post and edit authored messages as the caller Identity."),
        HISTORY_GROUP: (
            "History",
            (
                "Read retained Session turns, summaries, and event pages, and wait for a turn to complete, using each "
                "Action's selected authority."
            ),
        ),
    }
    result = {}
    for group_key, group_props in groups.items():
        _validate_action_profiles(group_key, group_props)
        title, group_description = group_definitions[group_key]
        result[group_key] = config_pb2.ActionGroup(
            title=title,
            description=group_description,
            executor=config_pb2.Executor(executor_kind=EXECUTOR_KIND_BY_GROUP[group_key], description=description),
            available=True,
            caller_profile_id=group_props.caller_profile_id,
            service_profile_id=group_props.service_profile_id,
            direct_tools=sorted(group_props.direct_tools or ()),
            actions=_profile_definitions(group_props.action_profiles, group_props.direct_tool_profiles),
        )
    return result


def _validate_action_profiles(group_key: str, props: ServiceActionGroupProps) -> None:
    if group_key not in EXECUTOR_KIND_BY_GROUP:
        raise ValueError(f"unknown service Action group: {group_key}")
    if props.caller_profile_id and props.direct_tools:
        raise ValueError("reflected caller tools cannot use a static direct tool list")
    if missing_tools := set(props.direct_tool_profiles) - set(props.direct_tools or ()):
        raise ValueError(
            f"service Action direct tool profiles name non-direct {group_key} Actions: {sorted(missing_tools)}"
        )


def _orchestration_group(env: Environment, props: OrchestrationProps) -> config_pb2.ActionGroup:
    profiled = bool(props.action_profiles)
    return config_pb2.ActionGroup(
        title="Orchestration",
        description=(
            "Launch Session Sandboxes and drive their Sessions. A launch creates its acting Identity and grants through "
            "the Action Service's PolicyService authority; configured caller_identity profiles are available only for "
            "Session operations that their owning services authorize. A launch grants its caller what it names on the "
            "new Sandbox."
            if profiled
            else "Launch Session Sandboxes and drive their Sessions. A launch waits for the operator and grants its "
            "caller what it names on the new Sandbox."
        ),
        executor=config_pb2.Executor(
            executor_kind=executor_kind_pb2.EXECUTOR_KIND_ORCHESTRATION_V1,
            description=(
                "Run with Action Service authority by default, or the selected profile where offered, after each "
                "request's Decision."
                if profiled
                else "Run by this service, on each request's Decision, with its own authority."
            ),
            namespace=env.namespace,
            presets=props.presets,
        ),
        available=True,
        direct_tools=sorted(props.direct_tools or ()),
        hidden_actions=sorted(props.hidden_actions or ()),
        actions=_profile_definitions(props.action_profiles, props.direct_tool_profiles),
    )


def mcp_oauth_secret(namespace: str) -> SecretRef:
    """The MCP OAuth linkage Secret the Action Service reads: staging's from Terraform
    (tf/gitops/sso-providers), the k3s fixture's its own."""
    return SecretRef(namespace=namespace, name="agentplane-mcp-oauth")


class Actions(Construct):
    """ServiceAccount, RBAC, ConfigMaps, Deployment, Service,
    and optional PodDisruptionBudget for the Action Service. The fleet network policy is added by
    `add_platform_resources`.
    """

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        database_url: EnvValue,
        history: ServiceRef,
        dispatcher: ServiceRef,
        environment_service_endpoint: ServiceRef | None = None,
        connect_github_observer: bool = True,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
        image_pull_policy: ImagePullPolicy = ImagePullPolicy.ALWAYS,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        """`history` and `dispatcher` serve orchestration_v1 directly and configured service groups with forwarded
        caller Identity, when those groups are enabled."""
        super().__init__(scope, id)
        self.env = env
        self.database_url = database_url
        self.history = history
        self.dispatcher = dispatcher
        self.placement = placement
        self.registry_secret_name = registry_secret_name
        self.image_pull_policy = image_pull_policy
        self.memory_request = memory_request
        self.memory_limit = memory_limit
        self.service = service(env.namespace)
        self.mcp_oauth = mcp_oauth_secret(env.namespace)

        props = env.actions
        service_groups = configured_service_action_groups(env)
        if not environment_service_required(env):
            environment_service_endpoint = None
        self.environment_service_endpoint = environment_service_endpoint
        web_push = (
            config_pb2.WebPush(
                subject=props.web_push.subject,
                public_base_url=props.web_push.public_base_url,
                allowed_push_hosts=sorted(props.web_push.allowed_push_hosts),
            )
            if props.web_push is not None
            else None
        )
        dispatcher_peer = None
        delegated_dispatcher_peer = None
        delegated_history_peer = None
        groups = dict(props.action_groups)
        if props.orchestration_v1 is not None:
            groups[ORCHESTRATION_GROUP] = _orchestration_group(env, props.orchestration_v1)
            dispatcher_peer = _peer(self.dispatcher, SESSION_DISPATCHER_URI, _PEER_TIMEOUT_SECONDS)
        if service_groups:
            groups.update(_service_action_groups(service_groups, service_profile=bool(service_profile_peers(env))))
        dispatcher_delegation = session_dispatcher_delegation_enabled(env) or (
            props.environments is not None and environment_service_endpoint is None
        )
        history_delegation = history_service_delegation_enabled(env)
        if dispatcher_delegation or history_delegation:
            delegated_dispatcher_peer, delegated_history_peer = self._session_peers(_DELEGATED_PEER_TIMEOUT_SECONDS)
            if not dispatcher_delegation:
                delegated_dispatcher_peer = None
            if not history_delegation:
                delegated_history_peer = None
        workload = self._add_workload()
        serving_tls = workload_tls.service_certificate(
            self, env, container=workload.container, name=NAME, uri=ACTIONS_URI
        )
        rpc = serving_tls.spiffe_listener(self.service.pod_port)
        settings = SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name="actions-settings", namespace=env.namespace),
            content=yaml_config(
                config_pb2.Settings(
                    database_pool=database_pool_pb2.DatabasePool(max_open=6, max_idle=4),
                    rpc=rpc,
                    operator_services=[APP_URI],
                    connection_delegation_service=MCP_EDGE_URI,
                    session_delegation_service=CENTRAL_SAMPLER_URI
                    if props.central_sampler_session_delegation
                    else None,
                    policy_namespace=env.namespace,
                    policy_service=peertls_config_pb2.PolicyServicePeer(
                        target=policy_controller.tls_service(env.namespace).authority,
                        tls=workload_tls.service_client_tls(POLICY_CONTROLLER_URI, client_uri=ACTIONS_URI),
                    ),
                    caller_service_account_namespaces=sorted(props.caller_service_account_namespaces),
                    # The service defaults are spelled out, so the file states every value the service runs with.
                    worker_timing=config_pb2.WorkerTiming(
                        lease=duration_pb2.Duration(seconds=30),
                        sweep=duration_pb2.Duration(seconds=5),
                        executor_heartbeat=duration_pb2.Duration(seconds=10),
                        executor_health_timeout=duration_pb2.Duration(seconds=45),
                        drain=duration_pb2.Duration(seconds=20),
                        stop=duration_pb2.Duration(seconds=5),
                    ),
                    direct_wait=duration_pb2.Duration(seconds=30),
                    background_migrations=database.background_migrations(),
                    argument_pattern_budget=duration_pb2.Duration(seconds=1),
                    policy_recovery_wait=duration_pb2.Duration(seconds=5),
                    watch_write_timeout=duration_pb2.Duration(seconds=5),
                    operator_oidc=props.operator_oidc,
                    action_groups=groups,
                    execution_profiles=props.execution_profiles,
                    mcp_servers=props.mcp_servers,
                    mcp_client_metadata=props.mcp_client_metadata,
                    linkage_timing=config_pb2.LinkageTiming(
                        claim_ttl=duration_pb2.Duration(seconds=30),
                        sweep_interval=duration_pb2.Duration(seconds=30),
                        first_retry_delay=duration_pb2.Duration(seconds=30),
                        max_retry_delay=duration_pb2.Duration(seconds=900),
                        discovery_timeout=duration_pb2.Duration(seconds=10),
                        token_timeout=duration_pb2.Duration(seconds=15),
                    ),
                    web_push=web_push,
                    github_observer=(
                        _peer(github_observer.service(env.namespace), GITHUB_OBSERVER_URI, _PEER_TIMEOUT_SECONDS)
                        if connect_github_observer
                        else None
                    ),
                    session_dispatcher=dispatcher_peer,
                    thread_service=(
                        _peer(threads.service(env.namespace), THREADS_URI, _DELEGATED_PEER_TIMEOUT_SECONDS)
                        if props.threads is not None
                        else None
                    ),
                    session_delegation_dispatcher=delegated_dispatcher_peer,
                    session_service_dispatcher=(
                        _peer(self.dispatcher, SESSION_DISPATCHER_URI, _PEER_TIMEOUT_SECONDS)
                        if "session_service_dispatcher" in service_profile_peers(env)
                        else None
                    ),
                    session_service_history=(
                        _peer(self.history, HISTORY_SERVICE_URI, _PEER_TIMEOUT_SECONDS)
                        if "session_service_history" in service_profile_peers(env)
                        else None
                    ),
                    environment_service=(
                        _peer(
                            environment_service_endpoint,
                            SESSION_DISPATCHER_URI,
                            _DELEGATED_PEER_TIMEOUT_SECONDS
                            if environment_service_delegation_enabled(env)
                            else _PEER_TIMEOUT_SECONDS,
                        )
                        if environment_service_endpoint is not None
                        else None
                    ),
                    session_delegation_history=delegated_history_peer,
                )
            ),
            path="/etc/agentplane-actions/settings.yaml",
        )
        settings.mount_into(workload.container, env=CONFIG_FILE_ENV)
        self._add_rbac(workload.account)

    def _session_peers(self, timeout_seconds: int) -> tuple[config_pb2.ServicePeer, config_pb2.ServicePeer]:
        return (
            _peer(self.dispatcher, SESSION_DISPATCHER_URI, timeout_seconds),
            _peer(self.history, HISTORY_SERVICE_URI, timeout_seconds),
        )

    def add_platform_resources(self) -> None:
        """Add the Cilium policy and Action Service availability alert."""
        namespace = self.env.namespace
        self._add_network_policy()
        PrometheusRule(
            self,
            "availability-alert",
            metadata=ApiObjectMetadata(
                name=f"{NAME}-availability",
                namespace=namespace,
                annotations={
                    "description": "Alerts when the Action Service has fewer available replicas than requested."
                },
            ),
            spec=PrometheusRuleSpec(
                groups=[
                    group(
                        NAME,
                        [
                            Rule.alert(
                                "AgentplaneActionServiceReplicasUnavailable",
                                (
                                    f"max by (cluster, namespace, deployment) "
                                    f'(kube_deployment_spec_replicas{{namespace="{namespace}", deployment="{NAME}"}}) '
                                    f"- max by (cluster, namespace, deployment) "
                                    f'(kube_deployment_status_replicas_available{{namespace="{namespace}", deployment="{NAME}"}}) > 0'
                                ),
                                for_="10m",
                                labels={"severity": "warning"},
                                summary="Agentplane Action Service has fewer available replicas than requested",
                                description=(
                                    "Deployment {{ $labels.namespace }}/{{ $labels.deployment }} has "
                                    "{{ $value }} fewer available replicas than requested for 10 minutes. "
                                    "The readiness check uses gRPC health; inspect the Action Service pods and logs."
                                ),
                            )
                        ],
                    )
                ]
            ),
        )

    def _add_rbac(self, service_account: ServiceAccount) -> None:
        namespace = self.env.namespace
        rules_by_namespace: dict[str, list[RolePolicyRule]] = {namespace: []}
        for caller_namespace in self.env.actions.caller_service_account_namespaces:
            rules_by_namespace.setdefault(caller_namespace, []).append(
                RolePolicyRule(resources=[custom_resource("", "serviceaccounts")], verbs=["get", "list", "watch"])
            )

        # The sandbox ActionGroup creates its boxes as plain Pods from its PodTemplates, running as
        # their callers, and runs commands in them. This is namespace-wide and cannot
        # say "only the boxes this Action made": that boundary is the executor's own label check
        # (agentplane/action_service/sandbox/inventory.go), which is why it is an application rule
        # tested as one rather than something RBAC states.
        rules_by_namespace.setdefault(namespace, []).extend(
            [
                RolePolicyRule(resources=[custom_resource("", "podtemplates")], verbs=["get"]),
                RolePolicyRule(resources=[custom_resource("", "pods")], verbs=["create", "get", "list", "delete"]),
                # Both verbs: a WebSocket exec is an HTTP GET upgrade, and the API server
                # authorizes it as `create` too.
                RolePolicyRule(resources=[custom_resource("", "pods/exec")], verbs=["get", "create"]),
                # The caller's account: the box records' subject, and its controller their owner.
                RolePolicyRule(resources=[custom_resource("", "serviceaccounts")], verbs=["get"]),
            ]
        )
        for target_namespace, rules in sorted(rules_by_namespace.items()):
            suffix = "" if target_namespace == namespace else f"-{target_namespace}"
            role = Role(
                self, f"role{suffix}", metadata=ApiObjectMetadata(name=NAME, namespace=target_namespace), rules=rules
            )
            binding = RoleBinding(
                self,
                f"rolebinding{suffix}",
                metadata=ApiObjectMetadata(name=NAME, namespace=target_namespace),
                role=role,
            )
            subject = (
                service_account
                if target_namespace == namespace
                else ServiceAccount.from_service_account_name(
                    self, f"service-account-ref-{target_namespace}", NAME, namespace_name=namespace
                )
            )
            binding.add_subjects(subject)

    def _database_env(self) -> dict[str, EnvValue]:
        return {DATABASE_URL_ENV: self.database_url}

    def _container_env(self) -> dict[str, EnvValue]:
        env = self._database_env()
        namespace = self.env.namespace
        # Export metrics through the shared Alloy OTLP receiver.
        env["OTEL_METRICS_EXPORTER"] = EnvValue.from_value("otlp")
        env["OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"] = EnvValue.from_value("cumulative")
        if self.env.actions.web_push is not None:
            env[WEB_PUSH_PRIVATE_KEY_ENV] = (
                SecretRef(namespace=namespace, name=self.env.actions.web_push.secret_name)
                .key("private-key-pem")
                .env_value(self, "web-push-secret")
            )
        return env

    def _add_workload(self) -> ServiceWorkload:
        health = TlsGrpcHealth(
            port=self.service.pod_port,
            ca_file=workload_tls.TRUST_BUNDLE_FILE,
            server_uri=ACTIONS_URI,
            liveness_service="livez",
        )
        workload = add_service_workload(
            self,
            self.env,
            serves=[self.service],
            container="actions",
            image=f"{_ACTIONS_IMAGE}:{_PLACEHOLDER_TAG}",
            image_pull_policy=self.image_pull_policy,
            env_variables=self._container_env(),
            readiness=health.readiness(),
            liveness=health.liveness(),
            startup=health.startup(),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(50)),
                memory=MemoryResources(request=self.memory_request, limit=self.memory_limit),
            ),
            # 20s execution drain + 5s forced persistence, with room for adapter teardown.
            termination_grace=Duration.seconds(60),
            placement=self.placement,
            telemetry_enabled=True,
            registry_secret_name=self.registry_secret_name,
            go_memory_limit=True,
        )
        container = workload.container

        if self.env.actions.oauth_secret_items:
            oauth_secret = Secret.from_secret_name(self, "mcp-oauth-secret", self.mcp_oauth.name)
            oauth_volume = Volume.from_secret(
                self,
                "oauth-volume",
                oauth_secret,
                default_mode=0o440,
                items={key: PathMapping(path=key) for key in self.env.actions.oauth_secret_items},
            )
            container.mount(MCP_OAUTH_DIR, oauth_volume, read_only=True)
        if self.env.actions.github_mcp_client_secret_name is not None:
            github_secret = Secret.from_secret_name(
                self, "github-mcp-client-secret", self.env.actions.github_mcp_client_secret_name
            )
            github_volume = Volume.from_secret(
                self,
                "github-mcp-client-volume",
                github_secret,
                default_mode=0o440,
                items={"client_id": PathMapping(path="client_id"), "client_secret": PathMapping(path="client_secret")},
            )
            container.mount("/etc/agentplane-github", github_volume, read_only=True)
        for mount in self.env.actions.bearer_mcp_mounts:
            bearer_secret = Secret.from_secret_name(self, f"{mount.name}-bearer-secret", mount.secret_name)
            bearer_volume = Volume.from_secret(
                self,
                f"{mount.name}-bearer-volume",
                bearer_secret,
                items={mount.secret_key: PathMapping(path=mount.file_name)},
                optional=mount.optional or None,
            )
            # Its own directory: a subPath file cannot be mounted inside the read-only
            # settings volume (runc: "not a directory").
            container.mount(mount.mount_dir, bearer_volume, read_only=True)
        return workload

    def _add_network_policy(self) -> None:
        namespace = self.env.namespace
        profile_peers = service_profile_peers(self.env)
        dispatcher_egress = (
            self.env.actions.orchestration_v1 is not None
            or self.env.actions.sessions is not None
            or (self.env.actions.environments is not None and self.environment_service_endpoint is None)
            or "session_service_dispatcher" in profile_peers
        )
        history_egress = (
            self.env.actions.orchestration_v1 is not None
            or self.env.actions.history is not None
            or "session_service_history" in profile_peers
        )
        NetworkPolicy(
            self,
            "networkpolicy",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            endpoint_selector=self.service.pods.selector,
            ingress=[
                github_observer.service(namespace).pods.admit(self.service.pod_port),
                # egress.py and app.py import this module, so their Pods are named here.
                Pods.for_app(namespace=namespace, name="egress").admit(self.service.pod_port),
                Pods.for_app(namespace=namespace, name="app").admit(self.service.pod_port),
                Pods.for_app(namespace=namespace, name="mcp-edge").admit(self.service.pod_port),
                *(
                    [central_sampler.service(namespace).pods.admit(self.service.pod_port)]
                    if self.env.actions.central_sampler_session_delegation
                    else []
                ),
            ],
            egress=[
                cilium.dns_egress(resolves=["*"]),
                EgressRule.to_entities(Entity.KUBE_APISERVER),
                database.egress(self.env),
                github_observer.service(namespace).egress(),
                policy_controller.tls_service(namespace).egress(),
                *([self.dispatcher.egress()] if dispatcher_egress else []),
                *([self.history.egress()] if history_egress else []),
                *(
                    [self.environment_service_endpoint.egress()]
                    if self.environment_service_endpoint is not None
                    else []
                ),
                *self.env.actions.extra_egress,
            ],
        )
