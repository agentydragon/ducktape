"""One `Environment` per Agentplane stack (staging.py, the k3s fixture). Every
construct in this package takes the whole environment and reads what it needs, so a value
two constructs share (the egress CA name the Pod setup mounts, the namespace) is
written once.
"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from enum import StrEnum
from urllib.parse import urlsplit

from cdk8s import Duration
from cdk8s_plus_34 import DeploymentStrategy
from cilium_crds.io.cilium import CiliumNetworkPolicySpecEgress
from google.protobuf import duration_pb2

# Aliased: the LLM ingress's config_pb2 is also imported.
from agentplane.action_service import config_pb2 as action_config_pb2
from agentplane.action_service.catalog import Key

# Aliased: the LLM Ingress's config_pb2 below holds this module's other config messages.
from agentplane.app import config_pb2 as app_config

# Aliased: the LLM ingress schema module is also `config_pb2`.
from agentplane.code_mode import cell_pb2

# Aliased: the LLM ingress schema module is also `config_pb2`.
from agentplane.controlplane.environments import config_pb2 as environments_config
from agentplane.controlplane.environments.runtimeconfig import catalog_pb2
from agentplane.egress.config_pb2 import FeatureGates, GitHubAPI

# Aliased: the LLM ingress schema module is also `config_pb2`.
from agentplane.env import config_pb2 as env_config
from agentplane.history_service import config_pb2 as history_config
from agentplane.identity.operator import config_pb2 as operator_config_pb2  # collides with the service config_pb2
from agentplane.llm_ingress import config_pb2
from agentplane.llm_ingress.models import default_attribution
from agentplane.proto import backoff_pb2
from agentplane.sampler import config_pb2 as sampler_config
from agentplane.sampler.supervisor import config_pb2 as supervisor_config  # collides with the Sampler schema
from cluster.cdk8s.secret_ref import SecretKey
from model_catalog.catalog import Route


@dataclass(frozen=True)
class ReplicaProfile:
    """A Deployment's replica count, rollout strategy, readiness delay, and eviction budget."""

    count: int
    strategy: DeploymentStrategy
    min_ready: Duration | None
    # PodDisruptionBudget minAvailable for voluntary evictions, or None for no budget.
    pdb_min_available: int | None


@dataclass(frozen=True)
class LlmIngressProps:
    litellm_key_secret_name: str
    models: Sequence[config_pb2.Model]
    # The routes the Codex harness offers; the ingress serves Codex a catalog entry for those that need one.
    codex_routes: Sequence[Route]
    # Whether a call on an LLM route the caller's Identity holds no grant for is refused, or only logged and counted.
    route_grant_mode: config_pb2.RouteGrantMode
    forwarding: config_pb2.Forwarding = field(
        default_factory=lambda: config_pb2.Forwarding(
            http_slots=100,
            slot_wait_timeout=duration_pb2.Duration(seconds=5),
            dial_timeout=duration_pb2.Duration(seconds=5),
            tls_handshake_timeout=duration_pb2.Duration(seconds=5),
            tcp_keep_alive=duration_pb2.Duration(seconds=30),
            write_timeout=duration_pb2.Duration(seconds=60),
            idle_conn_timeout=duration_pb2.Duration(seconds=90),
            max_idle_conns=100,
            max_idle_conns_per_host=20,
        )
    )
    attribution: config_pb2.Attribution = field(default_factory=default_attribution)
    log_llm_requests: bool = False


@dataclass(frozen=True)
class CentralSamplerProps:
    """The opt-in central code-mode service's model contracts and runtime limits."""

    models: Mapping[str, sampler_config.Model]
    connections: Mapping[str, sampler_config.Connection]
    max_live_sessions: int
    tool_budgets: sampler_config.ToolBudgets
    rpc_timeout: duration_pb2.Duration
    database_operation_timeout: duration_pb2.Duration
    lease: duration_pb2.Duration
    context_compatibility_route_groups: Mapping[str, list[str]] = field(default_factory=dict)
    admin_service_callers: tuple[str, ...] = ()
    # The settings carry each credential file path; this map names only the Secret key
    # projected there, keyed by connection name.
    connection_credentials: Mapping[str, SecretKey] = field(default_factory=dict)
    setup_script_timeout: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=3600))
    setup_executor_retry: backoff_pb2.ExponentialBackoff | None = None
    code_mode_max_yield_time: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=300))
    code_mode_cell_limits: cell_pb2.CellLimits | None = None
    code_mode_pool_calls: sampler_config.CodeModePoolCallLimits | None = None
    code_mode_pool_reader: sampler_config.CodeModePoolReaderLimits | None = None
    code_mode_supervisor: supervisor_config.Settings | None = None
    executor_initialize_timeout: duration_pb2.Duration = field(
        default_factory=lambda: duration_pb2.Duration(seconds=30)
    )
    executor_reconnect_timeout: duration_pb2.Duration = field(
        default_factory=lambda: duration_pb2.Duration(seconds=120)
    )
    executor_cleanup_timeout: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=5))
    interrupt_cleanup_timeout: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=15))
    history_export_timeout: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=30))
    effect_journal_timeout: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=5))
    provider_response_header_timeout: duration_pb2.Duration = field(
        default_factory=lambda: duration_pb2.Duration(seconds=120)
    )
    provider_idle_timeout: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=600))
    provider_progress_lease_coalescing: duration_pb2.Duration = field(
        default_factory=lambda: duration_pb2.Duration(seconds=30)
    )
    provider_retry: backoff_pb2.ExponentialBackoff = field(
        default_factory=lambda: backoff_pb2.ExponentialBackoff(
            initial=duration_pb2.Duration(seconds=1), max=duration_pb2.Duration(seconds=30), multiplier=2
        )
    )
    provider_retry_window: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=600))
    provider_batch_events: int | None = None
    provider_read_buffer_bytes: int | None = None
    provider_attempt_budget: int | None = None
    turn_timeout: duration_pb2.Duration | None = None
    actions: sampler_config.Actions | None = None
    history_export_page_entries: int | None = None
    history_export_pages_per_turn: int | None = None
    history_export_coalesce_window: duration_pb2.Duration | None = None
    history_export_coalesce_entries: int | None = None
    event_block_profile: history_config.EventBlockProfile | None = None


@dataclass(frozen=True)
class EgressProps:
    # The interception CA's Secret/Bundle/ConfigMap name; the Pod setup
    # mounts the ConfigMap by the same name.
    ca_secret_name: str
    credentials_namespace: str
    replicas: ReplicaProfile
    traffic_distribution: str | None
    # Restrict placement and spread across these zones; None retains caller placement.
    zones: tuple[str, ...] | None = None
    # Static relay clients outside the runner namespace; admission is not an egress grant.
    external_workload_namespaces: tuple[str, ...] = ()
    # Those of them holding standing workload registrations, whose SVIDs the proxy resolves.
    standing_workload_namespaces: tuple[str, ...] = ()

    feature_gates: FeatureGates | None = None
    github_api: GitHubAPI | None = None

    def __post_init__(self) -> None:
        if outside := set(self.standing_workload_namespaces) - set(self.external_workload_namespaces):
            raise ValueError(f"standing workload namespaces must be external workload namespaces: {sorted(outside)}")


@dataclass(frozen=True)
class AppProps:
    config: app_config.Settings
    # Where a browser reaches the app, which OIDC redirects return to.
    origin: str
    oidc_issuer: str
    # staging's OIDC provider is the in-cluster Authentik Service, reached both by its
    # public hostname and directly.
    reach_incluster_authentik: bool
    # The OIDC client secret and the session signing key can have separate owners.
    # The k3s fixture leaves this at `agentplane-oidc`; staging uses an ESO-generated Secret.
    oidc_session_secret_name: str = "agentplane-oidc"

    @property
    def hostname(self) -> str:
        hostname = urlsplit(self.origin).hostname
        assert hostname is not None, f"app origin has no hostname: {self.origin!r}"
        return hostname


@dataclass(frozen=True)
class BearerMcpMount:
    """The environment's copy of one static-bearer MCP backend's bearer Secret, mounted in `mount_dir`
    for an `action_groups` entry's `bearer_file` to name as `path`."""

    name: str
    secret_name: str
    secret_key: str
    file_name: str = "bearer-token"
    optional: bool = False

    @property
    def mount_dir(self) -> str:
        return f"/run/secrets/{self.name}"

    @property
    def path(self) -> str:
        return f"{self.mount_dir}/{self.file_name}"


@dataclass(frozen=True)
class WebPushProps:
    """The Action Service's Web Push identity; its VAPID private key is `secret_name`'s
    `private-key-pem`."""

    subject: str
    public_base_url: str
    allowed_push_hosts: Sequence[str]
    secret_name: str


@dataclass(frozen=True)
class ServiceActionGroupProps:
    """The caller Identity profile for History waits."""

    caller_profile_id: Key


class ExposedServiceKey(StrEnum):
    """An exposed service's Action group key and MCP tool prefix (`exposed_services.py`)."""

    ENVIRONMENTS = "environments"
    EXECUTOR = "executor"
    PROCESSES = "processes"
    SESSIONS = "sessions"
    HISTORY = "history"
    DOCS = "docs"
    THREADS = "threads"
    ACTIONS = "actions"
    POLICY = "policy"
    EGRESS_RULES = "egress_rules"
    EGRESS_ADMIN = "egress_admin"


@dataclass(frozen=True)
class ActionsProps:
    """This environment's Actions settings and secret wiring."""

    operator_oidc: operator_config_pb2.OperatorOidc | None
    # Its own namespace included; the Action Service watches policies in its own.
    caller_service_account_namespaces: frozenset[str]
    mcp_servers: Mapping[Key, action_config_pb2.McpServer]
    action_groups: Mapping[Key, action_config_pb2.ActionGroup]
    execution_profiles: Mapping[Key, action_config_pb2.ExecutionProfile] = field(default_factory=dict)
    # Enable only after releasing the matching Action Service receiver image.
    central_sampler_session_delegation: bool = False
    # Public origin for upstream client metadata; None omits public exposure.
    hostname: str | None = None
    mcp_client_metadata: action_config_pb2.McpClientMetadata | None = None
    web_push: WebPushProps | None = None
    # Keys for upstream MCP OAuth clients mounted for Action Service linkage; none mounts nothing.
    oauth_secret_items: Sequence[str] = ()
    # None omits the corresponding GitHub credential volume and mount.
    github_mcp_client_secret_name: str | None = None
    bearer_mcp_mounts: Sequence[BearerMcpMount] = ()
    # CiliumNetworkPolicy egress rules appended after the shared DNS/kube-apiserver/
    # postgres rules: this environment's OIDC provider, MCP servers, ...
    extra_egress: Sequence[CiliumNetworkPolicySpecEgress] = field(default_factory=tuple)
    # Exposed services offer direct tools. A caller profile also enables their reflected Actions.
    exposed_services: frozenset[ExposedServiceKey] = frozenset()
    exposed_caller_profile_id: Key | None = None
    history_wait: ServiceActionGroupProps | None = None
    environment_wait: ServiceActionGroupProps | None = None

    def __post_init__(self) -> None:
        if (
            ExposedServiceKey.PROCESSES in self.exposed_services
            and ExposedServiceKey.EXECUTOR not in self.exposed_services
        ):
            raise ValueError("ProcessService requires the Identity Executor route")
        if not self.exposed_services and self.exposed_caller_profile_id is not None:
            raise ValueError("exposed_caller_profile_id requires exposed_services")


@dataclass(frozen=True)
class McpEdgeProps:
    """The independently staged MCP/Connection authority; no Actions settings imply its scope."""

    operator_oidc: operator_config_pb2.OperatorOidc
    oauth_secret_name: str | None
    hostname: str | None
    extra_egress: Sequence[CiliumNetworkPolicySpecEgress] = field(default_factory=tuple)


@dataclass(frozen=True)
class GitHubAppProps:
    app_id: int
    secret_name: str


@dataclass(frozen=True)
class EnvironmentOwnership:
    """The Environment controller's pass bound, and how long a crashed controller's claims block its successor."""

    writer_timeout: duration_pb2.Duration
    # The receiver requires more than two writer passes.
    duration: duration_pb2.Duration


@dataclass(frozen=True)
class Environment:
    namespace: str
    # The Namespace's `description` annotation.
    description: str
    replicas: ReplicaProfile
    # Whether the History Service's writers remove an item's streamed delta entries once its
    # completion provably holds them (agentplane/history_service/README.md#delta-settlement).
    settle_deltas: bool
    history_commit_entry_limit: int
    history_commit_byte_limit: int
    history_frame_queue_limit: int
    llm_ingress: LlmIngressProps
    egress: EgressProps
    app: AppProps | None
    actions: ActionsProps
    mcp_edge: McpEdgeProps
    # Whether this environment has VM Environments: their setup (environment_vm.py) and the egress
    # relay for their KubeVirt launchers (launcher_relay.py).
    vm_environments: bool
    runtime_deadlines: env_config.RuntimeDeadlines
    # The Pod executor's transport; VMs supply theirs on vm_executor.transport.
    pod_executor_transport: env_config.ExecutorTransport
    pod_execution_limits: env_config.ExecutionLimits
    # Deploy compatible readers before enabling providers, then switch clients.
    history_event_block_writes: bool = False
    history_event_block_profile: history_config.EventBlockProfile | None = None
    # Deployment-published runtime facts shared with the co-hosted discovery service.
    runtime_catalog: catalog_pb2.Catalog | None = None
    # Caller-supplied Pod selectors are denied unless this deployment explicitly allows them.
    pod_node_selector_allowlist: environments_config.PodNodeSelectorAllowlist = field(
        default_factory=environments_config.PodNodeSelectorAllowlist
    )
    # Query the cluster Mimir gateway for Environment resource readings.
    resource_metrics_enabled: bool = False
    runtime_watch_heartbeat_timeout: duration_pb2.Duration = field(
        default_factory=lambda: duration_pb2.Duration(seconds=30)
    )
    quiesce_timeout: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=30))
    environment_ownership: EnvironmentOwnership = field(
        default_factory=lambda: EnvironmentOwnership(
            writer_timeout=duration_pb2.Duration(seconds=45), duration=duration_pb2.Duration(seconds=120)
        )
    )
    # The shortest idle suspend duration EnvironmentService accepts.
    minimum_idle_suspend_after: duration_pb2.Duration = field(default_factory=lambda: duration_pb2.Duration(seconds=60))
    storage_pool_writers: frozenset[str] = frozenset()
    identity_binders: frozenset[str] = frozenset()
    # This grants all four unary Volume RPCs, independently of any Action profile.
    volume_managers: frozenset[str] = frozenset()
    # Direct access to create and observe retained Volumes, without list or delete.
    volume_provisioners: frozenset[str] = frozenset()
    # Services trusted to authorize any supplied Volumes before creation.
    direct_creators: frozenset[str] = frozenset()
    service_deleters: frozenset[str] = frozenset()
    native_session_handoff: bool = False
    # Static services that should retain replicas across hosts.
    hostname_spread_services: frozenset[str] = frozenset()
    # None keeps the central code-mode service, its route, and its cross-service grants absent.
    central_sampler: CentralSamplerProps | None = None
    # Guest sizing and Runner cgroup budgets shared by the VM setup and guest config seed.
    vm_resources: env_config.GuestResources | None = None
    vm_executor: env_config.Executor | None = None
    # Whether runner Pods delegate Codex command execution to a companion with its own PID namespace.
    isolated_codex_executor: bool = True
    # Whether a VM Environment's serial console is a root shell, for whoever holds the VMI `console`
    # subresource. Only meaningful with `vm_environments`.
    vm_console_autologin: bool = False
    threads: bool = False
    github_observer_app: GitHubAppProps | None = None
    # Non-secret environment defaults shared by every runner Pod workload container;
    # the common pod builder applies them, and the runner explicitly forwards these names to harnesses.
    workload_env: Mapping[str, str] = field(default_factory=lambda: {"TZ": "America/Los_Angeles"})
    # Image-owned values inherited by Pod harnesses and Executor processes.
    # Nixpkgs glibc needs TZDIR to resolve the deployment's TZ against the image's zoneinfo.
    harness_inherited_env: Sequence[str] = ("TZDIR",)
