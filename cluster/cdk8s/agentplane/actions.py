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
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec

from agentplane.action_service.catalog import (
    EXECUTOR_BINDING_BY_GROUP,
    SERVICE_PROFILE_PEERS_BY_GROUP,
    ActionDefinition,
    ActionGroup,
)
from agentplane.action_service.orchestration_v1.binding import OrchestrationExecutorBinding
from agentplane.action_service.push_settings import WebPushSettings
from agentplane.action_service.settings import EnvironmentServicePeer, ServicePeer, Settings
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    HISTORY_SERVICE_URI,
    MCP_EDGE_URI,
    NOTIFICATIONS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    PolicyServicePeer,
)
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import central_sampler, database, notifications, policy_controller, workload_tls
from cluster.cdk8s.agentplane.environment import Environment, OrchestrationProps, SessionDelegationProps
from cluster.cdk8s.agentplane.service_workload import ServiceWorkload, add_service_workload
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.probes import TlsGrpcHealth
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, IngressRule, NetworkPolicy
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

_PLACEHOLDER_TAG = "unset"  # always overridden by image-pins/kustomization.yaml
NAME = "actions"
_ACTIONS_IMAGE = "git.allegedly.works/ducktape-ci/agentplane-action-service"
_LABELS = {"app.kubernetes.io/name": NAME}

# Where the Action Service reads linked upstream MCP client credentials from the OAuth Secret.
MCP_OAUTH_DIR = "/etc/agentplane-mcp"
# The orchestration_v1 group's key, which its launcher grants' rules name.
ORCHESTRATION_GROUP = "orchestration_v1"
ENVIRONMENTS_GROUP = "environments"
SESSIONS_GROUP = "sessions"
HISTORY_GROUP = "history"
SANDBOX_GROUP = "sandbox"
_PEER_TIMEOUT_SECONDS = 15
_DELEGATED_PEER_TIMEOUT_SECONDS = 40
_DEFAULT_MEMORY_REQUEST = Size.mebibytes(128)
_DEFAULT_MEMORY_LIMIT = Size.mebibytes(512)


def service(namespace: str) -> ServiceRef:
    """The Action Service in one environment's namespace."""
    return ServiceRef(
        name=NAME, port=Port(name="grpc", number=8080), pods=Pods(namespace=namespace, labels=tuple(_LABELS.items()))
    )


def orchestration_callers(env: Environment) -> dict[ServiceAccountRef, Pods]:
    """The Action Service as a caller of the Session Dispatcher and the History Service, in an
    environment with the orchestration_v1 group."""
    if env.actions.orchestration_v1 is None:
        return {}
    return {ServiceAccountRef(namespace=env.namespace, name=NAME): service(env.namespace).pods}


def session_delegation_callers(env: Environment) -> dict[ServiceAccountRef, Pods]:
    """The Action Service's network identity when it forwards caller Identity to Session APIs."""
    orchestration_caller_profile = env.actions.orchestration_v1 is not None and any(
        env.actions.execution_profiles[profile].mode == "caller_identity"
        for profiles in env.actions.orchestration_v1.action_profiles.values()
        for profile in profiles
    )
    if env.actions.session_delegation is None and not orchestration_caller_profile:
        return {}
    return {ServiceAccountRef(namespace=env.namespace, name=NAME): service(env.namespace).pods}


def service_profile_actions(env: Environment) -> set[tuple[str, str]]:
    props = env.actions.session_delegation
    if props is None:
        return set()
    _validate_action_profiles(props)
    return {
        (group_key, name)
        for group_key, actions_by_name in props.action_profiles_by_group.items()
        for name, profiles in actions_by_name.items()
        if any(env.actions.execution_profiles[profile].mode == "action_service" for profile in profiles)
    }


def service_profile_peers(env: Environment) -> set[str]:
    return {
        peer
        for group_key, name in service_profile_actions(env)
        for peer in SERVICE_PROFILE_PEERS_BY_GROUP[group_key][name]
    }


def _profile_definitions(
    allowed_by_action: Mapping[str, frozenset[str]], direct_by_action: Mapping[str, str]
) -> dict[str, ActionDefinition]:
    if missing := direct_by_action.keys() - allowed_by_action.keys():
        raise ValueError(f"direct tool profiles need an Action profile allowlist for {sorted(missing)}")
    return {
        action: ActionDefinition(allowed_profiles=allowed, direct_tool_profile_id=direct_by_action.get(action))
        for action, allowed in allowed_by_action.items()
    }


def _session_delegation_groups(props: SessionDelegationProps, *, service_profile: bool) -> dict[str, ActionGroup]:
    """Build the configured delegation groups, with their approved direct tools."""
    _validate_action_profiles(props)
    description = (
        "Uses the authority selected for the Action. See its allowed execution profiles."
        if service_profile
        else "Forwards the authenticated caller's Identity to the owning Session APIs."
    )
    groups = {
        ENVIRONMENTS_GROUP: ActionGroup(
            title="Environments",
            description="Find, refresh, and resume existing environments using each Action's selected authority.",
            executor=EXECUTOR_BINDING_BY_GROUP[ENVIRONMENTS_GROUP](description=description),
            direct_tools=props.direct_tools_by_group.get(ENVIRONMENTS_GROUP),
            actions=_profile_definitions(
                props.action_profiles_by_group.get(ENVIRONMENTS_GROUP, {}),
                props.direct_tool_profiles_by_group.get(ENVIRONMENTS_GROUP, {}),
            ),
        ),
        SESSIONS_GROUP: ActionGroup(
            title="Sessions",
            description="Create and control Sessions using each Action's selected authority. Submit input after creation.",
            executor=EXECUTOR_BINDING_BY_GROUP[SESSIONS_GROUP](description=description),
            direct_tools=props.direct_tools_by_group.get(SESSIONS_GROUP),
            actions=_profile_definitions(
                props.action_profiles_by_group.get(SESSIONS_GROUP, {}),
                props.direct_tool_profiles_by_group.get(SESSIONS_GROUP, {}),
            ),
        ),
    }
    if props.action_profiles_by_group.get(HISTORY_GROUP) or props.direct_tools_by_group.get(HISTORY_GROUP):
        groups[HISTORY_GROUP] = ActionGroup(
            title="History",
            description=(
                "Read retained Session turns, summaries, and event pages, and wait for a turn to complete, using each "
                "Action's selected authority."
            ),
            executor=EXECUTOR_BINDING_BY_GROUP[HISTORY_GROUP](description=description),
            direct_tools=props.direct_tools_by_group.get(HISTORY_GROUP) or None,
            actions=_profile_definitions(
                props.action_profiles_by_group.get(HISTORY_GROUP, {}),
                props.direct_tool_profiles_by_group.get(HISTORY_GROUP, {}),
            ),
        )
    return groups


def _validate_action_profiles(props: SessionDelegationProps) -> None:
    unknown_groups = (
        props.action_profiles_by_group.keys()
        | props.direct_tools_by_group.keys()
        | props.direct_tool_profiles_by_group.keys()
    ) - set(SERVICE_PROFILE_PEERS_BY_GROUP)
    if unknown_groups:
        raise ValueError(f"session delegation profiles name unknown groups: {sorted(unknown_groups)}")
    for group_key, actions_by_name in props.action_profiles_by_group.items():
        unknown_actions = set(actions_by_name) - set(SERVICE_PROFILE_PEERS_BY_GROUP[group_key])
        if unknown_actions:
            raise ValueError(f"session delegation profiles name unknown {group_key} Actions: {sorted(unknown_actions)}")
    for group_key, direct_tools in props.direct_tools_by_group.items():
        unknown_actions = set(direct_tools) - set(SERVICE_PROFILE_PEERS_BY_GROUP[group_key])
        if unknown_actions:
            raise ValueError(
                f"session delegation direct tools name unknown {group_key} Actions: {sorted(unknown_actions)}"
            )
    for group_key, direct_tool_profiles in props.direct_tool_profiles_by_group.items():
        missing_tools = set(direct_tool_profiles) - set(props.direct_tools_by_group.get(group_key, ()))
        if missing_tools:
            raise ValueError(
                f"session delegation direct tool profiles name non-direct {group_key} Actions: {sorted(missing_tools)}"
            )


def _orchestration_group(env: Environment, props: OrchestrationProps) -> ActionGroup:
    profiled = bool(props.action_profiles)
    return ActionGroup(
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
        executor=OrchestrationExecutorBinding(
            kind="orchestration_v1",
            description=(
                "Run with Action Service authority by default, or the selected profile where offered, after each "
                "request's Decision."
                if profiled
                else "Run by this service, on each request's Decision, with its own authority."
            ),
            namespace=env.namespace,
            presets=dict(props.presets),
        ),
        direct_tools=props.direct_tools,
        hidden_actions=props.hidden_actions,
        actions=_profile_definitions(props.action_profiles, props.direct_tool_profiles),
    )


def mcp_oauth_secret(namespace: str) -> SecretRef:
    """The MCP OAuth linkage Secret the Action Service reads: staging's from Terraform
    (tf/gitops/sso-providers), the k3s fixture's its own."""
    return SecretRef(namespace=namespace, name="agentplane-mcp-oauth")


def _deployment_yaml(settings: Settings) -> str:
    # Keep the ConfigMap readable by the pinned Action Service until the new reader rolls out.
    document = settings.model_dump(mode="json")
    for key, action_group in settings.action_groups.items():
        binding = EXECUTOR_BINDING_BY_GROUP.get(key)
        if binding is not None and isinstance(action_group.executor, binding):
            document["action_groups"][key]["executor"]["kind"] = "session_delegation"
    return yaml_config(document)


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
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = "forgejo-images-creds",
        image_pull_policy: ImagePullPolicy = ImagePullPolicy.ALWAYS,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        """`history` and `dispatcher` serve orchestration_v1 directly and session_delegation with forwarded
        caller identity, when those groups are configured."""
        super().__init__(scope, id)
        self.env = env
        self.database_url = database_url
        self.history = history
        self.dispatcher = dispatcher
        self.environment_service_endpoint = environment_service_endpoint
        self.placement = placement
        self.registry_secret_name = registry_secret_name
        self.image_pull_policy = image_pull_policy
        self.memory_request = memory_request
        self.memory_limit = memory_limit
        self.service = service(env.namespace)
        self.mcp_oauth = mcp_oauth_secret(env.namespace)

        props = env.actions
        web_push = (
            WebPushSettings(
                subject=props.web_push.subject,
                public_base_url=props.web_push.public_base_url,
                allowed_push_hosts=frozenset(props.web_push.allowed_push_hosts),
            )
            if props.web_push is not None
            else None
        )
        dispatcher_peer = None
        history_peer = None
        delegated_dispatcher_peer = None
        delegated_history_peer = None
        groups = dict(props.action_groups)
        orchestration_delegation = props.orchestration_v1 is not None and any(
            props.execution_profiles[profile].mode == "caller_identity"
            for profiles in props.orchestration_v1.action_profiles.values()
            for profile in profiles
        )
        caller_identity_delegation = props.session_delegation is not None or orchestration_delegation
        if props.orchestration_v1 is not None:
            groups[ORCHESTRATION_GROUP] = _orchestration_group(env, props.orchestration_v1)
            dispatcher_peer, history_peer = self._session_peers(_PEER_TIMEOUT_SECONDS)
        if props.session_delegation is not None:
            groups.update(
                _session_delegation_groups(props.session_delegation, service_profile=bool(service_profile_actions(env)))
            )
        if caller_identity_delegation:
            delegated_dispatcher_peer, delegated_history_peer = self._session_peers(_DELEGATED_PEER_TIMEOUT_SECONDS)
            if HISTORY_GROUP not in groups and not orchestration_delegation:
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
            content=_deployment_yaml(
                Settings(
                    rpc=rpc,
                    service_readers=[NOTIFICATIONS_URI],
                    operator_services=[APP_URI],
                    connection_delegation_service=MCP_EDGE_URI,
                    policy_namespace=env.namespace,
                    policy_service=PolicyServicePeer(
                        target=policy_controller.tls_service(env.namespace).authority,
                        tls=workload_tls.service_client_tls(POLICY_CONTROLLER_URI, client_uri=ACTIONS_URI),
                    ),
                    caller_service_account_namespaces=props.caller_service_account_namespaces,
                    session_delegation_service=CENTRAL_SAMPLER_URI if props.central_sampler_session_delegation else "",
                    operator_oidc=props.operator_oidc,
                    direct_wait_seconds=30,
                    web_push=web_push,
                    mcp_client_metadata=props.mcp_client_metadata,
                    mcp_servers=dict(props.mcp_servers),
                    action_groups=groups,
                    execution_profiles=dict(props.execution_profiles),
                    environment_service=(
                        EnvironmentServicePeer(
                            target=environment_service_endpoint.authority,
                            request_timeout_s=(
                                _DELEGATED_PEER_TIMEOUT_SECONDS if caller_identity_delegation else _PEER_TIMEOUT_SECONDS
                            ),
                            tls=workload_tls.service_client_tls(SANDBOX_CONTROLLER_URI, client_uri=ACTIONS_URI),
                        )
                        if environment_service_endpoint is not None
                        else None
                    ),
                    session_dispatcher=dispatcher_peer,
                    history_service=history_peer,
                    session_delegation_dispatcher=delegated_dispatcher_peer,
                    session_delegation_history=delegated_history_peer,
                    session_service_dispatcher=(
                        ServicePeer(
                            target=self.dispatcher.authority,
                            request_timeout_s=_PEER_TIMEOUT_SECONDS,
                            tls=workload_tls.service_client_tls(SESSION_DISPATCHER_URI, client_uri=ACTIONS_URI),
                        )
                        if "session_service_dispatcher" in service_profile_peers(env)
                        else None
                    ),
                    session_service_history=(
                        ServicePeer(
                            target=self.history.authority,
                            request_timeout_s=_PEER_TIMEOUT_SECONDS,
                            tls=workload_tls.service_client_tls(HISTORY_SERVICE_URI, client_uri=ACTIONS_URI),
                        )
                        if "session_service_history" in service_profile_peers(env)
                        else None
                    ),
                )
            ),
            path="/etc/agentplane-actions/settings.yaml",
        )
        settings.mount_into(workload.container, env=Settings.config_file_env)
        self._add_rbac(workload.account)

    def _session_peers(self, timeout_seconds: int) -> tuple[ServicePeer, ServicePeer]:
        return (
            ServicePeer(
                target=self.dispatcher.authority,
                request_timeout_s=timeout_seconds,
                tls=workload_tls.service_client_tls(SESSION_DISPATCHER_URI, client_uri=ACTIONS_URI),
            ),
            ServicePeer(
                target=self.history.authority,
                request_timeout_s=timeout_seconds,
                tls=workload_tls.service_client_tls(HISTORY_SERVICE_URI, client_uri=ACTIONS_URI),
            ),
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
        return {Settings.database_url_env: self.database_url}

    def _container_env(self) -> dict[str, EnvValue]:
        env = self._database_env()
        namespace = self.env.namespace
        # Export metrics through the shared Alloy OTLP receiver.
        env["OTEL_METRICS_EXPORTER"] = EnvValue.from_value("otlp")
        env["OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"] = EnvValue.from_value("cumulative")
        if self.env.actions.web_push is not None:
            env[Settings.web_push_private_key_env] = (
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
        NetworkPolicy(
            self,
            "networkpolicy",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            endpoint_selector=self.service.pods.selector,
            ingress=[
                notifications.service(namespace).pods.admit(self.service.pod_port),
                # egress.py and app.py import this module, so their Pods are named here.
                IngressRule.from_endpoints(cilium.endpoint_labels(namespace, "egress"), ports=[self.service.pod_port]),
                IngressRule.from_endpoints(cilium.endpoint_labels(namespace, "app"), ports=[self.service.pod_port]),
                IngressRule.from_endpoints(
                    cilium.endpoint_labels(namespace, "mcp-edge"), ports=[self.service.pod_port]
                ),
                *(
                    [central_sampler.service(namespace).pods.admit(self.service.pod_port)]
                    if self.env.actions.central_sampler_session_delegation
                    else []
                ),
            ],
            egress=[
                cilium.dns_egress(resolves=["*"]),
                EgressRule.to_entities(Entity.KUBE_APISERVER),
                database.egress(namespace),
                policy_controller.tls_service(namespace).egress(),
                *(
                    [self.dispatcher.egress(), self.history.egress()]
                    if self.env.actions.orchestration_v1 is not None or self.env.actions.session_delegation is not None
                    else []
                ),
                *(
                    [self.environment_service_endpoint.egress()]
                    if self.environment_service_endpoint is not None
                    and (
                        self.env.actions.orchestration_v1 is not None or self.env.actions.session_delegation is not None
                    )
                    else []
                ),
                *self.env.actions.extra_egress,
            ],
        )
