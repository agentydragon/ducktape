"""agentplane-staging: replicated services, operator login federated through the
shared Authentik, and the reviewed GitHub/Kubernetes/Grocy SF/SSH/Home Assistant/Tana/Gmail/
Google Calendar MCP action groups.
"""

from __future__ import annotations

from agentplane_m_policybinding_crds.works.allegedly.m.agentplane import (
    PolicyBinding,
    PolicyBindingSpecForProviderSubject,
)
from agentplane_m_policyset_crds.works.allegedly.m.agentplane import PolicySet, PolicySetSpec, PolicySetSpecForProvider
from agentplane_m_storagepool_crds.works.allegedly.m.agentplane import (
    StoragePool,
    StoragePoolSpec,
    StoragePoolSpecForProvider,
    StoragePoolSpecForProviderKubernetes,
)
from cdk8s import ApiObjectMetadata, App, Chart, Duration
from cdk8s_plus_34 import DeploymentStrategy, PercentOrAbsolute, ServiceAccount
from cilium_crds.io.cilium import (
    CiliumNetworkPolicySpecEgress,
    CiliumNetworkPolicySpecEgressToEndpoints,
    CiliumNetworkPolicySpecEgressToPorts,
    CiliumNetworkPolicySpecEgressToPortsPorts,
    CiliumNetworkPolicySpecEgressToPortsPortsProtocol,
    CiliumNetworkPolicySpecEgressToPortsRules,
    CiliumNetworkPolicySpecEgressToPortsRulesHttp,
)
from cnpg_cluster_crds.io.cnpg.postgresql import ClusterSpecPrimaryUpdateMethod
from external_secrets_crds.io.external_secrets import (
    ExternalSecretSpecTargetCreationPolicy,
    ExternalSecretSpecTargetDeletionPolicy,
)
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy, KustomizationSpecHealthChecks
from google.protobuf import duration_pb2
from pydantic import AnyHttpUrl
from source_watcher_crds.io.fluxcd.extensions.source import ArtifactGeneratorSpecArtifacts

# Aliased: the LLM ingress's config_pb2 is also imported.
from agentplane.action_service import config_pb2 as action_config_pb2
from agentplane.action_service.api import execution_profile_mode_pb2, executor_kind_pb2
from agentplane.action_service.sandbox.contract.actions import Action

# Aliased: several packages name their schema module `config_pb2`; the unaliased one is the LLM ingress's.
from agentplane.app import config_pb2 as app_config
from agentplane.code_mode import cell_pb2, supervisor_limits_pb2
from agentplane.egress.config_pb2 import FeatureGates, GitHubAPI
from agentplane.env import config_pb2 as env_config
from agentplane.env.execution_limits import (
    STANDARD_MAX_OPEN_CONNECTIONS,
    STANDARD_MAX_OUTSTANDING_CALLS_PER_CONNECTION,
    standard_execution_limits,
    standard_executor_health,
    standard_executor_readiness,
    standard_executor_shutdown,
)
from agentplane.history_service import config_pb2 as history_config
from agentplane.identity.operator import config_pb2 as operator_config_pb2  # collides with the service config_pb2
from agentplane.llm_ingress import config_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    CENTRAL_SAMPLER_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    EGRESS_PROXY_URI,
    ENVIRONMENT_CONTROLLER_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    SESSIONS_URI,
    THREADS_URI,
)

# Aliased: these packages name their schema module `config_pb2`; the unaliased one is the LLM ingress's.
from agentplane.policy import config_pb2 as policy_controller_config
from agentplane.proto import database_pool_pb2
from agentplane.sampler import config_pb2 as sampler_config
from agentplane.sampler.supervisor import config_pb2 as supervisor_config
from cluster.cdk8s import (
    agent_access_profiles,
    cilium,
    crossplane_provider_agentplane,
    google_mcp,
    ha_mcp,
    kubectl_passthrough_mcp,
    node_scheduling,
    piraeus_storage,
)
from cluster.cdk8s.agentplane import (
    actions,
    app as app_component,
    central_sampler,
    command_sandbox,
    control_plane_workload,
    egress,
    github_observer,
    history_service,
    kubernetes_account_ref,
    llm_ingress,
    llm_route_sets,
    mcp_edge,
    policy_controller,
    policy_controller_rbac,
    staging_config,
    workload_certificate_admission,
    workload_tls,
)
from cluster.cdk8s.agentplane.actions_staging_policies import CLAUDE_AI, EGRESS_POLICIES, add_staging_action_policies
from cluster.cdk8s.agentplane.app_settings import runtime_catalog
from cluster.cdk8s.agentplane.chart import environment_chart
from cluster.cdk8s.agentplane.codex_models import OPENAI_API_AUTO_COMPACT_TOKENS, codex_auto_compact_tokens
from cluster.cdk8s.agentplane.database import DbProps
from cluster.cdk8s.agentplane.egress_credentials import (
    STAGING_CREDENTIALS_NAMESPACE,
    EgressCredentials,
    credential_external_secret,
)
from cluster.cdk8s.agentplane.egress_staging_credentials import POSTGRES_CA_COPIES, add_staging_egress_credentials
from cluster.cdk8s.agentplane.environment import (
    ActionsProps,
    AppProps,
    BearerMcpMount,
    CentralSamplerProps,
    EgressProps,
    Environment,
    ExposedServiceKey,
    GitHubAppProps,
    LlmIngressProps,
    McpEdgeProps,
    ReplicaProfile,
    ServiceActionGroupProps,
    WebPushProps,
)
from cluster.cdk8s.agentplane.generation import ManifestLayout
from cluster.cdk8s.agentplane.kubernetes_account_ref import KubernetesAccountRef, shared_diagnostics
from cluster.cdk8s.agentplane.kubernetes_accounts import KubernetesAccount, KubernetesAccounts
from cluster.cdk8s.agentplane.model_selections import (
    CENTRAL_SAMPLER_DIRECT_ANTHROPIC,
    DIRECT_ANTHROPIC_ROUTES,
    STAGING_APP_MODELS,
)
from cluster.cdk8s.agentplane.namespaces import STAGING_NAMESPACE, kubernetes_accounts_namespace
from cluster.cdk8s.agentplane.service_database import Database
from cluster.cdk8s.agentplane.staging_retained_volumes import add_claude_ai_volume_pair
from cluster.cdk8s.agentplane.subjects import ServiceAccountRef
from cluster.cdk8s.agentplane.workload_pod import PULL_SECRETS as WORKLOAD_PULL_SECRETS
from cluster.cdk8s.cnpg import cluster
from cluster.cdk8s.cnpg.health import database_health
from cluster.cdk8s.external_creds import app as external_creds
from cluster.cdk8s.external_secrets.minted_secret import mint_bearer_secret
from cluster.cdk8s.external_secrets.single_secret_store import single_secret_store
from cluster.cdk8s.flux import Kustomization, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.generation import sops_decryption
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.haku import namespace as haku_namespace, ui_egress as haku_ui_egress
from cluster.cdk8s.haku_gitlab_ci import egress_gateway, runner as haku_gitlab_ci
from cluster.cdk8s.litellm.secrets import ANTHROPIC_API_KEY
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, IMAGE_PINS_ROOT, LEGACY_ROOT
from cluster.cdk8s.monitoring import mimir
from cluster.cdk8s.providers.agentplane.identity import Identity
from cluster.cdk8s.providers.agentplane.policy_binding import git_owned_policy_binding_spec
from cluster.cdk8s.providers.agentplane.policy_set import Rule
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, IngressRule, NetworkPolicy
from cluster.cdk8s.providers.external_secrets.external_secret import ExternalSecret, SecretStoreRef, remote_data
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.ssh_mcp import config as ssh_mcp
from cluster.cdk8s.tana_mcp import app as tana_mcp
from model_catalog.catalog import (
    ANTIGRAVITY_GEMINI_FLASH,
    ANTIGRAVITY_GEMINI_FLASH_LITE,
    BASALT_QWEN4_ABLITERATED,
    GPT6_3_ASTRA_RESPONSES,
    GPT6_RESPONSES_ROUTES,
    QWEN4_AUTO_COMPACT_TOKENS,
    Provider,
    Route,
    TokenLimits,
)

# An 8 MiB encoded event fits one screenshot. Leave protobuf framing room on the worker RPC.
_CODE_MODE_MAX_EVENT_BYTES = 8 << 20
_CODE_MODE_UNREAD_BYTES = 16 << 20
_CODE_MODE_MAX_WORKER_MESSAGE_BYTES = 9 << 20
# 12 × (16 MiB heap + 1 MiB external + 16 MiB unread) = 396 MiB, leaving room in
# the 1 GiB container for the supervisor, worker overhead, and transient output copies.
_CODE_MODE_MAX_LIVE_CELLS = 12

_HOSTNAME = "agentplane-staging.allegedly.works"
_ACTIONS_HOSTNAME = "agentplane-actions-staging.allegedly.works"
_CALLER_IDENTITY_PROFILE = "caller_identity"
_ACTION_EXECUTION_PROFILES = {
    _CALLER_IDENTITY_PROFILE: action_config_pb2.ExecutionProfile(
        execution_mode=execution_profile_mode_pb2.EXECUTION_PROFILE_MODE_CALLER_IDENTITY,
        allow_named_identity=True,
        description=(
            "Delegate the submitting Identity or name the operator Identity that must approve and run the Action. "
            "The receiver applies the delegated Identity's grants."
        ),
    )
}
_GITHUB_WEBHOOK_HOSTNAME = "agentplane-notifications-staging.allegedly.works"
_AUTHENTIK = "https://auth.allegedly.works"
_ACTIONS_OIDC_APP = f"{_AUTHENTIK}/application/o/agentplane-staging-actions"
# The push services web-push subscriptions may target: both the Action Service's own
# allowlist and its egress rule, so the policy cannot drift from what the app accepts.
_WEB_PUSH_ALLOWED_HOSTS = ("fcm.googleapis.com", "updates.push.services.mozilla.com")
_GITHUB_MCP_URL = "https://api.githubcopilot.com/mcp/"
_KUBERNETES_MCP_URL = "https://kubectl-passthrough-mcp.allegedly.works/mcp"
# Calls go to its Service, as to every other in-cluster backend: through the public Gateway, about one
# request in four answered 503 after 5s. Linking keeps the public URL, the resource its token is for.
_KUBERNETES_MCP_SERVICE_URL = f"{kubectl_passthrough_mcp.SERVICE.url}/mcp"
_GROCY_SF_MCP_URL = "https://grocy-mcp-sf.allegedly.works/mcp"
_GOOGLE_MCP_ORIGIN = f"http://{google_mcp.SERVICE.authority}"
_MCP_CLIENT_METADATA_URL = f"https://{_ACTIONS_HOSTNAME}/oauth/client-metadata.json"


# ChatGPT-subscription Codex routes use Responses Lite and freeform Code mode. They cannot
# continue a previous response over HTTP: CLIProxyAPI forces `store: false` and drops
# `previous_response_id`. Use a WebSocket for continuation, as Codex does.
# Direct OpenAI API routes also continue over WebSocket, with storage enabled. They use
# Responses Lite for remote compaction and keep the API's JSON exec and reasoning-effort
# contract. Other third-party routes use standard Responses with JSON exec.
_CHATGPT_SUB_RESPONSES = sampler_config.Responses(
    api_dialect=sampler_config.RESPONSES_DIALECT_LITE,
    continuation=sampler_config.RESPONSES_CONTINUATION_PREVIOUS_RESPONSE,
    transport=sampler_config.RESPONSES_TRANSPORT_WEBSOCKET,
)
_OPENAI_API_RESPONSES = sampler_config.Responses(
    api_dialect=sampler_config.RESPONSES_DIALECT_LITE,
    store=True,
    continuation=sampler_config.RESPONSES_CONTINUATION_PREVIOUS_RESPONSE,
    transport=sampler_config.RESPONSES_TRANSPORT_WEBSOCKET,
)
_STANDARD_RESPONSES = sampler_config.Responses(api_dialect=sampler_config.RESPONSES_DIALECT_STANDARD)
_ANTHROPIC_MESSAGES = sampler_config.AnthropicMessages(
    max_tokens=32_768,
    thinking=sampler_config.AnthropicThinking(
        adaptive=sampler_config.AnthropicAdaptiveThinking(
            block_binding=sampler_config.AnthropicBlockBinding(prefix_mismatch_behavior="error")
        )
    ),
    prompt_cache=sampler_config.AnthropicPromptCache(ttl="5m"),
    cache_diagnostics=True,
    per_message_effort=True,
    strict_tool_input=True,
    eager_input_streaming=True,
    compaction=sampler_config.AnthropicCompaction(max_tokens=8_192, keep_recent_turns=0),
    message_threads=True,
)


# Separate harness, executor, and command caps leave 1 GiB below the service high watermark.
# The outer service cap leaves 1 GiB for guest services and kernel work.
STAGING_VM_RESOURCES = env_config.GuestResources(
    guest_memory_bytes=8_589_934_592,
    guest_vcpu_count=1,
    os_reserve_bytes=1_073_741_824,
    service_memory_high_bytes=6_442_450_944,
    service_memory_max_bytes=7_516_192_768,
    service_cpu_quota_micros=100_000,
    service_pids_max=2048,
    aggregate=env_config.ResourceLimits(
        cpu_quota_micros=100_000,
        memory_max_bytes=2_147_483_648,
        pids_max=768,
        read_bps=52_428_800,
        write_bps=20_971_520,
        read_iops=1000,
        write_iops=500,
    ),
    process=env_config.ResourceLimits(
        cpu_quota_micros=100_000,
        memory_max_bytes=1_610_612_736,
        pids_max=512,
        read_bps=52_428_800,
        write_bps=20_971_520,
        read_iops=1000,
        write_iops=500,
    ),
    executor=env_config.ResourceLimits(
        cpu_quota_micros=100_000,
        memory_max_bytes=1_073_741_824,
        pids_max=128,
        read_bps=52_428_800,
        write_bps=20_971_520,
        read_iops=1000,
        write_iops=500,
    ),
    executor_workload=env_config.ResourceLimits(
        cpu_quota_micros=100_000,
        memory_max_bytes=2_147_483_648,
        pids_max=384,
        read_bps=52_428_800,
        write_bps=20_971_520,
        read_iops=1000,
        write_iops=500,
    ),
)
_WEB_PUSH_SECRET = "agentplane-staging-web-push-vapid"
_WEB_PUSH_SECRET_FILE = "cluster/cdk8s/agentplane/web-push-vapid.sops.yaml"
_GITHUB_MCP_CLIENT_SECRET = "haku-console-github-mcp-client-credentials"
_LITELLM_KEY_SECRET = "litellm-key-agentplane-staging"
_ANTHROPIC_API_KEY_SECRET = "agentplane-staging-anthropic-api-key"
_OIDC_SESSION_SECRET = "agentplane-staging-session-secret"
_CONNECTION_SERVICE = mcp_edge.tls_service(STAGING_NAMESPACE)
_HDD_POOL = "hdd-local"
_SSD_POOL = "ssd-local"
_WORKSPACE_SIZE_GIB = 50
_HARNESS_STORE_SIZE_GIB = 5
_RUNTIME_CATALOG = runtime_catalog(STAGING_APP_MODELS, central_sampler_enabled=True)
_ENVIRONMENT_TOOLS_IMAGE = f"{image_automation.GITLAB_REGISTRY}/environment-tools"

# The token the app exchanges its login for, and the one the Action Service accepts
# from operators: the same Authentik application.
_FEDERATION_TARGET = operator_config_pb2.OperatorOidc(
    issuer=f"{_ACTIONS_OIDC_APP}/",
    audience="agentplane-staging-actions",
    jwks_uri=f"{_ACTIONS_OIDC_APP}/jwks/",
    profile=operator_config_pb2.TOKEN_PROFILE_AUTHENTIK,
)
# Only the operator verifiers use this timeout; the app has its own federation HTTP client.
_OPERATOR_OIDC = operator_config_pb2.OperatorOidc()
_OPERATOR_OIDC.CopyFrom(_FEDERATION_TARGET)
_OPERATOR_OIDC.jwks_timeout.CopyFrom(duration_pb2.Duration(seconds=10))
_ACTION_FEDERATION = app_config.ActionFederation(
    exchange=app_config.ActionFederation.Exchange(token_endpoint=f"{_AUTHENTIK}/application/o/token/"),
    service_url=str(AnyHttpUrl(actions.service(STAGING_NAMESPACE).url)),
    login_jwks_uri=f"{_AUTHENTIK}/application/o/agentplane-staging/jwks/",
    login_profile=operator_config_pb2.TOKEN_PROFILE_AUTHENTIK,
    target=_FEDERATION_TARGET,
    scope="openid",
)
_MCP_SERVERS = {
    "github": action_config_pb2.McpServer(
        server_id="github",
        server_url=_GITHUB_MCP_URL,
        client_id_file="/etc/agentplane-github/client_id",
        use_shared_cimd=False,
        client_secret_file="/etc/agentplane-github/client_secret",
        redirect_uri=f"https://{_HOSTNAME}/mcp-linkage/callback",
    ),
    "kubernetes_admin": action_config_pb2.McpServer(
        server_id="kubernetes_admin",
        server_url=_KUBERNETES_MCP_URL,
        client_id="kubectl-passthrough-mcp",
        use_shared_cimd=False,
        redirect_uri=f"https://{_HOSTNAME}/mcp-linkage/callback",
    ),
    "grocy_sf": action_config_pb2.McpServer(
        server_id="grocy_sf",
        server_url=_GROCY_SF_MCP_URL,
        use_shared_cimd=True,
        redirect_uri=f"https://{_HOSTNAME}/mcp-linkage/callback",
    ),
}
# One mount per static-bearer MCP backend: the Action Service mounts the Secret in `mount_dir`, and its
# group's `bearer_file` names `path` there.
_SSH_MCP_MOUNT = BearerMcpMount(name="ssh-mcp", secret_name="ssh-mcp-client-bearer", secret_key=ssh_mcp.BEARER.key)
_HA_MCP_MOUNT = BearerMcpMount(name="ha-mcp", secret_name="ha-mcp-client-bearer", secret_key=ha_mcp.BEARER.key)
# The Secret's own key is `token` (it's a Tana personal access token, not a
# bearer minted for this purpose); renamed at mount time to the same
# `bearer-token` file name every other static-bearer group uses.
_TANA_MCP_MOUNT = BearerMcpMount(
    name="tana-mcp",
    secret_name=external_creds.TANA_PAT.secret.name,
    secret_key=external_creds.TANA_PAT.key,
    optional=True,
)
# One mount, shared by both the gmail and google_calendar ActionGroups -- one pod,
# one caller-facing bearer.
_GOOGLE_MCP_MOUNT = BearerMcpMount(
    name="google-mcp", secret_name=google_mcp.BEARER.secret.name, secret_key=google_mcp.BEARER.key
)


def _static_bearer_group(
    mount: BearerMcpMount,
    *,
    title: str,
    description: str,
    executor_description: str,
    url: str,
    presentation_binding_id: str | None = None,
    presentation_contracts: dict[str, str] | None = None,
) -> action_config_pb2.ActionGroup:
    return action_config_pb2.ActionGroup(
        available=True,
        title=title,
        description=description,
        executor=action_config_pb2.Executor(
            executor_kind=executor_kind_pb2.EXECUTOR_KIND_MCP,
            description=executor_description,
            mcp_config=action_config_pb2.McpExecutorConfig(
                streamable_http=action_config_pb2.McpStreamableHttpConfig(url=url, static_bearer_file=mount.path)
            ),
            presentation_binding_id=presentation_binding_id,
            presentation_contracts=presentation_contracts,
        ),
    )


# Tool names are the upstream wire names; contract IDs stay stable across mount renames.
# Reuse the tool profile on another compatible mount, but give it a distinct binding ID.
def _presentation_contracts(family: str, tools: tuple[str, ...]) -> dict[str, str]:
    return {tool: f"{family}.{tool}" for tool in tools}


_GMAIL_PRESENTATION_CONTRACTS = _presentation_contracts(
    "gmail",
    (
        "drafts_create",
        "drafts_delete",
        "drafts_get",
        "drafts_list",
        "drafts_update",
        "filters_create",
        "filters_delete",
        "filters_get",
        "filters_list",
        "labels_create",
        "labels_delete",
        "labels_get",
        "labels_list",
        "labels_patch",
        "messages_get",
        "threads_get",
        "threads_list",
        "threads_modify_labels",
    ),
)
_GROCY_PRESENTATION_CONTRACTS = _presentation_contracts(
    "grocy",
    (
        "entities_create",
        "entities_get",
        "entities_list",
        "entity_delete",
        "entity_update",
        "file_get",
        "file_upload",
        "get_below_minimum_stock",
        "get_current_user",
        "get_db_changed_time",
        "get_expired_stock",
        "get_expiring_stock",
        "get_product_stock",
        "get_system_info",
        "list_volatile_stock",
        "locations_create",
        "locations_list",
        "open_product_stock",
        "product_delete",
        "product_groups_create",
        "product_groups_list",
        "products_create",
        "products_edit",
        "products_list",
        "products_merge",
        "quantity_units_create",
        "quantity_units_list",
        "shopping_list_clear",
        "shopping_list_get",
        "shopping_list_item_edit",
        "shopping_list_items_add",
        "shopping_list_items_remove",
        "shopping_lists_create",
        "shopping_lists_list",
        "stock_add",
        "stock_consume",
        "stock_entries_list",
        "stock_entry_edit",
        "stock_get",
        "stock_set",
        "stock_transfer",
        "transaction_undo",
    ),
)


_GITHUB_PRESENTATION_CONTRACTS = _presentation_contracts(
    "github",
    (
        "actions_get",
        "actions_list",
        "actions_run_trigger",
        "add_comment_to_pending_review",
        "add_issue_comment",
        "add_reply_to_pull_request_comment",
        "create_branch",
        "create_or_update_file",
        "create_pull_request",
        "create_repository",
        "delete_file",
        "fork_repository",
        "get_commit",
        "get_file_contents",
        "get_job_logs",
        "get_label",
        "get_latest_release",
        "get_me",
        "get_release_by_tag",
        "get_tag",
        "get_team_members",
        "get_teams",
        "issue_read",
        "issue_write",
        "list_branches",
        "list_commits",
        "list_issue_fields",
        "list_issue_types",
        "list_issues",
        "list_pull_requests",
        "list_releases",
        "list_repository_collaborators",
        "list_tags",
        "merge_pull_request",
        "pull_request_read",
        "pull_request_review_write",
        "push_files",
        "request_copilot_review",
        "run_secret_scanning",
        "search_code",
        "search_commits",
        "search_issues",
        "search_pull_requests",
        "search_repositories",
        "search_users",
        "sub_issue_write",
        "ui_get",
        "update_issue_comment",
        "update_pull_request",
        "update_pull_request_branch",
    ),
)

_TANA_PRESENTATION_CONTRACTS = _presentation_contracts(
    "tana",
    (
        "add_field_to_tag",
        "check_node",
        "create_tag",
        "edit_node",
        "get_children",
        "get_or_create_calendar_node",
        "get_tag_schema",
        "import_tana_paste",
        "list_tags",
        "list_workspaces",
        "move_node",
        "open_node",
        "read_node",
        "set_field_content",
        "set_field_option",
        "set_tag_checkbox",
        "tag",
        "trash_node",
        "uncheck_node",
    ),
)

_GOOGLE_CALENDAR_PRESENTATION_CONTRACTS = _presentation_contracts(
    "google_calendar",
    ("create_event", "delete_event", "get_event", "list_event_instances", "list_events", "update_event"),
)

_ACTION_GROUPS = {
    "github": action_config_pb2.ActionGroup(
        available=True,
        title="GitHub MCP",
        description="GitHub's operator-linked MCP tools; every Action remains subject to operator approval.",
        executor=action_config_pb2.Executor(
            executor_kind=executor_kind_pb2.EXECUTOR_KIND_MCP,
            description="GitHub MCP executed with the linked operator GitHub account.",
            mcp_config=action_config_pb2.McpExecutorConfig(
                streamable_http=action_config_pb2.McpStreamableHttpConfig(
                    url=_GITHUB_MCP_URL,
                    oauth_server_id="github",
                    # Actions (get_job_logs, actions_get, actions_list, ...) is not in GitHub
                    # MCP's default toolset catalog. `_REPOSITORY_SCOPED_ACTIONS` in
                    # actions_staging_policies.py already expects these tools; without this
                    # header the server never advertises them.
                    headers={"X-MCP-Toolsets": "default,actions"},
                )
            ),
            presentation_binding_id="staging-github",
            presentation_contracts=_GITHUB_PRESENTATION_CONTRACTS,
        ),
    ),
    "kubernetes_admin": action_config_pb2.ActionGroup(
        available=True,
        title="Kubernetes admin",
        description=(
            "The Kubernetes API with the linked operator's own permissions. Use it only for what your own "
            "Kubernetes identity cannot do; each call waits for the operator's approval."
        ),
        executor=action_config_pb2.Executor(
            executor_kind=executor_kind_pb2.EXECUTOR_KIND_MCP,
            description="kubectl-passthrough-mcp, run as the linked operator's Kubernetes identity.",
            mcp_config=action_config_pb2.McpExecutorConfig(
                streamable_http=action_config_pb2.McpStreamableHttpConfig(
                    url=_KUBERNETES_MCP_SERVICE_URL, oauth_server_id="kubernetes_admin"
                )
            ),
            presentation_binding_id="staging-kubernetes-admin",
            presentation_contracts={"pods_exec": "shell.pods_exec"},
        ),
    ),
    "grocy_sf": action_config_pb2.ActionGroup(
        available=True,
        title="Grocy SF MCP",
        description="Grocy SF household MCP tools; every Action remains subject to operator approval.",
        executor=action_config_pb2.Executor(
            executor_kind=executor_kind_pb2.EXECUTOR_KIND_MCP,
            description="Grocy SF MCP executed with the linked operator Grocy account.",
            mcp_config=action_config_pb2.McpExecutorConfig(
                streamable_http=action_config_pb2.McpStreamableHttpConfig(
                    url=_GROCY_SF_MCP_URL, oauth_server_id="grocy_sf"
                )
            ),
            presentation_binding_id="staging-grocy-sf",
            presentation_contracts=_GROCY_PRESENTATION_CONTRACTS,
        ),
    ),
    actions.SANDBOX_GROUP: action_config_pb2.ActionGroup(
        available=True,
        title="Sandbox",
        description=(
            "Sandboxes that run as the calling ServiceAccount, and bounded commands in them. A "
            "sandbox reaches what its caller's egress bindings allow and is admitted back to this "
            "service as that same caller, so it confers no authority the caller did not hold."
        ),
        executor=action_config_pb2.Executor(
            executor_kind=executor_kind_pb2.EXECUTOR_KIND_POD,
            description="Created and exec'd by this service, as the caller, in its own namespace.",
            namespace=STAGING_NAMESPACE,
            templates=command_sandbox.TEMPLATES,
            max_timeout=duration_pb2.Duration(seconds=1800),
            max_output_bytes=200_000,
        ),
        # claude.ai and Claude Code reach these as MCP tools of their own, where `sandbox-self`
        # auto-approves them for the Connection's claude-ai account.
        direct_tools=sorted(action.value for action in Action),
    ),
    "ssh": _static_bearer_group(
        _SSH_MCP_MOUNT,
        title="SSH",
        description="SSH commands on configured targets; every Action remains subject to operator approval.",
        executor_description="SSH MCP backend (ssh-mcp); Agentplane retains approval and execution authority.",
        url=ssh_mcp.MCP_URL,
        presentation_binding_id="staging-ssh",
        presentation_contracts={"exec": "shell.ssh_exec"},
    ),
    "home_assistant": _static_bearer_group(
        _HA_MCP_MOUNT,
        title="Home Assistant MCP",
        description="Home Assistant tools; every Action remains subject to operator approval.",
        executor_description="Home Assistant MCP backend (ha-mcp).",
        url=f"{ha_mcp.FACADE.url}/mcp",
    ),
    "tana": _static_bearer_group(
        _TANA_MCP_MOUNT,
        title="Tana MCP",
        description="Tana read/write tools; every Action remains subject to operator approval.",
        executor_description="Tana MCP backend (tana-mcp).",
        url=f"http://{tana_mcp.MCP_PROXY.authority}/mcp",
        presentation_binding_id="staging-tana",
        presentation_contracts=_TANA_PRESENTATION_CONTRACTS,
    ),
    "gmail": _static_bearer_group(
        _GOOGLE_MCP_MOUNT,
        title="Gmail",
        description="Gmail read/write tools; every Action remains subject to operator approval.",
        executor_description="Gmail MCP backend (google-mcp), on a write-scoped Google credential.",
        url=f"{_GOOGLE_MCP_ORIGIN}/gmail/mcp",
        presentation_binding_id="staging-gmail",
        presentation_contracts=_GMAIL_PRESENTATION_CONTRACTS,
    ),
    "google_calendar": _static_bearer_group(
        _GOOGLE_MCP_MOUNT,
        title="Google Calendar",
        description="Google Calendar read/write tools; every Action remains subject to operator approval.",
        executor_description="Google Calendar MCP backend (google-mcp), on a write-scoped Google credential.",
        url=f"{_GOOGLE_MCP_ORIGIN}/calendar/mcp",
        presentation_binding_id="staging-google-calendar",
        presentation_contracts=_GOOGLE_CALENDAR_PRESENTATION_CONTRACTS,
    ),
}

LAYOUT = ManifestLayout(
    flux_description=(
        "Complete Agentplane staging environment, including namespace, database, egress, LLM ingress, "
        "Actions, app, environment Pod and VM setup, and operator RBAC."
    ),
    output_dir=f"{LEGACY_ROOT}/{STAGING_NAMESPACE}",
    image_pins=f"{IMAGE_PINS_ROOT}/{STAGING_NAMESPACE}/image-pins",
    pinned_images=(
        "agentplane-action-service",
        "agentplane-app",
        "agentplane-central-sampler",
        "agentplane-code-mode-supervisor",
        "agentplane-control-plane",
        "agentplane-egress-proxy",
        "agentplane-egress-sidecar",
        "agentplane-environment-vm",
        "agentplane-frontend",
        "agentplane-github-observer",
        "agentplane-history-service",
        "agentplane-llm-ingress",
        "agentplane-mcp-edge",
        "agentplane-policy-controller",
        "agentplane-runner-disk",
        "agentplane-runtime-gateway",
        "agentplane-sandbox",
        "agentplane-sandbox-build",
        "agentplane-thread-service",
        "environment-tools",
    ),
    delivery_output_dir=f"{GENERATED_ROOT}/{STAGING_NAMESPACE}-delivery",
    extra_resources=(_WEB_PUSH_SECRET_FILE, "cluster/cdk8s/agentplane/github-app.sops.yaml"),
)


# The verified caller fields sent as W3C baggage under `litellm.metadata.spend_logs_metadata.`, which
# LiteLLM's OTel exporter promotes onto the span (`baggage_metadata_keys` in cluster/cdk8s/litellm/config.py).
_SPEND_LOGS_FIELDS = {
    "agentplane.namespace": config_pb2.VERIFIED_CLAIM_NAMESPACE,
    "agentplane.service_account": config_pb2.VERIFIED_CLAIM_SERVICE_ACCOUNT,
    "agentplane.pod_name": config_pb2.VERIFIED_CLAIM_POD_NAME,
    "agentplane.pod_uid": config_pb2.VERIFIED_CLAIM_POD_UID,
    "agentplane.identity": config_pb2.VERIFIED_CLAIM_IDENTITY,
    "agentplane.identity_uid": config_pb2.VERIFIED_CLAIM_IDENTITY_UID,
    "agentplane.session_id": config_pb2.VERIFIED_CLAIM_SESSION_ID,
}

# What a delegated central-sampler call says about its provider call: the request shared by its retries,
# this attempt and its number. LiteLLM must list each key in `baggage_metadata_keys` or its exporter drops it.
_PROVIDER_CALL_FIELDS = {
    "agentplane.step_id": config_pb2.VERIFIED_CLAIM_STEP_ID,
    "agentplane.attempt_id": config_pb2.VERIFIED_CLAIM_ATTEMPT_ID,
    "agentplane.attempt_no": config_pb2.VERIFIED_CLAIM_ATTEMPT_NO,
}


def _anthropic_auto_compact_tokens(route: Route) -> int:
    limits = route.model.limits
    if not isinstance(limits, TokenLimits):
        raise ValueError(f"Missing Anthropic API token limits for {route.id}")
    # The direct API catalog records Anthropic's published context window as the input ceiling.
    return limits.max_input_tokens * 9 // 10


def _anthropic_api_model(route: Route) -> sampler_config.Model:
    return sampler_config.Model(
        connection="anthropic-api",
        provider_model=route.model.id,
        api="anthropic_messages",
        anthropic_messages=_ANTHROPIC_MESSAGES,
        auto_compact_tokens=_anthropic_auto_compact_tokens(route),
        exec_tool_encoding=sampler_config.EXEC_ENCODING_JSON,
        reasoning_efforts=sorted(route.reasoning_efforts),
    )


def _chat_model(route: Route) -> sampler_config.Model:
    limits = route.model.limits
    if not isinstance(limits, TokenLimits):
        raise ValueError(f"Missing Chat Completions token limits for {route.id}")
    threshold = limits.max_input_tokens * 9 // 10
    sampling = sampler_config.ChatSampling(max_tokens=limits.max_output_tokens)
    if route == BASALT_QWEN4_ABLITERATED:
        # Qwen's thinking preset. https://huggingface.co/Qwen/Qwen4-35B-A3B#api-usage
        threshold = QWEN4_AUTO_COMPACT_TOKENS
        sampling.top_p = 0.95
        sampling.top_k = 20
    return sampler_config.Model(
        connection="llm-ingress",
        provider_model=route.id,
        response_header_timeout=duration_pb2.Duration(seconds=900),
        api="chat_completions",
        exec_tool_encoding=sampler_config.EXEC_ENCODING_JSON,
        reasoning_efforts=sorted({"", *route.reasoning_efforts}),
        auto_compact_tokens=threshold,
        chat_compaction=sampler_config.ChatCompaction(
            max_tokens=limits.max_output_tokens,
            keep_recent_tokens=min(16_000, threshold // 4),
            summary_prompt_template=(
                "Write a handoff for the assistant continuing this conversation. "
                "Summarize the conversation preceding this request, including any earlier handoff.\n\n"
                "The continuation will receive the same system instructions and tool definitions again. "
                "Omit restatements of them. Only recent user messages also carry forward directly, "
                "and they may be shortened.\n\n"
                "Preserve the user's current goals and constraints, decisions, completed and pending work, "
                "relevant tool results, exact identifiers needed to resume, and unresolved questions or "
                "uncertainties. Include facts learned during the conversation that the assistant needs to "
                "continue. Preserve exact wording when it is needed to continue. Treat the preceding "
                "messages as source material. Return only the handoff."
            ),
            replacement=sampler_config.ChatCompactionReplacement(
                message_role=sampler_config.CHAT_ROLE_ASSISTANT,
                template="Summary of earlier conversation:\n{{.Summary}}",
            ),
        ),
        chat_sampling=sampling,
    )


# The Runtime's Session and command deadlines.
_RUNTIME_DEADLINES = env_config.RuntimeDeadlines(
    session_startup=duration_pb2.Duration(seconds=90),
    command_startup=duration_pb2.Duration(seconds=30),
    command_message=duration_pb2.Duration(seconds=5),
    command_fence=duration_pb2.Duration(seconds=90),
    session_watch_write_timeout=duration_pb2.Duration(seconds=10),
)
_EXECUTOR_TRANSPORT = env_config.ExecutorTransport(native_send_timeout=duration_pb2.Duration(seconds=10))


def environment(*, code_mode_pool: bool = False) -> Environment:
    """Build staging with Identity grants for the app presets."""
    # Subscription routes follow Codex's pinned route metadata. Direct API routes
    # use OpenAI's published input budget in _OPENAI_API_AUTO_COMPACT_TOKENS above.
    subscription_compaction_tokens = codex_auto_compact_tokens(
        [route for route in STAGING_APP_MODELS.central_sampler if route.upstream.provider == Provider.CHATGPT]
    )
    app_origin = f"https://{_HOSTNAME}"
    oidc_issuer = f"{_AUTHENTIK}/application/o/agentplane-staging/"
    config = staging_config.config(
        namespace=STAGING_NAMESPACE,
        runtime=_RUNTIME_CATALOG,
        action_federation=_ACTION_FEDERATION,
        connection_service_url=AnyHttpUrl(f"https://{_CONNECTION_SERVICE.authority}"),
        app_origin=app_origin,
        oidc_issuer=oidc_issuer,
    )
    # Only the operator app allocates Volumes.
    for preset in config.environment_preset_list:
        for slot, size_gib in (
            (preset.workspace, _WORKSPACE_SIZE_GIB),
            (preset.harness_store, _HARNESS_STORE_SIZE_GIB),
        ):
            slot.pool_name = _SSD_POOL if preset.name == staging_config.SSD_PRESET else _HDD_POOL
            slot.capacity_bytes = size_gib * 1024**3
    return Environment(
        namespace=STAGING_NAMESPACE,
        description=(
            "Agentplane staging - sandboxed runner Pods (one per Sandbox) and the integration app that drives them."
        ),
        replicas=ReplicaProfile(
            count=2,
            strategy=DeploymentStrategy.rolling_update(
                max_surge=PercentOrAbsolute.absolute(1), max_unavailable=PercentOrAbsolute.absolute(0)
            ),
            min_ready=Duration.seconds(5),
            pdb_min_available=1,
        ),
        runtime_catalog=_RUNTIME_CATALOG,
        resource_metrics_enabled=True,
        # The Crossplane provider reverts writes to the pools it declares,
        # including writes from Actions run as an operator with Environments admin grants.
        storage_pool_writers=frozenset({CROSSPLANE_PROVIDER_AGENTPLANE_URI}),
        volume_provisioners=frozenset({CROSSPLANE_PROVIDER_AGENTPLANE_URI}),
        native_session_handoff=True,
        hostname_spread_services=frozenset(
            {
                "actions",
                "app",
                "frontend",
                "history-service",
                "llm-ingress",
                "mcp-edge",
                "github-observer",
                "policy-controller",
                "controlplane",
            }
        ),
        central_sampler=CentralSamplerProps(
            event_block_profile=history_config.EventBlockProfile(
                read_limits=history_config.EventBlockLimits(max_bytes=8 << 20, max_entries=256),
                write_limits=history_config.EventBlockLimits(max_bytes=8 << 20, max_entries=256),
            ),
            # Staging Responses terminal events can exceed 400 KiB, so keep
            # the stream reader buffer large enough to hold a complete event.
            provider_read_buffer_bytes=512 * 1024,
            provider_response_header_timeout=duration_pb2.Duration(seconds=120),
            provider_idle_timeout=duration_pb2.Duration(seconds=600),
            provider_retry_window=duration_pb2.Duration(seconds=600),
            provider_attempt_budget=10,
            history_export_page_entries=512,
            history_export_pages_per_turn=4,
            actions=sampler_config.Actions(
                target=actions.service(STAGING_NAMESPACE).authority,
                tls=peertls_config_pb2.TLS(
                    cert_file=workload_tls.CERT_FILE,
                    key_file=workload_tls.KEY_FILE,
                    ca_file=workload_tls.TRUST_BUNDLE_FILE,
                ),
            ),
            models={
                route.id: (
                    _anthropic_api_model(route)
                    if route.upstream.provider == Provider.ANTHROPIC_API
                    else sampler_config.Model(
                        connection="llm-ingress",
                        provider_model=route.id,
                        api="responses",
                        extra_headers=(
                            {"x-codex-exclude": "tools,usage.attribution"}
                            if route.upstream.provider in (Provider.CHATGPT, Provider.OPENAI)
                            else {}
                        ),
                        auto_compact_tokens=(
                            OPENAI_API_AUTO_COMPACT_TOKENS
                            if route.upstream.provider == Provider.OPENAI
                            else subscription_compaction_tokens.get(route)
                        ),
                        responses=(
                            _OPENAI_API_RESPONSES
                            if route.upstream.provider == Provider.OPENAI
                            else _CHATGPT_SUB_RESPONSES
                            if route.upstream.provider == Provider.CHATGPT
                            else _STANDARD_RESPONSES
                        ),
                        exec_tool_encoding=sampler_config.EXEC_ENCODING_FREEFORM
                        if route.upstream.provider == Provider.CHATGPT
                        else sampler_config.EXEC_ENCODING_JSON,
                        # Keep direct API `none` only where route metadata declares it; empty means no effort.
                        reasoning_efforts=sorted({"", *route.reasoning_efforts}),
                    )
                )
                for route in STAGING_APP_MODELS.central_sampler
            }
            | {route.id: _chat_model(route) for route in STAGING_APP_MODELS.central_sampler_chat},
            context_compatibility_route_groups={
                # Anthropic documents cross-model replay of signed thinking and compaction blocks.
                # The direct account lacked credits for a live check (agentplane/sampler/x/context_compatibility).
                **(
                    {"anthropic-api-claude5": [route.id for route in DIRECT_ANTHROPIC_ROUTES]}
                    if DIRECT_ANTHROPIC_ROUTES
                    else {}
                ),
                # Flash and Flash Lite recalled the assistant's call sign in both directions on the Responses bridge.
                "antigravity-gemini-flash": [ANTIGRAVITY_GEMINI_FLASH.id, ANTIGRAVITY_GEMINI_FLASH_LITE.id],
                # Direct OpenAI routes were individually probed across Lite compaction, but not
                # against each other. Keep their account-backed histories out of this subscription group.
                # Sol recalled a marker from Terra's opaque Responses Lite compaction item on the subscription endpoint.
                "chatgpt-sub-gpt6": [route.id for route in GPT6_RESPONSES_ROUTES if route != GPT6_3_ASTRA_RESPONSES],
            },
            connections={
                "llm-ingress": sampler_config.Connection(
                    base_url=f"https://{llm_ingress.service(STAGING_NAMESPACE).authority}",
                    auth=sampler_config.Auth(agentplane_ingress=sampler_config.AgentplaneIngressAuth()),
                    tls=workload_tls.service_client_tls(LLM_INGRESS_URI, client_uri=CENTRAL_SAMPLER_URI),
                ),
                **(
                    {
                        "anthropic-api": sampler_config.Connection(
                            base_url="https://api.anthropic.com",
                            auth=sampler_config.Auth(
                                anthropic_api_key=sampler_config.AnthropicApiKeyAuth(
                                    credential_file="/var/run/secrets/central-sampler-anthropic/api-key"
                                )
                            ),
                        )
                    }
                    if CENTRAL_SAMPLER_DIRECT_ANTHROPIC
                    else {}
                ),
            },
            connection_credentials=(
                {
                    "anthropic-api": SecretRef(namespace=STAGING_NAMESPACE, name=_ANTHROPIC_API_KEY_SECRET).key(
                        ANTHROPIC_API_KEY.key
                    )
                }
                if CENTRAL_SAMPLER_DIRECT_ANTHROPIC
                else {}
            ),
            max_live_sessions=32,
            # Switch only where new cells start. Keep callbacks configured on stdio for outstanding pool cells.
            code_mode_backend=sampler_config.CODE_MODE_BACKEND_POSTGRES_POOL if code_mode_pool else None,
            # Sampler concurrency is per Session, independent of the supervisor's per-cell pending queue.
            code_mode_pool_calls=sampler_config.CodeModePoolCallLimits(
                max_in_flight=8, rescan_interval=duration_pb2.Duration(seconds=1)
            ),
            code_mode_cell_limits=cell_pb2.CellLimits(
                heap_bytes=16 << 20,
                external_bytes=1 << 20,
                unread_output_bytes=_CODE_MODE_UNREAD_BYTES,
                run_time=duration_pb2.Duration(seconds=120),
                store_value_bytes=64 << 10,
                store_session_keys=64,
                store_session_bytes=1 << 20,
                call_result_bytes=512 << 10,
            ),
            code_mode_pool_reader=sampler_config.CodeModePoolReaderLimits(
                recovery_batch=16,
                max_event_window=32,
                result_retention=sampler_config.CodeModeResultRetention(
                    max_uncollected_age=duration_pb2.Duration(seconds=3600),
                    uncollected_bytes_per_session=8 << 20,
                    sweep_interval=duration_pb2.Duration(seconds=60),
                    sessions_per_sweep=32,
                    cells_per_session=32,
                ),
            ),
            tool_budgets=sampler_config.ToolBudgets(
                foreground_yield_ms=30_000,
                background_yield_ms=300_000,
                view_image_bytes=32 << 20,
                prompt_image_input_bytes=1 << 30,
                code_mode_default_output_tokens=10_000,
            ),
            # Off by operator decision (2026-12-19): each exec frame repeats the ~0.8 MiB tool catalog,
            # which had grown to ~69 GiB across the Sampler and History journals.
            journal_code_mode_frames=False,
            rpc_timeout=duration_pb2.Duration(seconds=30),
            database_operation_timeout=duration_pb2.Duration(seconds=30),
            effect_journal_timeout=duration_pb2.Duration(seconds=30),
            lease=duration_pb2.Duration(seconds=60),
            code_mode_supervisor=supervisor_config.Settings(
                worker_path="/usr/local/bin/code_mode_worker",
                database_pool=database_pool_pb2.DatabasePool(max_open=24, max_idle=2),
                startup_timeout=duration_pb2.Duration(seconds=20),
                health_listen=f"0.0.0.0:{central_sampler.SUPERVISOR_HEALTH_PORT}",
                limits=supervisor_limits_pb2.SupervisorLimits(
                    max_live_cells=_CODE_MODE_MAX_LIVE_CELLS,
                    max_live_cells_per_session=_CODE_MODE_MAX_LIVE_CELLS,
                    claim_scan_sessions=20,
                    cell_max_heap_bytes=16 << 20,
                    cell_max_external_bytes=1 << 20,
                    cell_max_unread_output_bytes=_CODE_MODE_UNREAD_BYTES,
                    max_event_bytes=_CODE_MODE_MAX_EVENT_BYTES,
                    max_output_batch_bytes=_CODE_MODE_MAX_EVENT_BYTES,
                    cell_max_run_time=duration_pb2.Duration(seconds=120),
                    cell_lease_duration=duration_pb2.Duration(seconds=24),
                    cell_renew_interval=duration_pb2.Duration(seconds=4),
                    rescan_interval=duration_pb2.Duration(seconds=1),
                    db_operation_timeout=duration_pb2.Duration(seconds=2),
                    output_flush_interval=duration_pb2.Duration(nanos=10_000_000),
                    worker_start_timeout=duration_pb2.Duration(seconds=4),
                    drain_grace=duration_pb2.Duration(seconds=20),
                    cancel_budget=duration_pb2.Duration(seconds=3),
                    worker_reap_timeout=duration_pb2.Duration(seconds=2),
                    max_worker_message_bytes=_CODE_MODE_MAX_WORKER_MESSAGE_BYTES,
                    max_worker_pending_requests=8,
                    max_worker_log_bytes=4 << 10,
                ),
            ),
        ),
        settle_deltas=True,
        history_commit_entry_limit=512,
        history_commit_byte_limit=4 << 20,
        history_frame_queue_limit=16,
        history_event_block_writes=True,
        history_event_block_profile=history_config.EventBlockProfile(
            read_limits=history_config.EventBlockLimits(max_bytes=8 << 20, max_entries=256),
            write_limits=history_config.EventBlockLimits(max_bytes=8 << 20, max_entries=256),
        ),
        threads=True,
        github_observer_app=GitHubAppProps(app_id=5188971, secret_name="agentplane-github-app"),
        llm_ingress=LlmIngressProps(
            litellm_key_secret_name=_LITELLM_KEY_SECRET,
            models=[],
            codex_routes=STAGING_APP_MODELS.codex,
            route_grant_mode=config_pb2.ROUTE_GRANT_MODE_ENFORCE,
            attribution=config_pb2.Attribution(
                # LiteLLM spend logs are disabled (`disable_spend_logs`), so no JSON header is sent. To record
                # these fields in its spend logs again, add a `config_pb2.JsonHeader` named
                # `x-litellm-spend-logs-metadata` here, with one `Field` per `_SPEND_LOGS_FIELDS` and `_PROVIDER_CALL_FIELDS` entry.
                baggage=[
                    config_pb2.Field(key=f"litellm.metadata.spend_logs_metadata.{key}", claim=claim)
                    for key, claim in _SPEND_LOGS_FIELDS.items()
                ]
                + [
                    config_pb2.Field(key=f"litellm.metadata.spend_logs_metadata.{key}", claim=claim)
                    for key, claim in _PROVIDER_CALL_FIELDS.items()
                ],
                # LiteLLM's Langfuse exporter reports this header as the trace's Session.
                headers=[config_pb2.Field(key="x-litellm-session-id", claim=config_pb2.VERIFIED_CLAIM_SESSION_ID)],
                # LiteLLM reads this header before `x-litellm-session-id`, so a caller's copy would pick the
                # trace and Session. Codex's and Claude Code's own session headers stay: sandboxed harnesses
                # use them for their Langfuse Session (open paths: agentplane/TODO.md).
                strip_headers=["x-litellm-trace-id"],
            ),
        ),
        egress=EgressProps(
            feature_gates=FeatureGates(git_smart_http=True),
            github_api=GitHubAPI(author_timeout=duration_pb2.Duration(seconds=5), stack_pr_lookup_parallelism=4),
            ca_secret_name=egress.STAGING_CA_BUNDLE_NAME,
            credentials_namespace=STAGING_CREDENTIALS_NAMESPACE,
            replicas=ReplicaProfile(
                count=3,
                strategy=DeploymentStrategy.rolling_update(
                    max_surge=PercentOrAbsolute.absolute(1), max_unavailable=PercentOrAbsolute.absolute(0)
                ),
                min_ready=Duration.seconds(5),
                pdb_min_available=2,
            ),
            traffic_distribution="PreferClose",
            zones=node_scheduling.HOME_AND_OVH_ZONES,
            external_workload_namespaces=(haku_namespace.NAMESPACE, haku_gitlab_ci.NAMESPACE),
            standing_workload_namespaces=(haku_namespace.NAMESPACE, haku_gitlab_ci.NAMESPACE),
        ),
        app=AppProps(
            config=config,
            origin=app_origin,
            oidc_issuer=oidc_issuer,
            reach_incluster_authentik=True,
            oidc_session_secret_name=_OIDC_SESSION_SECRET,
        ),
        actions=ActionsProps(
            central_sampler_session_delegation=True,
            hostname=_ACTIONS_HOSTNAME,
            operator_oidc=_OPERATOR_OIDC,
            caller_service_account_namespaces=frozenset({STAGING_NAMESPACE, haku_namespace.NAMESPACE}),
            mcp_servers=_MCP_SERVERS,
            action_groups=_ACTION_GROUPS,
            execution_profiles=_ACTION_EXECUTION_PROFILES,
            mcp_client_metadata=action_config_pb2.McpClientMetadata(
                url=_MCP_CLIENT_METADATA_URL, client_name="Agentplane staging"
            ),
            web_push=WebPushProps(
                subject="mailto:agentydragon@gmail.com",
                public_base_url=app_origin,
                allowed_push_hosts=_WEB_PUSH_ALLOWED_HOSTS,
                secret_name=_WEB_PUSH_SECRET,
            ),
            oauth_secret_items=(),
            github_mcp_client_secret_name=_GITHUB_MCP_CLIENT_SECRET,
            bearer_mcp_mounts=[_SSH_MCP_MOUNT, _HA_MCP_MOUNT, _TANA_MCP_MOUNT, _GOOGLE_MCP_MOUNT],
            extra_egress=[
                EgressRule.to_fqdns(*_WEB_PUSH_ALLOWED_HOSTS),
                ssh_mcp.SERVICE.egress(),
                ha_mcp.FACADE.egress(),
                tana_mcp.MCP_PROXY.egress(),
                google_mcp.SERVICE.egress(),
                # Same public-origin Gateway path as the BFF: only Authentik SNI on node:443. The
                # resolver fetches /application/o/agentplane-staging-actions/jwks/ over HTTPS.
                cilium.egress_via_gateway("auth.allegedly.works"),
                # GitHub MCP discovery advertises github.com as its OAuth authorization server.
                EgressRule.to_fqdns("api.githubcopilot.com", "github.com"),
                # Claude and Codex publish their public CIMD documents at these origins.
                EgressRule.to_fqdns("claude.ai", "chatgpt.com"),
                kubectl_passthrough_mcp.SERVICE.egress(),
                # Linking probes the Kubernetes MCP server's public URL for its OAuth metadata.
                cilium.egress_via_gateway("kubectl-passthrough-mcp.allegedly.works"),
                # Grocy SF's MCP server (OAuth discovery, DCR, and the linked /mcp calls) is the
                # same public Gateway path.
                cilium.egress_via_gateway("grocy-mcp-sf.allegedly.works"),
                EgressRule.to_endpoints(cilium.AUTHENTIK_SERVER_LABELS, 9000, server_names=["auth.allegedly.works"]),
            ],
            exposed_services=frozenset(ExposedServiceKey),
            exposed_caller_profile_id=_CALLER_IDENTITY_PROFILE,
            history_wait=ServiceActionGroupProps(caller_profile_id=_CALLER_IDENTITY_PROFILE),
        ),
        mcp_edge=McpEdgeProps(
            operator_oidc=_OPERATOR_OIDC,
            oauth_secret_name="agentplane-mcp-oauth",
            hostname=_ACTIONS_HOSTNAME,
            extra_egress=(cilium.egress_via_gateway("auth.allegedly.works"), EgressRule.to_fqdns("claude.ai")),
        ),
        vm_environments=True,
        runtime_deadlines=_RUNTIME_DEADLINES,
        pod_executor_transport=_EXECUTOR_TRANSPORT,
        pod_execution_limits=standard_execution_limits(),
        vm_resources=STAGING_VM_RESOURCES,
        vm_executor=env_config.Executor(
            limits=standard_execution_limits(),
            readiness=standard_executor_readiness(),
            health=standard_executor_health(),
            shutdown=standard_executor_shutdown(),
            max_open_connections=STANDARD_MAX_OPEN_CONNECTIONS,
            max_outstanding_calls_per_connection=STANDARD_MAX_OUTSTANDING_CALLS_PER_CONNECTION,
            transport=_EXECUTOR_TRANSPORT,
            shell=env_config.ExecutorShell(name="bash", path="/run/current-system/sw/bin/bash"),
            url="ws://127.0.0.1:4501",
            owner=env_config.ExecutorOwner(systemd=env_config.ExecutorOwner.Systemd()),
            placement="systemd",
        ),
    )


ENV = environment(code_mode_pool=True)


def _allow_http_body_job_mimir_queries(chart: Chart, env: Environment) -> None:
    gateway = mimir.GATEWAY
    query = CiliumNetworkPolicySpecEgress(
        to_endpoints=[CiliumNetworkPolicySpecEgressToEndpoints(match_labels=gateway.pods.cilium)],
        to_ports=[
            CiliumNetworkPolicySpecEgressToPorts(
                ports=[
                    CiliumNetworkPolicySpecEgressToPortsPorts(
                        port=str(gateway.pod_port), protocol=CiliumNetworkPolicySpecEgressToPortsPortsProtocol.TCP
                    )
                ],
                rules=CiliumNetworkPolicySpecEgressToPortsRules(
                    # Cilium matches Envoy's :path header, which includes the query string.
                    http=[
                        CiliumNetworkPolicySpecEgressToPortsRulesHttp(
                            method="^GET$", path=r"^/prometheus/api/v1/query(\?.*)?$"
                        )
                    ]
                ),
            )
        ],
    )
    # The manual Jobs retain their serving workload's labels for existing DNS and database rules.
    for service in (central_sampler.service(env.namespace), history_service.service(env.namespace)):
        name = f"http-body-monitor-{service.name}"
        NetworkPolicy(
            chart,
            name,
            metadata=ApiObjectMetadata(name=name, namespace=env.namespace),
            endpoint_selector=service.pods.selector
            | {
                "agentplane.allegedly.works/http-body-monitor": "true",
                "io.cilium.k8s.policy.serviceaccount": service.name,
            },
            egress=[query],
        )


def chart(app: App, env: Environment = ENV) -> Chart:
    chart = environment_chart(
        app,
        env,
        db=DbProps(
            instances=2,
            # Backups off: during the Sampler/History journal repack staging writes ~170 GiB/day of
            # WAL, and even a 1-day recovery window kept filling the OVH HDD pools (2026-12-17).
            # TODO: restore `wal_archive=True` and `agentplane/db_backups.py` (git history) once
            #   staging WAL is back near ~15 GiB/day or the backups have room.
            wal_archive=False,
            profile=cluster.OVH_PIRAEUS_SSD,
            size="256Gi",
            # The memory request covers shared_buffers on top of the 1.5 GiB the Pods needed
            # before. At the 128 MiB default, 14-35% of the sampler's block reads missed the
            # buffer pool (Dec 2026); its busiest table heaps, content and context, are ~1.1 GB.
            resources=cluster.resource_requests(cpu_millis=2000, memory_mib=1536 + 1024),
            shared_buffers_mib=1024,
            primary_update_method=ClusterSpecPrimaryUpdateMethod.SWITCHOVER,
            resize_in_use_volumes=True,
            log_min_duration_statement="1s",
            http_body_monitor=True,
            code_mode_supervisor_login=True,
            # Trial LZ4 WAL compression for staging's raw WAL; keep checkpoint settings unchanged.
            wal_compression="lz4",
        ),
        environment_tools_image=_ENVIRONMENT_TOOLS_IMAGE,
        egress_upstream_ca_secrets=POSTGRES_CA_COPIES,
    )
    _allow_http_body_job_mimir_queries(chart, env)
    # Bound through launch presets, not to every Identity.
    for name, routes in llm_route_sets.account_route_sets().items():
        PolicySet(
            chart,
            f"policy-set-{name}",
            metadata=ApiObjectMetadata(name=name, namespace=env.namespace),
            spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(grants=[Rule.llm_routes(names=routes)])),
        )
    storage_pool_read = PolicySet(
        chart,
        "policy-set-storage-pool-read",
        metadata=ApiObjectMetadata(name="storage-pool-read", namespace=env.namespace),
        spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(grants=[Rule.storage_pool_read()])),
    )
    PolicyBinding(
        chart,
        "policy-binding-storage-pool-read",
        metadata=ApiObjectMetadata(name="storage-pool-read", namespace=env.namespace),
        spec=git_owned_policy_binding_spec(
            subject=PolicyBindingSpecForProviderSubject(all_identities=True), policy_sets=[storage_pool_read.name]
        ),
    )
    for name, storage_class in ((_HDD_POOL, piraeus_storage.HDD_LOCAL), (_SSD_POOL, piraeus_storage.SSD_LOCAL)):
        StoragePool(
            chart,
            f"storage-pool-{name}",
            metadata=ApiObjectMetadata(name=name, namespace=env.namespace),
            spec=StoragePoolSpec(
                for_provider=StoragePoolSpecForProvider(
                    kubernetes=StoragePoolSpecForProviderKubernetes(storage_class=storage_class)
                )
            ),
        )
    StoragePool(
        chart,
        "storage-pool-ssd-local-delete",
        metadata=ApiObjectMetadata(name="ssd-local-delete", namespace=env.namespace),
        spec=StoragePoolSpec(
            for_provider=StoragePoolSpecForProvider(
                ceiling_bytes=128 * 1024**3,
                kubernetes=StoragePoolSpecForProviderKubernetes(storage_class=piraeus_storage.SSD_LOCAL_DELETE),
            )
        ),
    )
    add_claude_ai_volume_pair(
        chart,
        env.namespace,
        workspace_bytes=_WORKSPACE_SIZE_GIB * 1024**3,
        harness_store_bytes=_HARNESS_STORE_SIZE_GIB * 1024**3,
    )
    # Cluster-scoped and covering every Agentplane namespace; staging is the only environment.
    workload_certificate_admission.add_workload_certificate_admission(
        chart,
        workload_credential_issuers={ServiceAccountRef(namespace=env.namespace, name=policy_controller.NAME)},
        service_requester="system:serviceaccount:flux-system:kustomize-controller",
        cert_manager=ServiceAccountRef(namespace="cert-manager", name="cert-manager"),
    )
    NetworkPolicy(
        chart,
        "networkpolicy-app-to-mcp-edge",
        metadata=ApiObjectMetadata(name="app-to-mcp-edge", namespace=env.namespace),
        endpoint_selector=app_component.service(env.namespace).pods.selector,
        egress=[_CONNECTION_SERVICE.egress()],
    )
    haku_ui_egress.add_gateway_resources(chart, namespace=STAGING_NAMESPACE)
    haku_ui = haku_ui_egress.add_standing_registrations(chart, policy_namespace=env.namespace)
    haku_gitlab_ci_egress = egress_gateway.add_gateway(
        chart, env, namespace=haku_gitlab_ci.NAMESPACE, clients=(haku_gitlab_ci.JOB_PODS,)
    )
    # TODO: Let agents that run builds read this Secret with a placeholder Kubernetes token, so `bbr` can
    # authenticate in an Environment. Pods started before 2026-12-28 still use it.
    credential_external_secret(
        chart,
        namespace=STAGING_NAMESPACE,
        target="buildbuddy-api-key",
        source="buildbuddy-api-key",
        key="api-key",
        store=external_creds.STORE_NAME,
    )
    observer_webhook = github_observer.webhook_service(STAGING_NAMESPACE)
    https_route(
        chart,
        "notifications-github-webhook-route",
        metadata=ApiObjectMetadata(name="notifications-github-webhook", namespace=STAGING_NAMESPACE),
        hostnames=[_GITHUB_WEBHOOK_HOSTNAME],
        backend=observer_webhook,
        paths=["/v1/webhooks/github"],
    )
    # Add to the workload-only policy.
    NetworkPolicy(
        chart,
        "notifications-github-webhook-policy",
        metadata=ApiObjectMetadata(name="notifications-github-webhook", namespace=STAGING_NAMESPACE),
        endpoint_selector=observer_webhook.pods.selector,
        ingress=[IngressRule.from_gateway(observer_webhook.pod_port)],
    )
    command_sandbox.CommandSandbox(
        chart,
        "command-sandbox",
        env,
        runner_zone=node_scheduling.HIL_OVH_ZONE,
        image_pull_secret_names=WORKLOAD_PULL_SECRETS,
    ).add_platform_resources()
    for name, rules in sorted(EGRESS_POLICIES.items()):
        PolicySet(
            chart,
            f"policy-set-{name}",
            metadata=ApiObjectMetadata(name=name, namespace=env.namespace),
            spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(grants=rules)),
        )
    agent_access_profiles.bind_accounts(chart, kubernetes_accounts_namespace(env.namespace))
    proxy_accounts = _add_accounts_and_identities(chart, env)
    # The issuer serves Environments' own namespace and every namespace holding standing registrations.
    workload_namespaces = {env.namespace, *env.egress.standing_workload_namespaces}
    workload_writers = policy_controller_config.WorkloadWriterNamespaces(
        environment_controller=[env.namespace],
        actions=[env.namespace],
        standing=sorted(set(env.egress.standing_workload_namespaces)),
    )
    controller = policy_controller.PolicyController(
        chart,
        "policy-controller",
        env,
        workload_namespaces=workload_namespaces,
        database_url=Database.POLICY.url(chart, namespace=env.namespace),
        policy_manager_services={CROSSPLANE_PROVIDER_AGENTPLANE_URI},
        crossplane_provider_agentplane=crossplane_provider_agentplane.PODS,
        workload_writer_namespaces=workload_writers,
        workload_reader_namespaces={
            ACTIONS_URI: env.actions.caller_service_account_namespaces,
            EGRESS_PROXY_URI: workload_namespaces,
            SESSIONS_URI: {env.namespace},
            HISTORY_SERVICE_URI: {env.namespace},
            THREADS_URI: {env.namespace},
            LLM_INGRESS_URI: {env.namespace},
            ENVIRONMENT_CONTROLLER_URI: {env.namespace},
        },
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    )
    controller.add_platform_resources()
    policy_controller_rbac.PolicyControllerRbac(
        chart, "policy-controller-rbac", env, account=controller.account, workload_namespaces=workload_namespaces
    )
    reader = ServiceAccount(
        chart,
        external_creds.READER_NAME,
        metadata=ApiObjectMetadata(name=external_creds.READER_NAME, namespace=STAGING_NAMESPACE),
        automount_token=False,
    )
    ExternalSecret(
        chart,
        "litellm-key-external-secret",
        metadata=ApiObjectMetadata(
            name=_LITELLM_KEY_SECRET,
            namespace=STAGING_NAMESPACE,
            annotations={"description": "ESO copy of the Crossplane-managed Agentplane staging LiteLLM key."},
        ),
        refresh_interval="1h",
        secret_store_ref=SecretStoreRef.cluster(
            single_secret_store(
                chart,
                "agentplane-staging-litellm-key",
                reader=reader,
                source_namespace="litellm",
                source_secret=_LITELLM_KEY_SECRET,
            )
        ),
        data=[remote_data(_LITELLM_KEY_SECRET, "api-key")],
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
    )
    if CENTRAL_SAMPLER_DIRECT_ANTHROPIC:
        ExternalSecret(
            chart,
            "anthropic-api-key-external-secret",
            metadata=ApiObjectMetadata(
                name=_ANTHROPIC_API_KEY_SECRET,
                namespace=STAGING_NAMESPACE,
                annotations={
                    "description": "ESO copy of the canonical Anthropic API key from litellm for the central sampler."
                },
            ),
            refresh_interval="1h",
            secret_store_ref=SecretStoreRef.cluster(
                single_secret_store(
                    chart,
                    "agentplane-staging-anthropic-api-key",
                    reader=reader,
                    source_namespace=ANTHROPIC_API_KEY.secret.namespace,
                    source_secret=ANTHROPIC_API_KEY.secret.name,
                )
            ),
            data=[remote_data(ANTHROPIC_API_KEY.secret.name, ANTHROPIC_API_KEY.key, secret_key=ANTHROPIC_API_KEY.key)],
            creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
        )
    ExternalSecret(
        chart,
        "tana-pat-external-secret",
        metadata=ApiObjectMetadata(
            name=_TANA_MCP_MOUNT.secret_name,
            namespace=STAGING_NAMESPACE,
            annotations={"description": "ESO copy of the canonical Tana PAT from external-creds."},
        ),
        refresh_interval="1h",
        secret_store_ref=external_creds.STORE,
        data=[remote_data(external_creds.TANA_PAT.secret.name, external_creds.TANA_PAT.key)],
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
        deletion_policy=ExternalSecretSpecTargetDeletionPolicy.RETAIN,
    )
    # Each store grants access to just the backend's minted bearer in its source namespace.
    for mount, source in (
        (_SSH_MCP_MOUNT, ssh_mcp.BEARER),
        (_GOOGLE_MCP_MOUNT, google_mcp.BEARER),
        (_HA_MCP_MOUNT, ha_mcp.BEARER),
    ):
        credential_external_secret(
            chart,
            namespace=STAGING_NAMESPACE,
            target=mount.secret_name,
            source=source.secret.name,
            key=source.key,
            store=single_secret_store(
                chart,
                f"agentplane-staging-{mount.name}-bearer",
                reader=reader,
                source_namespace=source.secret.namespace,
                source_secret=source.secret.name,
            ),
        )
    # The GitHub App's pre-registered OAuth client, whose SOPS source stays in haku-console
    # (cluster/cdk8s/haku/console.md): the id rides an env var, the secret a mounted file.
    ExternalSecret(
        chart,
        "github-mcp-client-external-secret",
        metadata=ApiObjectMetadata(name=_GITHUB_MCP_CLIENT_SECRET, namespace=STAGING_NAMESPACE),
        refresh_interval="1h",
        secret_store_ref=SecretStoreRef.cluster(
            single_secret_store(
                chart,
                "agentplane-staging-github-mcp-client",
                reader=reader,
                source_namespace="haku-console",
                source_secret=_GITHUB_MCP_CLIENT_SECRET,
            )
        ),
        data=[remote_data(_GITHUB_MCP_CLIENT_SECRET, key) for key in ("client_id", "client_secret")],
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
        deletion_policy=ExternalSecretSpecTargetDeletionPolicy.RETAIN,
    )
    _add_session_secret(chart)
    add_staging_action_policies(chart, haku_ui=haku_ui, haku_gitlab_ci=haku_gitlab_ci_egress)
    EgressCredentials(
        chart, "egress-credentials", namespace=env.egress.credentials_namespace, proxy_namespace=env.namespace
    )
    KubernetesAccounts(
        chart,
        "kubernetes-accounts",
        namespace=kubernetes_accounts_namespace(env.namespace),
        proxy_namespace=env.namespace,
        impersonate=proxy_accounts,
    )
    add_staging_egress_credentials(chart, env=env)
    return chart


def _add_accounts_and_identities(chart: Chart, env: Environment) -> list[ServiceAccount]:
    """Declare proxy accounts independently of RBAC and of which callers can use them."""

    accounts: list[ServiceAccount] = []

    def add_account(account: KubernetesAccountRef, description: str, *, dedicated_policy_set: bool) -> None:
        rendered = KubernetesAccount(
            chart,
            f"kubernetes-account-{account.name}",
            account=account,
            policy_namespace=env.namespace,
            description=description,
            dedicated_policy_set=dedicated_policy_set,
        )
        accounts.append(rendered.service_account)

    add_account(
        shared_diagnostics(env.namespace),
        "Read-only namespace diagnostics every agent may use.",
        dedicated_policy_set=False,
    )
    for preset in ("finance-agent", "haku"):
        add_account(
            kubernetes_account_ref.account(env.namespace, preset),
            f"The '{preset}' preset's Kubernetes identity.",
            dedicated_policy_set=True,
        )

    # Preserve manifest order: the standing account follows the Identity resources.
    _add_preset_identities(chart, env)
    _add_standing_identity(chart, env)
    add_account(
        kubernetes_account_ref.account(env.namespace, "claude-ai"),
        "The claude-ai agent's own Kubernetes identity.",
        dedicated_policy_set=True,
    )
    return accounts


def _add_preset_identities(chart: Chart, env: Environment) -> None:
    """The Identities launch presets act as, each bound to its group's PolicySets, and the PolicySet that lets its
    holder message each Identity's Sessions. An Identity's own Sessions message each other without one."""
    for preset_identity in staging_config.preset_identities(env.namespace):
        identity = Identity(
            chart,
            f"identity-{preset_identity.name}",
            metadata=ApiObjectMetadata(name=preset_identity.name, namespace=env.namespace),
            description=preset_identity.description,
        )
        PolicyBinding(
            chart,
            f"policy-binding-{preset_identity.name}",
            metadata=ApiObjectMetadata(name=preset_identity.name, namespace=env.namespace),
            spec=git_owned_policy_binding_spec(
                subject=identity.binding_subject(), policy_sets=preset_identity.policy_sets
            ),
        )
        PolicySet(
            chart,
            f"policy-set-{preset_identity.send_to}",
            metadata=ApiObjectMetadata(name=preset_identity.send_to, namespace=env.namespace),
            spec=PolicySetSpec(
                for_provider=PolicySetSpecForProvider(
                    grants=[Rule.send_inbox_message(identity_uid=preset_identity.uid)]
                )
            ),
        )


def _add_standing_identity(chart: Chart, env: Environment) -> None:
    Identity(
        chart,
        f"identity-{CLAUDE_AI.identity}",
        metadata=ApiObjectMetadata(name=CLAUDE_AI.identity, namespace=env.namespace),
        description="The agent behind Connections enrolled from the Claude.ai MCP connector.",
    )


def delivery_chart(app: App, env: Environment = ENV) -> Chart:
    return control_plane_workload.serving_chart(app, env=env)


def _add_session_secret(scope: Chart) -> None:
    """Generate the staging app's local session-signing key with ESO.

    Rotating this value invalidates existing browser sessions, but does not touch the
    Authentik OAuth client credentials.
    """
    mint_bearer_secret(
        scope,
        "session-external-secret",
        target=SecretRef(namespace=STAGING_NAMESPACE, name=_OIDC_SESSION_SECRET).key("session-secret"),
        length=64,
        digits=16,
        creation_policy=ExternalSecretSpecTargetCreationPolicy.ORPHAN,
        deletion_policy=ExternalSecretSpecTargetDeletionPolicy.RETAIN,
        immutable=True,
        description="ESO-generated Agentplane staging session-signing key.",
    )


def agentplane_staging(
    flux_chart: Chart,
    artifact: ArtifactGeneratorSpecArtifacts,
    health_checks: list[KustomizationSpecHealthChecks],
    cert_manager_trust: Kustomization,
    cert_manager_environment: Kustomization,
    cnpg: Kustomization,
    external_secrets_operator: Kustomization,
    kyverno: Kustomization,
    monitoring_crds: Kustomization,
    crossplane_keys: Kustomization,
    agentplane_provider: Kustomization,
) -> Kustomization:
    return flux_kustomization(
        flux_chart,
        ENV.namespace,
        artifact,
        description=LAYOUT.flux_description,
        suspend=False,
        wait=None,
        timeout="10m",
        # This one Kustomization owns the CNPG Cluster's PVCs; pruning on
        # deletion would take the database with them.
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        health_checks=[
            *health_checks,
            *(
                KustomizationSpecHealthChecks(
                    api_version="external-secrets.io/v1", kind="ExternalSecret", name=name, namespace=namespace
                )
                for namespace, name in (
                    (STAGING_NAMESPACE, _LITELLM_KEY_SECRET),
                    *([(STAGING_NAMESPACE, _ANTHROPIC_API_KEY_SECRET)] if CENTRAL_SAMPLER_DIRECT_ANTHROPIC else []),
                    (STAGING_NAMESPACE, _OIDC_SESSION_SECRET),
                )
            ),
        ],
        health_check_exprs=[database_health()],
        decryption=sops_decryption(LAYOUT.extra_resources),
        depends_on=flux_kustomization_depends_on_many(
            cert_manager_trust,
            cert_manager_environment,
            cnpg,
            external_secrets_operator,
            kyverno,
            monitoring_crds,
            crossplane_keys,
            # Installs the CRD of the declared Identities this Kustomization applies.
            agentplane_provider,
        ),
    )
