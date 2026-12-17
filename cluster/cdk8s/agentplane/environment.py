"""One `Environment` per Agentplane stack (staging.py, the k3s fixture). Every
construct in this package takes the whole environment and reads what it needs, so a value
two constructs share (the egress CA name the runner template mounts, the namespace) is
written once.
"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from urllib.parse import urlsplit

from agentplane_m_policyset_crds.works.allegedly.m.agentplane import PolicySetSpecForProviderRules
from cdk8s import Duration
from cdk8s_plus_34 import DeploymentStrategy
from cilium_crds.io.cilium import CiliumNetworkPolicySpecEgress
from google.protobuf import struct_pb2

# Aliased: the LLM ingress's config_pb2 is also imported.
from agentplane.action_service import config_pb2 as action_config_pb2
from agentplane.action_service.catalog import Key

# Aliased: the LLM Ingress's config_pb2 below holds this module's other config messages.
from agentplane.app import config_pb2 as app_config
from agentplane.egress.config_pb2 import FeatureGates

# Aliased: the LLM ingress schema module is also `config_pb2`.
from agentplane.env import config_pb2 as env_config
from agentplane.environments import config_pb2 as environments_config
from agentplane.history_service import config_pb2 as history_config
from agentplane.identity.operator import config_pb2 as operator_config_pb2  # collides with the service config_pb2
from agentplane.llm_ingress import config_pb2
from agentplane.llm_ingress.models import default_attribution

# Aliased: the LLM ingress schema module is also `config_pb2`.
from agentplane.sampler import config_pb2 as sampler_config
from agentplane.sandboxes.runtimeconfig import catalog_pb2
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
    attribution: config_pb2.Attribution = field(default_factory=default_attribution)
    log_llm_requests: bool = False


@dataclass(frozen=True)
class CentralSamplerProps:
    """The opt-in central code-mode service's model contracts and runtime limits."""

    models: Mapping[str, sampler_config.Model]
    connections: Mapping[str, sampler_config.Connection]
    max_live_sessions: int
    rpc_timeout_seconds: int
    lease_seconds: int
    context_compatibility_groups: Mapping[str, list[str]] = field(default_factory=dict)
    admin_service_callers: tuple[str, ...] = ()
    # The settings carry each credential file path; this map names only the Secret key
    # projected there, keyed by connection name.
    connection_credentials: Mapping[str, SecretKey] = field(default_factory=dict)
    executor_initialize_timeout_seconds: int = 30
    # None keeps the sampler's own reconnect budget default.
    executor_reconnect_timeout_seconds: int | None = None
    database_operation_timeout_seconds: int | None = None
    executor_cleanup_timeout_seconds: int | None = None
    interrupt_cleanup_timeout_seconds: int | None = None
    history_export_timeout_seconds: int | None = None
    effect_journal_timeout_seconds: int | None = None
    provider_response_header_timeout_seconds: int | None = None
    provider_idle_timeout_seconds: int | None = None
    provider_batch_events: int | None = None
    provider_read_buffer_bytes: int | None = None
    provider_retry_initial_backoff_seconds: int | None = None
    provider_retry_max_backoff_seconds: int | None = None
    provider_capacity_retry_window_seconds: int | None = None
    provider_retry_window_seconds: int | None = None
    provider_attempt_budget: int | None = None
    turn_timeout_seconds: int | None = None
    actions: sampler_config.Actions | None = None
    context_source_writes: bool = False
    event_block_v2_writes: bool = False
    keep_http_bodies_after_export: bool | None = None
    http_body_gc_batch_size: int | None = None
    http_body_gc_interval_s: int | None = None
    history_export_page_entries: int | None = None
    history_export_pages_per_turn: int | None = None
    history_export_coalesce_window_ms: int | None = None
    history_export_coalesce_entries: int | None = None
    event_block_profile: history_config.EventBlockProfile | None = None


@dataclass(frozen=True)
class EgressProps:
    basic_action_rules: Sequence[PolicySetSpecForProviderRules]
    # The interception CA's Secret/Bundle/ConfigMap name; the runner template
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
    github_author_timeout_seconds: int | None = None
    github_stack_pr_lookup_parallelism: int | None = None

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
class OrchestrationProps:
    presets: struct_pb2.Struct

    # The group's Actions external Connections also see as MCP tools of their own; None offers none.
    direct_tools: frozenset[Key] | None = None
    hidden_actions: frozenset[Key] | None = None
    # Profile IDs are the per-Action authority choices. Profile-selected Actions need request_action, which carries
    # execution_profile_id; direct MCP tools have no profile selector.
    action_profiles: Mapping[Key, frozenset[Key]] = field(default_factory=dict)
    direct_tool_profiles: Mapping[Key, Key] = field(default_factory=dict)


@dataclass(frozen=True)
class ServiceActionGroupProps:
    """One independently enabled service Action group and its optional profile allowlists."""

    direct_tools: frozenset[Key] | None = None
    action_profiles: Mapping[Key, frozenset[Key]] = field(default_factory=dict)
    direct_tool_profiles: Mapping[Key, Key] = field(default_factory=dict)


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
    # None offers no orchestration_v1 group.
    orchestration_v1: OrchestrationProps | None = None
    # Each service-backed group is independently optional.
    environments: ServiceActionGroupProps | None = None
    sessions: ServiceActionGroupProps | None = None
    history: ServiceActionGroupProps | None = None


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
class FirecrackerImageSizes:
    """The launcher's sparse ext4 images: state on the state claim, workspace on the workspace claim."""

    state_mib: int
    workspace_mib: int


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
    # Every runner template's workspace claim request, e.g. "50Gi".
    workspace_claim_size: str
    # Whether this environment retains KubeVirt templates, relay resources and controller access. Defaults off.
    vm_sandboxes: bool = False
    # Deploy compatible readers before enabling providers, then switch clients.
    history_event_block_writes: bool = False
    history_http_body_retention: str | None = None
    history_http_body_gc_batch_size: int | None = None
    history_http_body_gc_interval_s: float | None = None
    # Deployment-published runtime facts shared with the co-hosted discovery service.
    runtime_catalog: catalog_pb2.Catalog | None = None
    # Query the cluster Mimir gateway for Sandbox resource readings.
    resource_metrics_enabled: bool = False
    independent_volume_defaults: bool = False
    native_session_handoff: bool = False
    # Static services that should retain replicas across hosts.
    hostname_spread_services: frozenset[str] = frozenset()
    # None keeps the central code-mode service, its route, and its cross-service grants absent.
    central_sampler: CentralSamplerProps | None = None
    # Optional StorageClass for both claims owned by a VM Sandbox. If unset, they use the runner
    # template's state claim class.
    vm_storage_class: str | None = None
    # Guest sizing and Runner cgroup budgets shared by the VM template and guest config seed.
    vm_resources: env_config.GuestResources | None = None
    vm_executor: env_config.Executor | None = None
    # Opt-in: trusted KVM launcher with same-Pod RAM checkpoints.
    firecracker_sandboxes: bool = False
    # Optional first-stage retirement override. Omitted enables all types whose templates are rendered; retained
    # managed types remain available to recover existing assignments while excluded from new placements.
    enabled_workload_types: frozenset[environments_config.SandboxWorkloadType] | None = None
    # Required with firecracker_sandboxes. A retained checkpoint resumes only under an equal launcher
    # config, so changing these stops existing Firecracker Sandboxes from resuming.
    firecracker_image_sizes: FirecrackerImageSizes | None = None
    # Whether runner Pods delegate Codex command execution to a companion with its own PID namespace.
    isolated_codex_executor: bool = True
    # Whether a VM Sandbox's serial console is a root shell, for whoever holds the VMI `console`
    # subresource. Only meaningful with `vm_sandboxes`.
    vm_console_autologin: bool = False
    notifications_github: GitHubAppProps | None = None
    # Binding scopes delegated (binding_delegation.py) after their catalog entries are removed, so
    # the bindings existing Sandboxes still hold can be cleaned up.
    kubernetes_binding_cleanup_namespaces: frozenset[str] = frozenset()
    # Non-secret environment defaults shared by every runner template workload container;
    # the common pod builder applies them, and the runner explicitly forwards these names to harnesses.
    sandbox_workload_env: Mapping[str, str] = field(default_factory=lambda: {"TZ": "America/Los_Angeles"})
    # Image-owned values explicitly inherited by harnesses. Runtime configuration can override
    # these through harness_environment.values; undeclared Runner variables reach no harness.
    # Nixpkgs glibc needs TZDIR to resolve the deployment's TZ against the image's zoneinfo.
    harness_inherited_env: Sequence[str] = ("TZDIR",)

    def __post_init__(self) -> None:
        managed_types = {environments_config.SANDBOX_WORKLOAD_TYPE_POD}
        if self.vm_sandboxes:
            managed_types.add(environments_config.SANDBOX_WORKLOAD_TYPE_KUBEVIRT_VM)
        if self.firecracker_sandboxes:
            managed_types.add(environments_config.SANDBOX_WORKLOAD_TYPE_FIRECRACKER)
        if self.enabled_workload_types is not None:
            if not isinstance(self.enabled_workload_types, frozenset) or not all(
                type(workload) is int for workload in self.enabled_workload_types
            ):
                raise ValueError("enabled_workload_types must contain SandboxWorkloadType values")
            if environments_config.SANDBOX_WORKLOAD_TYPE_POD not in self.enabled_workload_types:
                raise ValueError("POD must remain enabled")
            if not self.enabled_workload_types <= managed_types:
                raise ValueError("enabled_workload_types must be a subset of rendered managed workload types")
        if self.firecracker_sandboxes and self.vm_resources is None:
            raise ValueError("firecracker_sandboxes requires vm_resources")
        if self.firecracker_sandboxes != (self.firecracker_image_sizes is not None):
            raise ValueError("firecracker_image_sizes is set exactly when firecracker_sandboxes is")
        if self.vm_storage_class is not None:
            if not self.vm_storage_class:
                raise ValueError("vm_storage_class cannot be empty")
            if not self.vm_sandboxes:
                raise ValueError("vm_storage_class requires vm_sandboxes")
