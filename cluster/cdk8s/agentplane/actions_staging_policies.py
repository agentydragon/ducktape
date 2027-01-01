"""Staging-only Action Service policy objects: standing caller Identities, reviewed PolicySets,
and their bindings; also what their boxes may reach (egress) and read (the Coinbase key). See
cluster/cdk8s/agentplane/staging.md § Action policies -- Environment-subject bindings are written
by the integration app at runtime and are never checked in here.
"""

from __future__ import annotations

from collections.abc import Mapping, Sequence

from agentplane_m_policybinding_crds.works.allegedly.m.agentplane import (
    PolicyBinding,
    PolicyBindingSpec,
    PolicyBindingSpecForProvider,
    PolicyBindingSpecForProviderPolicySetRefs,
    PolicyBindingSpecForProviderSubject,
    PolicyBindingSpecForProviderSubjectIdentity,
    PolicyBindingSpecReferencePolicies,
    PolicyBindingSpecReferencePoliciesIdentity,
    PolicyBindingSpecReferencePoliciesIdentityResolve,
    PolicyBindingSpecReferencePoliciesPolicySets,
    PolicyBindingSpecReferencePoliciesPolicySetsResolve,
)
from agentplane_m_policyset_crds.works.allegedly.m.agentplane import (
    PolicySet,
    PolicySetSpec,
    PolicySetSpecForProvider,
    PolicySetSpecForProviderGrants,
    PolicySetSpecForProviderGrantsAdmin,
    PolicySetSpecForProviderGrantsAdminServices,
)
from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import Role, RoleBinding, RolePolicyRule, Secret, ServiceAccount
from constructs import Construct
from external_secrets_crds.io.external_secrets import (
    ExternalSecretSpecTargetCreationPolicy,
    ExternalSecretSpecTargetDeletionPolicy,
)

from agentplane.action_service.sandbox.contract.actions import Action
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import agent_access_profiles as access
from cluster.cdk8s.agentplane import kubernetes_account_ref, llm_route_sets
from cluster.cdk8s.agentplane.actions import SANDBOX_GROUP
from cluster.cdk8s.agentplane.egress import (
    BASELINE_PLATFORM_RULES,
    BASELINE_POLICY,
    BASIC_POLICY,
    BUILDBUDDY_POLICY,
    GITHUB_ACTIONS_LOGS_POLICY,
    GITHUB_AGENTYDRAGON_AGENT_POLICY,
    GITHUB_CLONE_POLICY,
    INFERENCE_EXPERIMENTS_POLICY,
    PACKAGES_POLICY,
)
from cluster.cdk8s.agentplane.egress_staging_credentials import (
    ACTIVITYWATCH_READ_POLICY,
    AIQUOTA_READ_POLICY,
    GOOGLE_READONLY_POLICY,
    GROCY_SF_READONLY_CREDENTIAL,
    HAKU_FINANCE_POLICY,
    HAKU_GITLAB_POLICY,
    HAKU_MAILBOX_POLICY,
    HOME_ASSISTANT_READONLY_CREDENTIAL,
    PLAID_POSTGRES_READ_POLICY,
    POSTSCANMAIL_READ_POLICY,
    grocy_sf_read_egress_rules,
    home_assistant_read_egress_rules,
)
from cluster.cdk8s.agentplane.standing_caller import StandingCaller
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.authentik.sso_providers import STAGING_IDENTITY_NAME
from cluster.cdk8s.external_creds import app as external_creds
from cluster.cdk8s.monitoring import alertmanager_endpoint, mimir
from cluster.cdk8s.providers.agentplane.identity import Identity
from cluster.cdk8s.providers.agentplane.policy_binding import git_owned_policy_binding_spec
from cluster.cdk8s.providers.agentplane.policy_set import AutoApproveIf, Rule, follow_git_credentials
from cluster.cdk8s.providers.external_secrets.external_secret import ExternalSecret, remote_data
from cluster.cdk8s.seaweedfs import cluster as seaweedfs_cluster, endpoints as seaweedfs_endpoints

_NAMESPACE = "agentplane-staging"
# Exported: launch presets (staging_config.py) bind these by name.
GITHUB_READS_SET = "github-reads"
OPERATOR_ADMIN_SET = "operator-admin"
SANDBOX_SELF_SET = "sandbox-self"
HOME_ASSISTANT_READS_SET = "home-assistant-reads"
GMAIL_READS_SET = "gmail-reads"
GOOGLE_CALENDAR_READS_SET = "google-calendar-reads"
TANA_READS_SET = "tana-reads"
GROCY_SF_READS_SET = "grocy-sf-reads"
KUBERNETES_INSPECTION_READS_SET = "kubernetes-inspection-reads"
# The `cluster-sops-read` Coinbase CDP key, which can only view (no trade, no transfer): the one
# Haku's Environment reads too. cluster/cdk8s/external_creds/app.py approves this namespace's copy.
_COINBASE_SECRET = "coinbase-api-credentials"
_OVH_BILLING_SECRET = "ovh-billing-credentials"
_GITHUB_DOWNLOADS_POLICY = "github-downloads"
MIMIR_READS_POLICY = "mimir-reads"
# AnkiWeb sync for haku-anki, which runs as the haku-ui account (see the binding below).
ANKIWEB_SYNC_POLICY = "ankiweb-sync"
HAKU_GITLAB_CI_BUILD_FETCH_POLICY = "haku-gitlab-ci-build-fetch"
# Package and code hosts for haku-jupyter, which runs as the haku-ui account (see the binding below).
HAKU_NOTEBOOK_FETCH_POLICY = "haku-notebook-fetch"

# Staging-only Action PolicySets that the launch presets (staging_config.py) and the Identity
# bindings below bind by name.
GITHUB_IDENTITY_READS_SET = "github-identity-reads"
SSH_READS_SET = "ssh-reads"
_GITHUB_IDENTITY_READS = {"github": ["get_me"]}
_SSH_READS = {"ssh": ["list_targets"]}

CLAUDE_AI = StandingCaller(ServiceAccountRef(namespace=_NAMESPACE, name="claude-ai"), identity="claude-ai")
HAKU_AGENT = StandingCaller(ServiceAccountRef(namespace=_NAMESPACE, name="haku-agent"), identity="haku-agent")


def seaweedfs_status_egress_rules() -> list[PolicySetSpecForProviderGrants]:
    """SeaweedFS topology, volume status and metrics reads; part of the cluster diagnostics PolicySet.

    The master and volume HTTP servers have no authentication, and these exact GET paths are the
    whole fence: the master serves `/col/delete`, `/vol/grow`, `/vol/vacuum` and `/dir/assign` on
    any method, and a volume server's `/` returns any object's bytes and deletes on DELETE.
    Routes and handlers as of SeaweedFS 4.58 (`weed/server/{master,volume}_server*.go`); recheck
    on upgrade. A rule does not constrain the port, so the metrics ports share the HTTP hosts.
    `/dir/lookup` is left out: once a JWT signing key is configured it mints a volume-server write
    token for `fileId` unless `read=yes`, and a rule cannot pin a query value.

    TODO: Read-only gRPC calls (`weed shell` `volume.list`, `cluster.ps`, `volume.check.disk`
    without `-apply`) are POSTs to method paths such as `/master_pb.Seaweed/VolumeList`. The proxy
    parses prior-knowledge h2c in tunnels and relays it upstream, so an exact-path POST rule may
    already express them. Before adding one, verify end to end that `weed shell` reaches the master
    through the proxy, list every RPC each command makes (the shell also takes the cluster lock and
    reads filer configuration), and open the gRPC ports (master 19333, volume 18444) in the proxy
    CNP. Remaining SeaweedFS execs are writes or Python audits that read volume files directly;
    those stay on `kubernetes_admin`.

    TODO: Go stacks and profiles. SeaweedFS serves `net/http/pprof` only with `-debug`, which this
    cluster does not set. Once enabled, `GET /debug/pprof/goroutine` on its `-debug.port` is
    expressible here, with that port added to the proxy CNP.
    """

    def get(hosts: Sequence[str], paths: Sequence[str]) -> PolicySetSpecForProviderGrants:
        return Rule.egress(hosts=hosts, methods=["GET"], paths=paths, cluster_internal=True)

    return [
        get(
            [seaweedfs_endpoints.MASTER.fqdn],
            [
                # keep-sorted start
                "/collection/info",
                "/dir/status",
                "/healthz",
                "/metrics",
                "/readyz",
                "/stats/counter",
                "/stats/health",
                "/stats/memory",
                "/vol/status",
                # keep-sorted end
            ],
        ),
        get(
            [seaweedfs_endpoints.volume_service_fqdn(group) for group in seaweedfs_cluster.VOLUME_TOPOLOGY],
            [
                # keep-sorted start
                "/healthz",
                "/metrics",
                "/readyz",
                "/stats/counter",
                "/stats/disk",
                "/stats/memory",
                "/status",
                # keep-sorted end
            ],
        ),
    ]


COINBASE_POLICY = "coinbase"
OVH_BILLING_POLICY = "ovh-billing"
# Keep the deployed PolicySet name. This grants only HTTP reads, independent of Kubernetes RBAC.
SEAWEEDFS_STATUS_POLICY = "cluster-diagnostics"
ALERTMANAGER_READS_POLICY = "alertmanager-reads"
EGRESS_POLICIES = {
    ALERTMANAGER_READS_POLICY: [
        Rule.egress(
            hosts=[alertmanager_endpoint.WEB.fqdn], methods=["GET"], paths=["/api/v2/alerts"], cluster_internal=True
        )
    ],
    COINBASE_POLICY: [Rule.egress(hosts=["api.coinbase.com"], methods=["GET"])],
    OVH_BILLING_POLICY: [
        Rule.egress(
            hosts=["api.us.ovhcloud.com"],
            methods=["GET"],
            paths=["/1.0/auth/time", "/1.0/me/bill", "/1.0/me/bill/**", "/1.0/service", "/1.0/service/**"],
        )
    ],
    SEAWEEDFS_STATUS_POLICY: seaweedfs_status_egress_rules(),
}


# The Action PolicySets created below that the launch presets bind, named because a
# preset refers to them by name. They live here rather than in the preset's own module so the
# name and the object that answers to it are declared in one place: staging's presets import
# these, never the other way round.
COMMON_GITHUB_READ_SET = "common-github-read"
DUCKTAPE_PR_FAILED_JOBS_SET = "ducktape-pr-failed-jobs"
GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET = "gaffer-private-branch-and-pr-creation"

# The reviewed Action reads and sandbox use bound to the claude-ai and haku-agent Identities. The
# binding's existence is the grant: deleting it puts every one of these Actions back on the human path.
HAKU_SHARED_ACTION_SETS = (
    GITHUB_READS_SET,
    GITHUB_IDENTITY_READS_SET,
    SANDBOX_SELF_SET,
    HOME_ASSISTANT_READS_SET,
    GMAIL_READS_SET,
    GOOGLE_CALENDAR_READS_SET,
    TANA_READS_SET,
    GROCY_SF_READS_SET,
    SSH_READS_SET,
    KUBERNETES_INSPECTION_READS_SET,
)

HAKU_SHARED_CORE_POLICIES = (
    HAKU_FINANCE_POLICY,
    HAKU_GITLAB_POLICY,
    PACKAGES_POLICY,
    GOOGLE_READONLY_POLICY,
    ACTIVITYWATCH_READ_POLICY,
    AIQUOTA_READ_POLICY,
    HAKU_MAILBOX_POLICY,
    PLAID_POSTGRES_READ_POLICY,
)

HAKU_SHARED_GITHUB_POLICIES = (GITHUB_CLONE_POLICY, GITHUB_AGENTYDRAGON_AGENT_POLICY, GITHUB_ACTIONS_LOGS_POLICY)

_HAKU_CLAUDE_BASE_POLICIES = (
    BASELINE_POLICY,
    BASIC_POLICY,
    INFERENCE_EXPERIMENTS_POLICY,
    ALERTMANAGER_READS_POLICY,
    *HAKU_SHARED_CORE_POLICIES,
    COINBASE_POLICY,
    _GITHUB_DOWNLOADS_POLICY,
    *HAKU_SHARED_GITHUB_POLICIES,
)


def _policy_set(
    scope: Construct,
    name: str,
    *,
    description: str,
    rules: Sequence[PolicySetSpecForProviderGrants],
    git_owned_credentials: Sequence[str] = (),
) -> None:
    PolicySet(
        scope,
        name,
        metadata=ApiObjectMetadata(name=name, namespace=_NAMESPACE, annotations={"description": description}),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(grants=rules),
            reference_policies=follow_git_credentials(*git_owned_credentials),
        ),
    )


def _exact_actions_policy_set(
    scope: Construct,
    name: str,
    *,
    description: str,
    actions: Mapping[str, Sequence[str]],
    additional_rules: Sequence[PolicySetSpecForProviderGrants] = (),
    git_owned_credentials: Sequence[str] = (),
) -> None:
    """Create a named staging PolicySet for an exact Action allowlist."""
    _policy_set(
        scope,
        name,
        description=description,
        rules=[AutoApproveIf.exact_actions(actions=actions), *additional_rules],
        git_owned_credentials=git_owned_credentials,
    )


def _account_binding(
    scope: Construct, caller: StandingCaller, *, policies: Sequence[str], kubernetes_account: str
) -> None:
    """Bind the caller's Identity to its policies and the named Kubernetes account."""
    account = caller.service_account
    account_use = kubernetes_account_ref.account(_NAMESPACE, kubernetes_account).credential_name
    PolicyBinding(
        scope,
        f"policybinding-{account.name}",
        metadata=ApiObjectMetadata(
            name=account.name,
            namespace=_NAMESPACE,
            annotations={
                "description": f"What the {account.name} ServiceAccount, and sandboxes running as it, may reach and have auto-approved."
            },
        ),
        spec=git_owned_policy_binding_spec(subject=caller.identity_subject(), policy_sets=[*policies, account_use]),
    )


# GitHub MCP's normal endpoint exposes its default catalog, including writes. This is the
# explicit 2026-08-14 upstream read-only subset: new upstream tools intentionally stay
# manual until reviewed here. `ui_get` reads an MCP App UI resource, not GitHub
# repository state.
_GITHUB_READS_ACTIONS = [
    # keep-sorted start
    "find_duplicate",
    "get_commit",
    "get_file_blame",
    "get_file_contents",
    "get_label",
    "get_latest_release",
    "get_me",
    "get_release_by_tag",
    "get_tag",
    "get_team_members",
    "get_teams",
    "issue_dependency_read",
    "issue_read",
    "list_branches",
    "list_commits",
    "list_issue_fields",
    "list_issue_types",
    "list_issues",
    "list_pull_requests",
    "list_releases",
    "list_repository_collaborators",
    "list_tags",
    "pull_request_read",
    "search_code",
    "search_commits",
    "search_issues",
    "search_pull_requests",
    "search_repositories",
    "search_users",
    "ui_get",
    # keep-sorted end
]

# The tool list every repository-scoped read set shares -- only the trusted owner/repo
# (or a live visibility check) differs.
_REPOSITORY_SCOPED_ACTIONS = [
    # keep-sorted start
    "actions_get",
    "actions_list",
    "find_duplicate",
    "get_commit",
    "get_file_blame",
    "get_file_contents",
    "get_job_logs",
    "get_label",
    "get_latest_release",
    "get_release_by_tag",
    "get_tag",
    "issue_dependency_read",
    "issue_read",
    "list_branches",
    "list_commits",
    "list_issue_fields",
    "list_issue_types",
    "list_issues",
    "list_pull_requests",
    "list_releases",
    "list_repository_collaborators",
    "list_tags",
    "pull_request_read",
    "search_code",
    "search_issues",
    "search_pull_requests",
    # keep-sorted end
]


# Home Assistant's read-only surface: every `ha_get_*`/`ha_list_*`/`ha_config_get_*`/
# `ha_config_list_*` tool, plus `ha_search` -- none of which mutate state. Reviewed
# exclusions: `ha_get_camera_image` returns a live camera snapshot rather than reading
# state HA already holds, so it stays manual pending a privacy review. TODO(ha-camera):
# reconsider adding it once that review happens. `ha_eval_template` renders a Jinja
# template with the same context Automations get (entity/state access plus template
# functions), wide enough to stay manual. `ha_report_issue` files an external
# support/issue-tracker report, not a Home Assistant state read. New upstream tools stay
# manual until reviewed here, same convention as the GitHub reads set above.
_HOME_ASSISTANT_READS_ACTIONS = [
    # keep-sorted start
    "ha_config_get_automation",
    "ha_config_get_calendar_events",
    "ha_config_get_category",
    "ha_config_get_dashboard",
    "ha_config_get_label",
    "ha_config_get_scene",
    "ha_config_get_script",
    "ha_config_list_dashboard_resources",
    "ha_config_list_groups",
    "ha_config_list_helpers",
    "ha_get_app",
    "ha_get_automation_traces",
    "ha_get_blueprint",
    "ha_get_device",
    "ha_get_entity",
    "ha_get_entity_exposure",
    "ha_get_hacs_info",
    "ha_get_history",
    "ha_get_integration",
    "ha_get_logs",
    "ha_get_operation_status",
    "ha_get_overview",
    "ha_get_skill_guide",
    "ha_get_state",
    "ha_get_system_health",
    "ha_get_todo",
    "ha_get_zone",
    "ha_list_floors_areas",
    "ha_list_services",
    "ha_search",
    # keep-sorted end
]

# Gmail's generated read-only surface (x/google_mcp_server/gmail.py's _GMAIL_READ_TOOLS); writes
# (drafts_create/update/delete, threads_modify_labels, labels_create/patch/delete,
# filters_create/delete) stay on the human path.
_GMAIL_READS_ACTIONS = [
    # keep-sorted start
    "drafts_get",
    "drafts_list",
    "filters_get",
    "filters_list",
    "labels_get",
    "labels_list",
    "messages_get",
    "threads_get",
    "threads_list",
    # keep-sorted end
]

# Google Calendar's read-only surface (x/google_mcp_server/google_calendar.py); create_event
# stays on the human path.
_GOOGLE_CALENDAR_READS_ACTIONS = ["get_event", "list_event_instances", "list_events"]

# Tana's read-only surface, plus `get_or_create_calendar_node`, whose only write is creating a
# date's calendar node when it is missing. Reviewed exclusion: `open_node` navigates the
# operator's Tana desktop app. New upstream tools stay manual until reviewed here.
_TANA_READS_ACTIONS = [
    # keep-sorted start
    "get_children",
    "get_or_create_calendar_node",
    "get_tag_schema",
    "list_tags",
    "list_workspaces",
    "read_node",
    "search_nodes",
    # keep-sorted end
]

# Grocy SF's read-only surface. Reviewed exclusion: `open_product_stock` marks a product opened.
# New upstream tools stay manual until reviewed here.
_GROCY_SF_READS_ACTIONS = [
    # keep-sorted start
    "entities_get",
    "entities_list",
    "file_get",
    "get_below_minimum_stock",
    "get_current_user",
    "get_db_changed_time",
    "get_expired_stock",
    "get_expiring_stock",
    "get_product_stock",
    "get_system_info",
    "list_volatile_stock",
    "locations_list",
    "product_groups_list",
    "products_list",
    "quantity_units_list",
    "shopping_list_get",
    "shopping_lists_list",
    "stock_entries_list",
    "stock_get",
    # keep-sorted end
]

# kubectl-passthrough-mcp's node and Pod resource-usage reads: metrics only, no object contents,
# logs or Secrets. They execute as the operator's cluster-admin identity, so they cover every node
# and namespace. Every other kubernetes_admin Action stays manual until reviewed here.
_KUBERNETES_INSPECTION_READS_ACTIONS = ["nodes_stats_summary", "nodes_top", "pods_top"]


def _reader(
    scope: Construct, role: access.NamespacedRole, subjects: tuple[access.Subject, ...], *, rules: list[RolePolicyRule]
) -> None:
    metadata = ApiObjectMetadata(name=role.name, namespace=role.namespace)
    reader = Role(scope, f"role-{role.name}", metadata=metadata, rules=rules)
    RoleBinding(scope, f"rolebinding-{role.name}", metadata=metadata, role=reader).add_subjects(
        *(subject.imported(scope, f"{role.name}-subject-{index}") for index, subject in enumerate(subjects))
    )


def _add_operator_admin(scope: Construct) -> None:
    policy_name = OPERATOR_ADMIN_SET
    services = PolicySetSpecForProviderGrantsAdminServices
    _policy_set(
        scope,
        policy_name,
        description="Service-wide grants for Actions approved by the staging operator.",
        rules=[
            PolicySetSpecForProviderGrants(
                admin=PolicySetSpecForProviderGrantsAdmin(
                    services=[
                        services.SERVICE_UNDERSCORE_ACTIONS,
                        services.SERVICE_UNDERSCORE_EGRESS,
                        services.SERVICE_UNDERSCORE_ENVIRONMENTS,
                        services.SERVICE_UNDERSCORE_HISTORY,
                        services.SERVICE_UNDERSCORE_POLICY,
                        services.SERVICE_UNDERSCORE_SESSIONS,
                        services.SERVICE_UNDERSCORE_THREADS,
                    ]
                )
            )
        ],
    )
    # Pin the Identity incarnation. The grant must not follow a same-named successor.
    # PolicyService also requires the target Identity to carry an OIDC login.
    PolicyBinding(
        scope,
        f"policybinding-{policy_name}",
        metadata=ApiObjectMetadata(name=policy_name, namespace=_NAMESPACE),
        spec=PolicyBindingSpec(
            for_provider=PolicyBindingSpecForProvider(
                subject=PolicyBindingSpecForProviderSubject(
                    identity=PolicyBindingSpecForProviderSubjectIdentity(name=STAGING_IDENTITY_NAME)
                ),
                policy_set_refs=[PolicyBindingSpecForProviderPolicySetRefs(name=policy_name)],
            ),
            reference_policies=PolicyBindingSpecReferencePolicies(
                identity=PolicyBindingSpecReferencePoliciesIdentity(
                    resolve=PolicyBindingSpecReferencePoliciesIdentityResolve.IF_NOT_PRESENT
                ),
                policy_sets={
                    policy_name: PolicyBindingSpecReferencePoliciesPolicySets(
                        resolve=PolicyBindingSpecReferencePoliciesPolicySetsResolve.ALWAYS
                    )
                },
            ),
        ),
    )


def add_staging_action_policies(scope: Construct, *, haku_ui: Identity, haku_gitlab_ci: Identity) -> None:
    """Render staging Identities and the policies bound to them."""
    _policy_set(
        scope,
        BASELINE_POLICY,
        description=(
            "Create Sessions as yourself and bind them to your own Environments; read Alertmanager alerts, "
            "public package and toolchain downloads, public GitHub repositories via Git, GitHub Actions logs and "
            "artifacts, and public PR visual reports. Auto-approve GitHub get_me and SSH list_targets."
        ),
        rules=[
            *(rule for grants in BASELINE_PLATFORM_RULES.values() for rule in grants),
            *EGRESS_POLICIES[ALERTMANAGER_READS_POLICY],
            AutoApproveIf.exact_actions(actions=_GITHUB_IDENTITY_READS),
            AutoApproveIf.exact_actions(actions=_SSH_READS),
        ],
    )
    _add_operator_admin(scope)
    # The principal a Connection enrolled from the Claude.ai MCP connector acts as, picked by
    # the operator at OAuth consent, and the Identity its boxes run as. The reviewed Identity
    # binding grants auto-approval; this ServiceAccount has no Action-caller label.
    ServiceAccount(
        scope,
        "serviceaccount-claude-ai",
        metadata=ApiObjectMetadata(
            name=CLAUDE_AI.service_account.name,
            namespace=CLAUDE_AI.service_account.namespace,
            annotations={
                "description": "The principal for Connections enrolled from the Claude.ai MCP connector, selected at OAuth consent."
            },
        ),
        automount_token=False,
    )

    # A dedicated identity for the "haku" environment preset (staging_config.py), which clones
    # haku-state and works from there the way Haku itself does. Separate from claude-ai
    # rather than reusing it: claude-ai is the Claude.ai MCP connector's principal, and
    # Haku's own credentials (haku-gitlab, haku-mailbox) are bound to claude-ai today only
    # because claude-ai happens to be "the connection Haku runs through" (see the
    # egress PolicyBinding comment below) -- a historical accident, not a reason to keep growing
    # that account's authority. haku-agent is a static caller identity, not the per-Environment
    # ServiceAccount on managed runner Pods; Coinbase key delivery to those runners is tracked
    # in #8596.
    ServiceAccount(
        scope,
        "serviceaccount-haku-agent",
        metadata=ApiObjectMetadata(
            name=HAKU_AGENT.service_account.name,
            namespace=HAKU_AGENT.service_account.namespace,
            annotations={
                "description": "The principal for the 'haku' environment preset: agents that clone haku-state and work from it, the way Haku itself does."
            },
        ),
        automount_token=False,
    )

    _exact_actions_policy_set(
        scope,
        GITHUB_READS_SET,
        description="The reviewed read-only subset of GitHub MCP's default catalog; every other GitHub Action stays on the human path.",
        actions={"github": _GITHUB_READS_ACTIONS},
    )
    # `get_me` returns only the authenticated caller's own GitHub identity and has no
    # repository or mutation surface. Kept separate so a caller can be granted the
    # identity read without widening repository-scoped GitHub sets.
    _exact_actions_policy_set(
        scope,
        GITHUB_IDENTITY_READS_SET,
        description="The caller's own GitHub identity read, with no repository or mutation surface.",
        actions=_GITHUB_IDENTITY_READS,
    )
    # The GitHub reads every coder-like agent gets: any repository a live, unauthenticated lookup
    # confirms public (`github_public_repository` positively confirms visibility rather than
    # inferring it from the absence of a restriction), plus three named repositories: ducktape,
    # the coder Agent's own fork of it (which it can already write, so reading it adds no exposure),
    # and the private gaffer-private.
    _policy_set(
        scope,
        COMMON_GITHUB_READ_SET,
        description="Reviewed GitHub reads of any repository a live unauthenticated lookup confirms public, and of agentydragon/ducktape, its fork agentydragon-agent/ducktape and the private agentydragon/gaffer-private.",
        rules=[
            AutoApproveIf.github_public_repository(actions={"github": _REPOSITORY_SCOPED_ACTIONS}),
            *(
                AutoApproveIf.github_repository(
                    owner=owner, repository=repository, actions={"github": _REPOSITORY_SCOPED_ACTIONS}
                )
                for owner, repository in (
                    ("agentydragon", "ducktape"),
                    ("agentydragon-agent", "ducktape"),
                    ("agentydragon", "gaffer-private"),
                )
            ),
        ],
    )

    # GitHub MCP combines workflow dispatch, whole-run reruns, failed-job reruns, cancellation,
    # and log deletion in one Action. Restrict this grant to the failed-job method and the
    # ducktape repository; the other operations remain on the human path. This also covers PR CI
    # runs, though the MCP arguments do not expose a run's originating event for PR-only filtering.
    _policy_set(
        scope,
        DUCKTAPE_PR_FAILED_JOBS_SET,
        description=(
            "Auto-approves only GitHub MCP rerun_failed_jobs calls for agentydragon/ducktape; "
            "dispatch, whole-run rerun, cancellation and log deletion remain on the human path."
        ),
        rules=[
            AutoApproveIf.argument_schema(
                actions={"github": ["actions_run_trigger"]},
                schema={
                    "type": "object",
                    "properties": {
                        "method": {"const": "rerun_failed_jobs"},
                        "owner": {"const": "agentydragon"},
                        "repo": {"const": "ducktape"},
                        "run_id": {"type": "integer", "minimum": 1},
                    },
                    "required": ["method", "owner", "repo", "run_id"],
                },
            )
        ],
    )

    # Two additive GitHub writes in the private Gaffer repository, and nothing else; pushing
    # commits, editing files, merging and reviewer requests remain on the human-approval path.
    #  - create_branch: GitHub's CreateRef rejects an existing branch name rather than moving that ref.
    #  - create_pull_request: opening a PR creates a review object but does not merge it or change
    #    either branch. It may notify reviewers and trigger repository workflows, so approval is
    #    scoped to this repository and this one Action.
    _policy_set(
        scope,
        GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET,
        description=(
            "Auto-approves only GitHub MCP create_branch and create_pull_request calls targeting "
            "agentydragon/gaffer-private; existing branches cannot be overwritten, the PR is not "
            "merged, and other writes remain human-approved."
        ),
        rules=[
            AutoApproveIf.argument_schema(
                actions={"github": ["create_branch"]},
                schema={
                    "type": "object",
                    "properties": {
                        "owner": {"const": "agentydragon"},
                        "repo": {"const": "gaffer-private"},
                        "branch": {"type": "string", "minLength": 1},
                        "from_branch": {"type": "string", "minLength": 1},
                    },
                    "required": ["owner", "repo", "branch"],
                    "additionalProperties": False,
                },
            ),
            AutoApproveIf.argument_schema(
                actions={"github": ["create_pull_request"]},
                schema={
                    "type": "object",
                    "properties": {
                        "owner": {"const": "agentydragon"},
                        "repo": {"const": "gaffer-private"},
                        "title": {"type": "string", "minLength": 1},
                        "head": {"type": "string", "minLength": 1},
                        "base": {"type": "string", "minLength": 1},
                        "body": {"type": "string"},
                        "draft": {"type": "boolean"},
                        "maintainer_can_modify": {"const": False},
                    },
                    "required": ["owner", "repo", "title", "head", "base"],
                    "additionalProperties": False,
                },
            ),
        ],
    )

    # Coinbase authenticates each request with a fresh JWT signed over its method, host and path,
    # which the egress proxy's placeholder substitution cannot produce. The `coinbase` PolicySet
    # grants selected Environments read access to this Secret and GET egress to api.coinbase.com, so
    # they sign requests locally. What makes handing out the key acceptable is that it can only view.
    ExternalSecret(
        scope,
        "coinbase-external-secret",
        metadata=ApiObjectMetadata(
            name=_COINBASE_SECRET,
            namespace=_NAMESPACE,
            annotations={
                "description": (
                    "ESO copy of the view-only Coinbase CDP key from external-creds, read by explicitly "
                    "authorized Haku, finance-agent, claude-ai, and haku-agent sandboxes."
                )
            },
        ),
        refresh_interval="1h",
        secret_store_ref=external_creds.STORE,
        data=[remote_data(_COINBASE_SECRET, key) for key in ("api_key", "api_secret")],
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
        deletion_policy=ExternalSecretSpecTargetDeletionPolicy.RETAIN,
    )
    _reader(
        scope,
        access.COINBASE,
        (access.CLAUDE_AI, *access.HAKU_IDENTITIES),
        rules=[
            RolePolicyRule(
                resources=[Secret.from_secret_name(scope, "coinbase-secret", _COINBASE_SECRET)], verbs=["get"]
            )
        ],
    )
    # OVH signatures include the request URL, timestamp and secret, so the Environment must
    # sign in memory. The key itself is limited by OVH to read-only billing/service paths.
    ExternalSecret(
        scope,
        "ovh-billing-external-secret",
        metadata=ApiObjectMetadata(
            name=_OVH_BILLING_SECRET,
            namespace=_NAMESPACE,
            annotations={"description": "Read-only OVH billing credential for explicitly authorized agents."},
        ),
        refresh_interval="1h",
        secret_store_ref=external_creds.STORE,
        data=[
            remote_data(_OVH_BILLING_SECRET, key) for key in ("application_key", "application_secret", "consumer_key")
        ],
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
        deletion_policy=ExternalSecretSpecTargetDeletionPolicy.RETAIN,
    )
    _reader(
        scope,
        access.OVH_BILLING,
        access.HAKU_IDENTITIES,
        rules=[
            RolePolicyRule(
                resources=[Secret.from_secret_name(scope, "ovh-billing-secret", _OVH_BILLING_SECRET)], verbs=["get"]
            )
        ],
    )
    _reader(
        scope,
        access.SANDBOX_READER,
        (access.CLAUDE_AI,),
        rules=[
            # A `kind: vm` Environment's guest: state, and `virtctl console` for a runner that never connected.
            RolePolicyRule(
                resources=[
                    custom_resource("kubevirt.io", "virtualmachines"),
                    custom_resource("kubevirt.io", "virtualmachineinstances"),
                ],
                verbs=["get", "list", "watch"],
            ),
            RolePolicyRule(
                resources=[custom_resource("subresources.kubevirt.io", "virtualmachineinstances/console")],
                verbs=["get"],
            ),
        ],
    )
    # Shared-diagnostics read of the staging Agentplane policy declarations themselves
    # (PolicySets, PolicyBindings, Identities, EgressCredentials, StoragePools and
    # StandingWorkloadRegistrations; EnvironmentTemplates stay out). These name credentials
    # but carry no secret values. The managed accounts get this Role through bind_accounts;
    # the static Haku identities get it here so they keep parity with the managed Haku launch
    # (test_agent_rbac.py), and the static claude-ai ServiceAccount too.
    _reader(
        scope,
        access.POLICY_READER,
        (*access.HAKU_IDENTITIES, access.CLAUDE_AI),
        rules=[
            RolePolicyRule(
                resources=[
                    custom_resource("agentplane.m.allegedly.works", "egresscredentials"),
                    custom_resource("agentplane.m.allegedly.works", "identities"),
                    custom_resource("agentplane.m.allegedly.works", "policybindings"),
                    custom_resource("agentplane.m.allegedly.works", "policysets"),
                    custom_resource("agentplane.m.allegedly.works", "standingworkloadregistrations"),
                    custom_resource("agentplane.m.allegedly.works", "storagepools"),
                ],
                verbs=["get", "list", "watch"],
            )
        ],
    )
    # GitHub downloads with nothing substituted: a release asset or a tag archive, which is what a
    # Bazel `http_archive` fetches, without the write-capable PAT `github-agentydragon-agent` carries.
    PolicySet(
        scope,
        "egresspolicy-github-downloads",
        metadata=ApiObjectMetadata(name=_GITHUB_DOWNLOADS_POLICY, namespace=_NAMESPACE),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                grants=[
                    Rule.egress(
                        hosts=[
                            "github.com",
                            # Where `github.com/.../archive/...` redirects.
                            "codeload.github.com",
                            # Where `github.com/.../releases/download/...` redirects.
                            "objects.githubusercontent.com",
                            "release-assets.githubusercontent.com",
                            # Raw file content off a ref, e.g. `raw.githubusercontent.com/<owner>/<repo>/<ref>/<path>`.
                            "raw.githubusercontent.com",
                        ],
                        methods=["GET", "HEAD"],
                    )
                ]
            )
        ),
    )

    # Mimir's Prometheus-compatible read API over the cluster Service, with no credential: the
    # gateway admits any in-cluster caller, and this rule is the whole fence. GET only, so an
    # Environment can query metrics but not push samples or reach the ruler and admin routes.
    PolicySet(
        scope,
        f"egresspolicy-{MIMIR_READS_POLICY}",
        metadata=ApiObjectMetadata(name=MIMIR_READS_POLICY, namespace=_NAMESPACE),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                grants=[
                    Rule.egress(
                        hosts=[mimir.GATEWAY.fqdn],
                        methods=["GET"],
                        paths=["/prometheus/api/v1/**"],
                        cluster_internal=True,
                    )
                ]
            )
        ),
    )

    # What a box of this Identity may reach. Egress and Action grants bind to the Identity;
    # Kubernetes API rights stay behind its named account use set and static RBAC.
    #
    # `haku-gitlab` substitutes the account-wide token of Haku's GitLab account, so an Environment of
    # this caller's acts as haku-agent across every project that account belongs to. It is here
    # because the operator asked for it; it is not a default any caller should inherit. `packages`
    # is the opposite end: public mirrors, no credential, GET and HEAD.
    # `github-clone` is a strict subset of `github-agentydragon-agent`; kept bound so clone still
    # works if that credential is ever unbound again. `github-agentydragon-agent` (egress.py)
    # substitutes a write-capable PAT with no path limit, so an Environment of this caller's can act as
    # that bot across the whole GitHub REST API and git protocol -- not just clone/push, and not
    # just create: it can edit and close what it opened -- by the operator's explicit choice, the
    # same shape of tradeoff `haku-gitlab` above already accepts for GitLab.
    #
    # TODO: `haku-gitlab` and `haku-mailbox` stay bound here for now even though haku-agent
    # (below) exists specifically to run in-cluster Haku-like Environments: claude-ai is still the
    # identity the same *logical* Haku agent runs as from Claude.ai/Claude Code's own
    # out-of-cluster infrastructure, so it still needs Haku's credentials (haku/TODO.md). Revisit
    # whether claude-ai should keep carrying them once haku-agent has been in use for a while.
    _account_binding(
        scope,
        CLAUDE_AI,
        policies=[
            *_HAKU_CLAUDE_BASE_POLICIES,
            BUILDBUDDY_POLICY,
            MIMIR_READS_POLICY,
            *HAKU_SHARED_ACTION_SETS,
            # Read-only PostScan Mail: Haku's Claude threads read the operator's scanned mail too.
            POSTSCANMAIL_READ_POLICY,
            # Operator, 2026-12-30: "Let's give them all routes with Todo to consider revisiting" (claude-ai
            # and haku-agent).
            *llm_route_sets.account_route_sets(),
        ],
        kubernetes_account="claude-ai",
    )

    claude_retained_launch = "claude-ai-retained-environment-launch"
    _policy_set(
        scope,
        claude_retained_launch,
        description="Lets claude-ai launch Environments from its retained Volume pair and operate its own Environments.",
        rules=[Rule.retained_environment_launch_as_self()],
    )
    PolicyBinding(
        scope,
        f"policybinding-{claude_retained_launch}",
        metadata=ApiObjectMetadata(name=claude_retained_launch, namespace=_NAMESPACE),
        spec=git_owned_policy_binding_spec(subject=CLAUDE_AI.identity_subject(), policy_sets=[claude_retained_launch]),
    )

    # haku-ui, Haku's operator UI, shares the Home Assistant and Grocy SF read sets with haku-anki.
    # Its legacy direct Action route is removed; its sidecar presents its standing SVID to the proxy.
    # haku-anki runs as this account too, for AnkiWeb sync: the one external host it needs (`sync.ankiweb.net`
    # and the `syncNN` shard hosts it redirects accounts to; `*.` never matches the apex, and these are
    # subdomains), through its egress sidecar. No credential is
    # presented: AnkiWeb login sends the account's own username and password in a compressed body that a
    # placeholder substitution cannot reach, so the real credentials stay in the Pod. haku-sandbox is one trust
    # domain, so the two workloads share a grant set: the haku-ui Pod can reach AnkiWeb and the haku-anki Pod
    # can read Home Assistant and Grocy and submit Action requests. This is the one grant claude-ai lacks.
    # Split the account if either
    # workload ever holds something the other must not.
    PolicySet(
        scope,
        "egresspolicy-ankiweb-sync",
        metadata=ApiObjectMetadata(name=ANKIWEB_SYNC_POLICY, namespace=_NAMESPACE),
        spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(grants=[Rule.egress(hosts=["*.ankiweb.net"])])),
    )
    # haku-jupyter, Haku's notebook server, runs as this account too. It showed no public traffic through
    # haku-egress-proxy (2026-11-08/09), so these hosts are a starting point the operator widens: the package
    # indexes and code hosts a notebook plausibly installs or reads from, GET/HEAD only, nothing presented.
    # The haku-ui and haku-anki Pods gain them too; all are within claude-ai's `github-downloads` and `packages`.
    PolicySet(
        scope,
        f"egresspolicy-{HAKU_NOTEBOOK_FETCH_POLICY}",
        metadata=ApiObjectMetadata(name=HAKU_NOTEBOOK_FETCH_POLICY, namespace=_NAMESPACE),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                grants=[
                    Rule.egress(
                        hosts=[
                            # keep-sorted start
                            "codeload.github.com",
                            "files.pythonhosted.org",
                            "github.com",
                            "objects.githubusercontent.com",
                            "pypi.org",
                            "raw.githubusercontent.com",
                            "registry.npmjs.org",
                            # keep-sorted end
                        ],
                        methods=["GET", "HEAD"],
                    )
                ]
            )
        ),
    )
    PolicyBinding(
        scope,
        "policybinding-haku-ui",
        metadata=ApiObjectMetadata(
            name=haku_ui.name,
            namespace=_NAMESPACE,
            annotations={
                "description": "What Haku's standing workloads (haku-sandbox), acting as this Identity, may reach and have auto-approved."
            },
        ),
        spec=git_owned_policy_binding_spec(
            subject=haku_ui.binding_subject(),
            policy_sets=[HOME_ASSISTANT_READS_SET, GROCY_SF_READS_SET, ANKIWEB_SYNC_POLICY, HAKU_NOTEBOOK_FETCH_POLICY],
        ),
    )

    # haku-gitlab-ci's jobs, through its egress relay (haku_gitlab_ci/egress_gateway.py): the hosts
    # Haku's CI reached through its former mitmproxy (haku-egress-proxy) over 2026-11-08/09 (about 60
    # CI jobs), each with the methods it used. Add a host when its `no-rule` decision for the
    # haku-gitlab-ci-egress Identity appears.
    PolicySet(
        scope,
        "egresspolicy-haku-gitlab-ci-build-fetch",
        metadata=ApiObjectMetadata(name=HAKU_GITLAB_CI_BUILD_FETCH_POLICY, namespace=_NAMESPACE),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                grants=[
                    Rule.egress(
                        hosts=[
                            # keep-sorted start
                            # Bazel's registry and its own releases.
                            "bcr.bazel.build",
                            "codeload.github.com",
                            "files.pythonhosted.org",
                            "github.com",
                            # rules_oci's gawk source.
                            "mirrors.kernel.org",
                            "nodejs.org",
                            "pypi.org",
                            "registry.npmjs.org",
                            "release-assets.githubusercontent.com",
                            "releases.bazel.build",
                            # keep-sorted end
                        ],
                        methods=["GET", "HEAD"],
                    )
                ]
            )
        ),
    )
    PolicyBinding(
        scope,
        "policybinding-haku-gitlab-ci-egress",
        metadata=ApiObjectMetadata(
            name=haku_gitlab_ci.name,
            namespace=_NAMESPACE,
            annotations={"description": "What haku-gitlab-ci's CI jobs, acting as this Identity, may reach."},
        ),
        spec=git_owned_policy_binding_spec(
            subject=haku_gitlab_ci.binding_subject(), policy_sets=[HAKU_GITLAB_CI_BUILD_FETCH_POLICY]
        ),
    )

    # Haku-like Environments get Coinbase only through this explicit combined PolicySet selection.
    # haku-agent acts as the `haku` preset's Kubernetes account: one kubectl identity for Haku. It
    # also receives SeaweedFS status and OVH billing egress.
    _account_binding(
        scope,
        HAKU_AGENT,
        policies=[
            *_HAKU_CLAUDE_BASE_POLICIES,
            *HAKU_SHARED_ACTION_SETS,
            POSTSCANMAIL_READ_POLICY,
            SEAWEEDFS_STATUS_POLICY,
            OVH_BILLING_POLICY,
            # Every LLM route set, as for claude-ai above.
            *llm_route_sets.account_route_sets(),
        ],
        kubernetes_account="haku",
    )

    # Every sandbox Action, auto-approved. Approving each one individually would not be a
    # boundary: a sandbox runs as the account that asked for it, so the whole group can do
    # exactly what that account can already do, and `exec` inside it is not narrower than
    # `provision` of it. What decides whether this is safe for an account is that account's own
    # egress and Kubernetes authority, which is why this set is bound per caller and not by default.
    _exact_actions_policy_set(
        scope,
        SANDBOX_SELF_SET,
        description=(
            "Auto-approves every sandbox Action: a caller's own boxes, which act only as that caller, "
            "and reads of the templates they are made from."
        ),
        actions={SANDBOX_GROUP: sorted(action.value for action in Action)},
    )

    # Home Assistant's read-only surface (see _HOME_ASSISTANT_READS_ACTIONS above for the
    # reviewed tool list and exclusions).
    _exact_actions_policy_set(
        scope,
        HOME_ASSISTANT_READS_SET,
        description="The reviewed read-only subset of Home Assistant MCP's default catalog, and the read-only REST routes the egress proxy presents Home Assistant's reader token on; every other Home Assistant Action stays on the human path.",
        actions={"home_assistant": _HOME_ASSISTANT_READS_ACTIONS},
        additional_rules=home_assistant_read_egress_rules(),
        git_owned_credentials=[HOME_ASSISTANT_READONLY_CREDENTIAL],
    )

    # Gmail's and Google Calendar's read-only surfaces (see the _GMAIL_READS_ACTIONS /
    # _GOOGLE_CALENDAR_READS_ACTIONS lists above for the reviewed tool lists and exclusions).
    _exact_actions_policy_set(
        scope,
        GMAIL_READS_SET,
        description="The reviewed read-only subset of the Gmail MCP backend's catalog; every write stays on the human path.",
        actions={"gmail": _GMAIL_READS_ACTIONS},
    )
    _exact_actions_policy_set(
        scope,
        GOOGLE_CALENDAR_READS_SET,
        description="The reviewed read-only subset of the Google Calendar MCP backend's catalog; create_event stays on the human path.",
        actions={"google_calendar": _GOOGLE_CALENDAR_READS_ACTIONS},
    )

    _exact_actions_policy_set(
        scope,
        TANA_READS_SET,
        description="The reviewed read-only subset of the Tana MCP backend's catalog, plus get_or_create_calendar_node; every other write and open_node stay on the human path.",
        actions={"tana": _TANA_READS_ACTIONS},
    )
    _exact_actions_policy_set(
        scope,
        GROCY_SF_READS_SET,
        description="The reviewed read-only subset of the Grocy SF MCP backend's catalog, and the GET-only REST routes the egress proxy presents Grocy's service-account password on; every write, open_product_stock included, stays on the human path.",
        actions={"grocy_sf": _GROCY_SF_READS_ACTIONS},
        additional_rules=grocy_sf_read_egress_rules(),
        git_owned_credentials=[GROCY_SF_READONLY_CREDENTIAL],
    )

    # SSH MCP's `list_targets`: it names which machine/user targets are configured and whether
    # each one's local key is present -- no hostname is dialed, no command runs, and no secret
    # material is returned. Every other `ssh` Action (running a command against a target) stays
    # on the human path.
    _exact_actions_policy_set(
        scope,
        SSH_READS_SET,
        description="Auto-approves the SSH MCP backend's list_targets, which only names configured targets and key availability; every other SSH Action stays on the human path.",
        actions=_SSH_READS,
    )

    _exact_actions_policy_set(
        scope,
        KUBERNETES_INSPECTION_READS_SET,
        description=(
            "Auto-approves kubernetes_admin's node stats and node/Pod resource-usage reads; every "
            "other kubernetes_admin Action stays on the human path."
        ),
        actions={"kubernetes_admin": _KUBERNETES_INSPECTION_READS_ACTIONS},
    )
