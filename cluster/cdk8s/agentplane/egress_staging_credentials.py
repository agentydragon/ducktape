"""agentplane-staging's egress credentials: each real account the staging proxy presents for a
sandbox, with the Secret plumbing that delivers it and, beyond the GitHub PAT whose EgressCredential
and policy `egress.py` defines, the egress PolicySet that scopes where it is presented.

Keep each public Gateway egress PolicySet in sync with the shared Cilium backend grants in
add_staging_egress_credentials: a Gateway on the proxy's own node rechecks the proxy's egress
against the selected backend's identity and target port. Node:443 alone completes TLS but returns HTTP 403 (#9495). Reuse the backend's
ServiceRef so selector/port changes propagate; the egress PolicySet still fences hosts, paths,
methods and credentials. See cluster/docs/cilium_network_policy.md, "Egress through a local Gateway".
"""

from collections.abc import Sequence

from agentplane_m_egresscredential_crds.works.allegedly.m.agentplane import (
    EgressCredentialSpecForProvider,
    EgressCredentialSpecForProviderSource,
    EgressCredentialSpecForProviderTargets,
    EgressCredentialSpecForProviderTargetsMethod,
)
from agentplane_m_policyset_crds.works.allegedly.m.agentplane import (
    PolicySet,
    PolicySetSpec,
    PolicySetSpecForProvider,
    PolicySetSpecForProviderRules,
    PolicySetSpecForProviderRulesCredentialRef,
    PolicySetSpecForProviderRulesGithubApi,
    PolicySetSpecForProviderRulesGithubApiPullRequests,
    PolicySetSpecForProviderRulesGithubApiPullRequestsClose,
    PolicySetSpecForProviderRulesGithubApiPullRequestsCloseAuthor,
    PolicySetSpecForProviderRulesGithubApiPullRequestsCreate,
    PolicySetSpecForProviderRulesGithubApiPullRequestsEdit,
    PolicySetSpecForProviderRulesGithubApiPullRequestsEditAuthor,
    PolicySetSpecForProviderRulesGithubApiStacks,
    PolicySetSpecForProviderRulesGithubApiStacksMemberPullRequests,
    PolicySetSpecForProviderRulesGithubApiStacksMemberPullRequestsAuthor,
    PolicySetSpecForProviderRulesGitSmartHttp,
    PolicySetSpecForProviderRulesGitSmartHttpPush,
    PolicySetSpecForProviderRulesGitSmartHttpPushOperations,
    PolicySetSpecForProviderRulesMethods,
    PolicySetSpecForProviderRulesPostgres,
    PolicySetSpecForProviderRulesType,
)
from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ServiceAccount
from constructs import Construct

from cluster.cdk8s import cilium, external_creds
from cluster.cdk8s.activitywatch import app as activitywatch
from cluster.cdk8s.agentplane import database, gaffer_archive
from cluster.cdk8s.agentplane.egress import HOME_ASSISTANT_HOST
from cluster.cdk8s.agentplane.egress_credentials import (
    GITHUB_PAT_SECRET,
    credential_external_secret,
    inference_credentials,
)
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_database import READER_ROLE, Database, role_secret_name
from cluster.cdk8s.aiquota import AGENTPLANE_STAGING_BEARER, SERVICE as AIQUOTA_SERVICE
from cluster.cdk8s.authentik import app as authentik
from cluster.cdk8s.clickhouse import client as clickhouse
from cluster.cdk8s.external_secrets.single_secret_store import single_secret_store
from cluster.cdk8s.haku import mailbox, mailbox_endpoint
from cluster.cdk8s.home_assistant.app import AGENTPLANE_READER_TOKEN
from cluster.cdk8s.monitoring import mimir
from cluster.cdk8s.plaid_mcp import db as plaid_db, pgweb as plaid_pgweb
from cluster.cdk8s.platform_sessions import app as platform_sessions
from cluster.cdk8s.providers.agentplane.egress_credential import EgressCredential, Source
from cluster.cdk8s.providers.agentplane.policy_set import Rule, follow_git_credentials
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, NetworkPolicy
from cluster.cdk8s.public_coder.egress import add_gateway_resources
from cluster.cdk8s.seaweedfs import endpoints as seaweedfs
from cluster.cdk8s.service_ref import ServiceRef

# Written by tf/gitops/agent-machine-access/grocy-sf.tf into agents-infra, named after the Authentik
# service account whose app password it holds.
_GROCY_SF_ACCOUNT = "agentplane-grocy-sf-readonly"
# Minted for Authentik's `haku` service account and published into flux-system by the
# authentik-jwt-rotation CronJob (`haku-mail` entry); haku/mailbox.py mirrors the same Secret into
# haku-sandbox.
_HAKU_MAIL_TOKEN = "haku-mail-token"

# The staging-only egress PolicySets created below, each carrying a credential that exists
# only here. Exported because a launch preset or a PolicyBinding refers to them by name; as in
# egress.py, a name lives with the policy that answers to it.
GAFFER_CONTRIBUTE_POLICY = gaffer_archive.CONTRIBUTOR_TOKEN
FINANCE_AGENT_POLICY = "finance-agent-agentplane"
HEALTH_INSURANCE_READ_POLICY = "health-insurance-finance-agent"
HAKU_FINANCE_POLICY = "finance-agent-haku"
HAKU_GITLAB_POLICY = "haku-gitlab"
HAKU_MAILBOX_POLICY = "haku-mailbox"
GOOGLE_READONLY_POLICY = "google-readonly"
ACTIVITYWATCH_READ_POLICY = "activitywatch-read"
AIQUOTA_READ_POLICY = "aiquota-read"
QUEST_SCHEDULER_READ_POLICY = "quest-scheduler-read"
THRIVE_READ_POLICY = "thrive-read"
POSTSCANMAIL_READ_POLICY = "postscanmail-read"
PLAID_PGWEB_CREDENTIAL = "plaid-pgweb"
PLAID_POSTGRES_READ_POLICY = "plaid-postgres-read"
AGENTPLANE_POSTGRES_READ_POLICY = "agentplane-postgres-read"
_PLAID_CA = "agentplane-plaid-postgres-ca"
_AGENTPLANE_CA = "agentplane-staging-postgres-ca"
POSTGRES_CA_COPIES = (_PLAID_CA, _AGENTPLANE_CA)
# Credentials whose egress rules ride in the Action PolicySets that approve the same system's
# reads (actions_staging_policies.py), so a binding to one set grants both.
GROCY_SF_READONLY_CREDENTIAL = "grocy-sf-readonly"
HOME_ASSISTANT_READONLY_CREDENTIAL = "home-assistant-readonly"


def add_staging_egress_credentials(scope: Construct, *, env: Environment) -> None:
    namespace, credentials_namespace = env.namespace, env.egress.credentials_namespace
    construct = Construct(scope, "staging-egress-credentials")
    reader = ServiceAccount(
        construct,
        "reader",
        metadata=ApiObjectMetadata(name=external_creds.READER_NAME, namespace=credentials_namespace),
    )
    credential_external_secret(
        construct,
        namespace=credentials_namespace,
        target=GITHUB_PAT_SECRET,
        source="github-agentydragon-agent",
        key="token",
        store=external_creds.STORE_NAME,
    )
    archive = "gaffer-private-archive"
    _present(
        construct,
        archive,
        namespace=namespace,
        credential=archive,
        description="Read source archives of agentydragon/gaffer-private with a repository-scoped GitHub App token.",
        source=Source.secret_ref(name=archive, key="token"),
        targets=[_BEARER],
        rules=[
            _rule(
                archive,
                "api.github.com",
                method=PolicySetSpecForProviderRulesMethods.GET,
                paths=["/repos/agentydragon/gaffer-private/tarball/*"],
            ),
            # GitHub redirects private archives to a signed URL on codeload.
            Rule.egress(
                hosts=["codeload.github.com"],
                methods=[PolicySetSpecForProviderRulesMethods.GET],
                paths=["/agentydragon/gaffer-private/legacy.tar.gz/*"],
            ),
        ],
    )
    _gaffer_contributor(construct, namespace=namespace)
    _haku_gitlab(construct, reader=reader, namespace=namespace, credentials_namespace=credentials_namespace)
    _gitlab_git(
        construct,
        reader=reader,
        namespace=namespace,
        credentials_namespace=credentials_namespace,
        project="agentydragon/finance-agent",
        credentials=(FINANCE_AGENT_POLICY, HAKU_FINANCE_POLICY),
    )
    _gitlab_git(
        construct,
        reader=reader,
        namespace=namespace,
        credentials_namespace=credentials_namespace,
        project="agentydragon/health-insurance",
        credentials=(HEALTH_INSURANCE_READ_POLICY,),
        read_only=True,
    )
    _google_readonly(construct, namespace=namespace)
    _postscanmail_read(construct, reader=reader, namespace=namespace, credentials_namespace=credentials_namespace)
    _grocy_sf_readonly(construct, reader=reader, namespace=namespace, credentials_namespace=credentials_namespace)
    _home_assistant_readonly(construct, reader=reader, namespace=namespace, credentials_namespace=credentials_namespace)
    _activitywatch_read(construct, reader=reader, namespace=namespace, credentials_namespace=credentials_namespace)
    _aiquota_read(construct, reader=reader, namespace=namespace, credentials_namespace=credentials_namespace)
    _quest_scheduler_read(construct, namespace=namespace)
    _thrive_read(construct, namespace=namespace)
    _haku_mailbox(construct, reader=reader, namespace=namespace, credentials_namespace=credentials_namespace)
    _buildbuddy(construct, credentials_namespace=credentials_namespace)
    _plaid_pgweb(construct, reader=reader, namespace=namespace, credentials_namespace=credentials_namespace)
    _postgres_read(
        construct,
        env=env,
        reader=reader,
        name=PLAID_POSTGRES_READ_POLICY,
        endpoint=plaid_db.POSTGRES.rw,
        databases=[plaid_db.DATABASE],
        username=plaid_db.READONLY_ROLE,
        secret=plaid_db.READONLY.name,
        server_ca=plaid_db.SERVER_CA_SECRET,
        ca_copy=_PLAID_CA,
        description="Read Plaid with psql as plaid_ro. Use the placeholder as the PostgreSQL password.",
    )
    # Central egress already reaches these CNPG Pods for its own database. The
    # agent route must only address the replica Service, even during failover.
    postgres = database.postgres(env)
    _postgres_read(
        construct,
        env=env,
        reader=reader,
        name=AGENTPLANE_POSTGRES_READ_POLICY,
        endpoint=postgres.ro,
        databases=list(Database),
        username=READER_ROLE,
        secret=role_secret_name(READER_ROLE),
        server_ca=f"{postgres.name}-ca",
        ca_copy=_AGENTPLANE_CA,
        description=(
            "Read reviewed tables across all Agentplane databases on a staging replica. Includes private Session "
            "history and tool data across Identities. Excludes OAuth token tables. "
            "Use the placeholder as the PostgreSQL password."
        ),
    )
    inference_credentials(construct, reader=reader, credentials_namespace=credentials_namespace)
    add_gateway_resources(construct, reader=reader, namespace=namespace, credentials_namespace=credentials_namespace)
    # Keep these grants in sync with the egress PolicySets in the named functions below.
    NetworkPolicy(
        construct,
        "networkpolicy-egress-staging-credentials",
        metadata=ApiObjectMetadata(name="egress-staging-credentials", namespace=namespace),
        endpoint_selector=cilium.AGENTPLANE_STAGING_PROXY.selector,
        egress=[
            authentik.SERVER.egress(),  # _grocy_sf_readonly: the public route targets Authentik's outpost.
            activitywatch.READ.egress(),  # _activitywatch_read: bearer read sidecar.
            AIQUOTA_SERVICE.egress(),  # _aiquota_read: public Gateway and internal Service routes.
            platform_sessions.SERVICE.egress(),  # _quest_scheduler_read: public Gateway's read-only API backend.
            clickhouse.HTTP.egress(),  # _aiquota_read: typed history.
            mailbox.HTTP.egress(),  # _haku_mailbox: application policy excludes management APIs.
            plaid_pgweb.SERVICE.egress(),  # _plaid_pgweb.
            plaid_db.POSTGRES.rw.egress(),  # _postgres_read.
            mimir.GATEWAY.egress(),  # `mimir-reads` (actions_staging_policies.py): credentialless metric reads.
            # `cluster-diagnostics-identity` (agent_access_profiles.seaweedfs_status_egress_rules): GET status reads.
            EgressRule.to_endpoints(
                seaweedfs.MASTER_PODS.cilium, seaweedfs.MASTER.pod_port, seaweedfs.MASTER_METRICS_PORT
            ),
            EgressRule.to_endpoints(
                seaweedfs.VOLUME_PODS.cilium, seaweedfs.VOLUME_HTTP_PORT, seaweedfs.VOLUME_METRICS_PORT
            ),
        ],
    )


_BASIC_PASSWORD = EgressCredentialSpecForProviderTargets(
    header="Authorization", method=EgressCredentialSpecForProviderTargetsMethod.BASIC_PASSWORD
)
_BEARER = EgressCredentialSpecForProviderTargets(
    header="Authorization", method=EgressCredentialSpecForProviderTargetsMethod.SCHEME_TOKEN, scheme="Bearer"
)


def _postscanmail_read(scope: Construct, *, reader: ServiceAccount, namespace: str, credentials_namespace: str) -> None:
    source = _copy_secret(
        scope,
        POSTSCANMAIL_READ_POLICY,
        reader=reader,
        credentials_namespace=credentials_namespace,
        source_namespace="postscanmail-mcp",
        source="postscanmail-mcp-api-key",
        key="POSTSCANMAIL_API_KEY",
        target=POSTSCANMAIL_READ_POLICY,
    )
    _present(
        scope,
        POSTSCANMAIL_READ_POLICY,
        namespace=namespace,
        credential=POSTSCANMAIL_READ_POLICY,
        description="Read PostScan Mail items and automation rules using the account API key.",
        source=source,
        targets=[
            EgressCredentialSpecForProviderTargets(
                header="x-api-key", method=EgressCredentialSpecForProviderTargetsMethod.WHOLE_VALUE
            )
        ],
        rules=[
            _rule(
                POSTSCANMAIL_READ_POLICY,
                "api.postscanmail.com",
                method=PolicySetSpecForProviderRulesMethods.GET,
                paths=["/api/account-docs/**"],
            ),
            # Item listings return signed URLs for the scanned content and cover image.
            # These requests authenticate with the URL signature, not the API key.
            Rule.egress(
                hosts=["api.postscanmail.com"],
                methods=[PolicySetSpecForProviderRulesMethods.GET],
                paths=["/account-docs/v2/items/*/pdf-content", "/account-docs/v2/items/*/cover-image"],
            ),
        ],
    )


def _copy_secret(
    scope: Construct,
    store: str,
    *,
    reader: ServiceAccount,
    credentials_namespace: str,
    source_namespace: str,
    source: str,
    key: str,
    target: str | None = None,
) -> EgressCredentialSpecForProviderSource:
    """Copy one key through a single-Secret store and return its destination for the egress credential."""
    name = target or source
    credential_external_secret(
        scope,
        namespace=credentials_namespace,
        target=name,
        source=source,
        key=key,
        store=single_secret_store(
            scope, f"agentplane-staging-{store}", reader=reader, source_namespace=source_namespace, source_secret=source
        ),
    )
    return Source.secret_ref(name=name, key=key)


def _rule(
    credential: str,
    *hosts: str,
    method: PolicySetSpecForProviderRulesMethods | None = None,
    paths: Sequence[str] | None = None,
    cluster_internal: bool | None = None,
) -> PolicySetSpecForProviderRules:
    return Rule.egress(
        hosts=list(hosts),
        cluster_internal=cluster_internal,
        methods=None if method is None else [method],
        paths=None if paths is None else list(paths),
        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name=credential),
    )


def _credential(
    scope: Construct,
    id: str,
    *,
    namespace: str,
    credential: str,
    description: str,
    source: EgressCredentialSpecForProviderSource,
    targets: Sequence[EgressCredentialSpecForProviderTargets],
) -> None:
    EgressCredential(
        scope,
        f"egresscredential-{id}",
        metadata=ApiObjectMetadata(name=credential, namespace=namespace),
        definition=EgressCredentialSpecForProvider(description=description, source=source, targets=targets),
    )


def _present(
    scope: Construct,
    policy: str,
    *,
    namespace: str,
    credential: str,
    description: str,
    source: EgressCredentialSpecForProviderSource,
    targets: Sequence[EgressCredentialSpecForProviderTargets],
    rules: Sequence[PolicySetSpecForProviderRules],
) -> None:
    """The EgressCredential `credential`, read from `source`, and the egress PolicySet `policy`
    that scopes where the proxy presents it."""
    _credential(
        scope,
        policy,
        namespace=namespace,
        credential=credential,
        description=description,
        source=source,
        targets=targets,
    )
    PolicySet(
        scope,
        f"egresspolicy-{policy}",
        metadata=ApiObjectMetadata(name=policy, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(rules=rules), reference_policies=follow_git_credentials(credential)
        ),
    )


def _gaffer_contributor(scope: Construct, *, namespace: str) -> None:
    # Keep the current PolicySet name so existing bindings select the two repositories.
    rules = []
    repositories = {
        gaffer_archive.CONTRIBUTOR_TOKEN: "gaffer-private",
        gaffer_archive.DUCKTAPE_CONTRIBUTOR_TOKEN: "ducktape",
    }
    for name, repo in repositories.items():
        _credential(
            scope,
            name,
            namespace=namespace,
            credential=name,
            description=f"Scoped Git and GitHub API access to agentydragon/{repo}.",
            source=Source.secret_ref(name=name, key="token"),
            targets=[_BASIC_PASSWORD, _BEARER],
        )
        rules.extend(_github_contributor_rules(name, f"agentydragon/{repo}"))
    PolicySet(
        scope,
        f"egresspolicy-{GAFFER_CONTRIBUTE_POLICY}",
        metadata=ApiObjectMetadata(name=GAFFER_CONTRIBUTE_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(rules=rules), reference_policies=follow_git_credentials(*repositories)
        ),
    )


def _github_contributor_rules(credential_name: str, repository: str) -> list[PolicySetSpecForProviderRules]:
    credential = PolicySetSpecForProviderRulesCredentialRef(name=credential_name)
    agent_refs = "refs/heads/agent/*"
    return [
        PolicySetSpecForProviderRules(
            type=PolicySetSpecForProviderRulesType.GIT_SMART_HTTP,
            credential_ref=credential,
            git_smart_http=PolicySetSpecForProviderRulesGitSmartHttp(
                repository_url=f"https://github.com/{repository}.git",
                fetch=True,
                push=[
                    PolicySetSpecForProviderRulesGitSmartHttpPush(
                        refs=agent_refs,
                        operations=[
                            PolicySetSpecForProviderRulesGitSmartHttpPushOperations.CREATE,
                            PolicySetSpecForProviderRulesGitSmartHttpPushOperations.FORCE_PUSH,
                            PolicySetSpecForProviderRulesGitSmartHttpPushOperations.DELETE,
                        ],
                    )
                ],
            ),
        ),
        PolicySetSpecForProviderRules(
            type=PolicySetSpecForProviderRulesType.GITHUB_API,
            credential_ref=credential,
            github_api=PolicySetSpecForProviderRulesGithubApi(
                repository=repository,
                credential_principal_id="281469510",  # ducktape-automation[bot] user ID, not App ID.
                pull_requests=PolicySetSpecForProviderRulesGithubApiPullRequests(
                    read=True,
                    create=PolicySetSpecForProviderRulesGithubApiPullRequestsCreate(head_refs=[agent_refs]),
                    edit=PolicySetSpecForProviderRulesGithubApiPullRequestsEdit(
                        author=PolicySetSpecForProviderRulesGithubApiPullRequestsEditAuthor.CREDENTIAL_PRINCIPAL
                    ),
                    close=PolicySetSpecForProviderRulesGithubApiPullRequestsClose(
                        author=PolicySetSpecForProviderRulesGithubApiPullRequestsCloseAuthor.CREDENTIAL_PRINCIPAL
                    ),
                ),
                stacks=PolicySetSpecForProviderRulesGithubApiStacks(
                    read=True,
                    create=True,
                    append=True,
                    unstack=True,
                    member_pull_requests=PolicySetSpecForProviderRulesGithubApiStacksMemberPullRequests(
                        author=PolicySetSpecForProviderRulesGithubApiStacksMemberPullRequestsAuthor.CREDENTIAL_PRINCIPAL,
                        head_refs=[agent_refs],
                    ),
                ),
            ),
        ),
    ]


def _haku_gitlab(scope: Construct, *, reader: ServiceAccount, namespace: str, credentials_namespace: str) -> None:
    source = _copy_secret(
        scope,
        HAKU_GITLAB_POLICY,
        reader=reader,
        credentials_namespace=credentials_namespace,
        source_namespace="gitlab",
        source=HAKU_GITLAB_POLICY,
        key="token",
    )
    _present(
        scope,
        HAKU_GITLAB_POLICY,
        namespace=namespace,
        credential=HAKU_GITLAB_POLICY,
        description=(
            "The api + write_repository personal access token of `haku-agent`, Haku's GitLab "
            "service account (tf/gitops/gitlab). It acts with that account's project memberships, "
            "Maintainer on haku-state included. Git sends it as the Basic password; the API "
            "takes it as a Bearer token or the PRIVATE-TOKEN header, which glab uses."
        ),
        source=source,
        targets=[
            _BASIC_PASSWORD,
            _BEARER,
            EgressCredentialSpecForProviderTargets(
                header="PRIVATE-TOKEN", method=EgressCredentialSpecForProviderTargetsMethod.WHOLE_VALUE
            ),
        ],
        # No method or path list: the token is account-wide, so a verb or path list would narrow
        # the request without narrowing the authority behind it.
        rules=[_rule(HAKU_GITLAB_POLICY, "gitlab.allegedly.works")],
    )


def _gitlab_git(
    scope: Construct,
    *,
    reader: ServiceAccount,
    namespace: str,
    credentials_namespace: str,
    project: str,
    credentials: Sequence[str],
    read_only: bool = False,
) -> None:
    """One GitLab project token per credential, copied from its same-named Secret in `gitlab`
    and presented only on that project's Git discovery, fetch and push endpoints."""
    repo = f"/{project}.git"
    for credential in credentials:
        source = _copy_secret(
            scope,
            credential,
            reader=reader,
            credentials_namespace=credentials_namespace,
            source_namespace="gitlab",
            source=credential,
            key="password",
        )
        _present(
            scope,
            credential,
            namespace=namespace,
            credential=credential,
            description=(
                f"GitLab project token {credential} for {'reading' if read_only else 'fetching and pushing'} "
                f"{project}. Use HTTP Basic with username oauth2."
            ),
            source=source,
            targets=[_BASIC_PASSWORD],
            rules=[
                _rule(
                    credential,
                    "gitlab.allegedly.works",
                    method=PolicySetSpecForProviderRulesMethods.GET,
                    paths=[f"{repo}/info/refs", *([f"{repo}/gitlab-lfs/objects/**"] if read_only else [])],
                ),
                _rule(
                    credential,
                    "gitlab.allegedly.works",
                    method=PolicySetSpecForProviderRulesMethods.POST,
                    paths=[
                        f"{repo}/git-upload-pack",
                        *([f"{repo}/info/lfs/objects/batch"] if read_only else [f"{repo}/git-receive-pack"]),
                    ],
                ),
            ],
        )


def _google_readonly(scope: Construct, *, namespace: str) -> None:
    # The Secret itself arrives by Airlock's ClusterExternalSecret
    # (cluster/cdk8s/airlock.py).
    credential = "google-readonly"
    _present(
        scope,
        GOOGLE_READONLY_POLICY,
        namespace=namespace,
        credential=credential,
        description=(
            "A Google OAuth access token minted and refreshed by Airlock "
            "(cluster/k8s/agents/airlock), mirrored into this namespace by ESO: the token of "
            "Airlock's `google` provider, whose scopes are all `.readonly` (Gmail, Calendar, "
            "Drive, Drive Activity, Tasks, Contacts, Docs, Sheets, Slides, YouTube). What the "
            "token was actually granted is whatever the operator consented to at Airlock, which "
            "can be narrower than that list -- an API outside it answers 403 "
            "`insufficientPermissions`. `google-readonly`'s rules restrict where the proxy "
            "presents it."
        ),
        source=Source.secret_ref(name="google-access-token", key="access_token"),
        targets=[_BEARER],
        rules=[
            # One API per host, so read-only methods are the only restriction needed.
            _rule(
                credential,
                # keep-sorted start
                "docs.googleapis.com",
                "gmail.googleapis.com",
                "people.googleapis.com",
                "sheets.googleapis.com",
                "slides.googleapis.com",
                "tasks.googleapis.com",
                "youtube.googleapis.com",
                # keep-sorted end
                method=PolicySetSpecForProviderRulesMethods.GET,
            ),
            # www.googleapis.com serves many Google APIs, so paths pick the ones meant here.
            # YouTube is reachable on both hosts; client libraries differ on which they use.
            _rule(
                credential,
                "www.googleapis.com",
                method=PolicySetSpecForProviderRulesMethods.GET,
                paths=["/calendar/v3/**", "/drive/v3/**", "/youtube/v3/**"],
            ),
            # Drive Activity's only read is a POST query.
            _rule(
                credential,
                "driveactivity.googleapis.com",
                method=PolicySetSpecForProviderRulesMethods.POST,
                paths=["/v2/activity:query"],
            ),
        ],
    )


def _grocy_sf_readonly(scope: Construct, *, reader: ServiceAccount, namespace: str, credentials_namespace: str) -> None:
    credential = GROCY_SF_READONLY_CREDENTIAL
    source = _copy_secret(
        scope,
        "grocy-sf",
        reader=reader,
        credentials_namespace=credentials_namespace,
        source_namespace="agents-infra",
        source=_GROCY_SF_ACCOUNT,
        key="password",
        target=credential,
    )
    _credential(
        scope,
        credential,
        namespace=namespace,
        credential=credential,
        description=(
            f"The app password of `{_GROCY_SF_ACCOUNT}`, an Authentik service account admitted to "
            "the grocy-sf application (tf/gitops/agent-machine-access/grocy-sf.tf), copied into "
            "this namespace by ESO. Send it as HTTP Basic under that username. Grocy knows the "
            "account as a user with no permissions, and the `grocy-sf-reads` PolicySet presents the "
            "password only on GETs to Grocy's read routes."
        ),
        source=source,
        # The grocy-sf.allegedly.works outpost turns HTTP Basic into a client_credentials grant
        # against its own proxy provider, so the placeholder travels as the password half. A
        # client sends the username itself; only the password is substituted here.
        targets=[_BASIC_PASSWORD],
    )


def grocy_sf_read_egress_rules() -> list[PolicySetSpecForProviderRules]:
    """Where the proxy presents `grocy-sf-readonly`; part of the `grocy-sf-reads` PolicySet."""
    return [
        # Talks to Grocy's own REST API (grocy-sf.allegedly.works/api/...) rather than
        # the grocy-mcp-sf MCP server: the MCP server's whole tool surface, reads and
        # writes alike, sits behind one POST /mcp JSON-RPC endpoint, which a host/method/
        # path rule cannot see inside to scope to reads only. Grocy's REST verbs express
        # that distinction directly, so GET-only admits exactly the read routes
        # (entities/stock/user/system/file); PUT, POST and DELETE -- every write -- are
        # refused by the proxy regardless of path.
        _rule(
            GROCY_SF_READONLY_CREDENTIAL,
            "grocy-sf.allegedly.works",
            method=PolicySetSpecForProviderRulesMethods.GET,
            paths=[
                # keep-sorted start
                "/api/files/**",
                "/api/objects/**",
                # `/api/stock/**` does not match `/api/stock` itself.
                "/api/stock",
                "/api/stock/**",
                "/api/system/db-changed-time",
                "/api/system/info",
                "/api/user",
                # keep-sorted end
            ],
        )
    ]


def _home_assistant_readonly(
    scope: Construct, *, reader: ServiceAccount, namespace: str, credentials_namespace: str
) -> None:
    credential = HOME_ASSISTANT_READONLY_CREDENTIAL
    source = _copy_secret(
        scope,
        "home-assistant",
        reader=reader,
        credentials_namespace=credentials_namespace,
        source_namespace=AGENTPLANE_READER_TOKEN.secret_namespace,
        source=AGENTPLANE_READER_TOKEN.secret_name,
        key="token",
        target=credential,
    )
    _credential(
        scope,
        credential,
        namespace=namespace,
        credential=credential,
        description=(
            "A long-lived token of `agentplane-reader`, a Home Assistant user in the read-only "
            "group, which the Home Assistant provisioner (homeassistant/provisioner) creates and "
            "keeps valid; ESO copies it into this namespace. Home Assistant refuses that user every service "
            "call, and the `home-assistant-reads` PolicySet presents the token only on GETs of "
            "entity states and their history."
        ),
        source=source,
        targets=[_BEARER],
    )


def home_assistant_read_egress_rules() -> list[PolicySetSpecForProviderRules]:
    """Where the proxy presents `home-assistant-readonly`; part of the `home-assistant-reads` PolicySet."""
    return [
        # A path rule sees no query string, so `/api/history/period/*` admits every entity's
        # history, not only the one a `filter_entity_id` names: the same reach as the
        # read-only group's, which covers every entity.
        _rule(
            HOME_ASSISTANT_READONLY_CREDENTIAL,
            HOME_ASSISTANT_HOST,
            cluster_internal=True,
            method=PolicySetSpecForProviderRulesMethods.GET,
            paths=["/api/states", "/api/states/*", "/api/history/period/*"],
        )
    ]


def _activitywatch_read(
    scope: Construct, *, reader: ServiceAccount, namespace: str, credentials_namespace: str
) -> None:
    # Exact source access: the activitywatch namespace also holds the write token.
    source = _copy_secret(
        scope,
        "activitywatch",
        reader=reader,
        credentials_namespace=credentials_namespace,
        source_namespace="activitywatch",
        source="activitywatch-read-token",
        key="token",
    )
    credential = "activitywatch-read"
    host = activitywatch.READ_HOSTNAME
    _present(
        scope,
        ACTIVITYWATCH_READ_POLICY,
        namespace=namespace,
        credential=credential,
        description=(
            "The static bearer of the central ActivityWatch server's read route "
            "(cluster/docs/activitywatch/README.md), copied into this namespace by ESO. The "
            "route's own proxy admits it on GETs and on POST to its query endpoint (with or "
            "without the trailing slash) only, so it cannot write; what it reads is every "
            "device's window titles, URLs and AFK history."
        ),
        source=source,
        targets=[_BEARER],
        rules=[
            # The API half of what the read route admits; its web UI stays unreachable.
            _rule(credential, host, method=PolicySetSpecForProviderRulesMethods.GET, paths=["/api/0/**"]),
            # Both spellings of the query endpoint, as the route answers both (its anchored block in
            # cluster/k8s/activitywatch/bearer-proxy.conf.template): a spelling this fence refuses
            # dies with `403 denied; reason=no-rule` before the route could redirect it. Two paths
            # rather than one glob: `*` does not cross a `/` and `/api/0/query/**` does not match the
            # bare `/api/0/query`, so no single pattern covers both without also admitting
            # `/api/0/queryanything`.
            _rule(
                credential,
                host,
                method=PolicySetSpecForProviderRulesMethods.POST,
                paths=["/api/0/query", "/api/0/query/"],
            ),
        ],
    )


def _aiquota_read(scope: Construct, *, reader: ServiceAccount, namespace: str, credentials_namespace: str) -> None:
    """Live quotas from aiquota's API and their typed history in ClickHouse, one grant for both."""
    # The API bearer arrives by aiquota's own bearer mirror (aiquota.py), not a store here.
    credential = "aiquota-read"
    _credential(
        scope,
        AIQUOTA_READ_POLICY,
        namespace=namespace,
        credential=credential,
        description=(
            "aiquota's shared API bearer (aiquota.py), mirrored into this namespace by "
            "reflector. The API behind it serves only reads -- the Claude and Codex "
            "subscription quotas and each provider's raw usage response -- and "
            "`aiquota-read`'s rule presents it only on GETs under /v1/."
        ),
        source=Source.secret_ref(
            name=AGENTPLANE_STAGING_BEARER.secret_key.secret.name, key=AGENTPLANE_STAGING_BEARER.secret_key.key
        ),
        targets=[_BEARER],
    )
    history = clickhouse.AIQUOTA_HISTORY_CREDENTIALS
    source = _copy_secret(
        scope,
        "aiquota-history-clickhouse",
        reader=reader,
        credentials_namespace=credentials_namespace,
        source_namespace=clickhouse.NAMESPACE,
        source=history,
        key=clickhouse.PASSWORD_KEY,
    )
    _credential(
        scope,
        history,
        namespace=namespace,
        credential=history,
        description="Typed AIQuota history ClickHouse reader; HTTP Basic password for aiquota_history_reader.",
        source=source,
        targets=[_BASIC_PASSWORD],
    )
    PolicySet(
        scope,
        f"egresspolicy-{AIQUOTA_READ_POLICY}",
        metadata=ApiObjectMetadata(name=AIQUOTA_READ_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    _rule(
                        credential,
                        "aiquota.allegedly.works",
                        method=PolicySetSpecForProviderRulesMethods.GET,
                        paths=["/v1/**"],
                    ),
                    # A second route over the cluster Service, beside the public one, because the public
                    # Gateway leg intermittently loses connections to this API's pod in the other region -- a
                    # flat-5.0 s `503 ... connection timeout`. Bursty, not a steady rate: 3 in its first 40
                    # reads today, none in the 180 after. Budget a couple of retries; trust no fixed rate.
                    # Two spelling traps, both re-verified 2026-10-09: the rule matches the host string
                    # exactly, so the short `aiquota-api.cli-proxy-api` is refused `no-rule`; and the bare
                    # FQDN dials port 80, which this backend's Cilium grant (8080 only) does not admit, so it
                    # blackholes into a client timeout rather than refusing. Spell it
                    # `aiquota-api.cli-proxy-api.svc.cluster.local:8080`.
                    _rule(
                        credential,
                        AIQUOTA_SERVICE.fqdn,
                        cluster_internal=True,
                        method=PolicySetSpecForProviderRulesMethods.GET,
                        paths=["/v1/quotas", "/v1/providers/*/raw"],
                    ),
                    # The database's readonly profile and per-table grants (clickhouse/installation.py) bound
                    # what this password reads: the typed history, never raw provider responses.
                    _rule(
                        history,
                        clickhouse.HTTP.fqdn,
                        cluster_internal=True,
                        method=PolicySetSpecForProviderRulesMethods.GET,
                        paths=["/"],
                    ),
                ]
            ),
            reference_policies=follow_git_credentials(credential, history),
        ),
    )


def _quest_scheduler_read(scope: Construct, *, namespace: str) -> None:
    # ESO mints this read-only bearer in platform-sessions; Reflector copies it into the
    # isolated credentials namespace. No Quest account session reaches the sandbox.
    _credential(
        scope,
        QUEST_SCHEDULER_READ_POLICY,
        namespace=namespace,
        credential=QUEST_SCHEDULER_READ_POLICY,
        description=(
            "Quest scheduling, account, and insurance lookup API. "
            "The upstream paths are exposed under https://platform-sessions.allegedly.works/proxy/quest-scheduler. "
            "The bearer is substituted only for the listed lookup paths."
        ),
        source=Source.secret_ref(name="platform-sessions-quest-scheduler-bearer", key="token"),
        targets=[_BEARER],
    )
    PolicySet(
        scope,
        "egresspolicy-quest-scheduler-read",
        metadata=ApiObjectMetadata(name=QUEST_SCHEDULER_READ_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    _rule(
                        QUEST_SCHEDULER_READ_POLICY,
                        "platform-sessions.allegedly.works",
                        method=PolicySetSpecForProviderRulesMethods.GET,
                        paths=[
                            "/proxy/quest-scheduler/guest/getReasons/*",
                            "/proxy/quest-scheduler/guest/getPscDetails/*",
                            "/proxy/quest-scheduler/api/getInsuranceProfile",
                            "/proxy/quest-scheduler/guest/getTokenBasicInfoAPI/*",
                            "/proxy/quest-scheduler/guest/getEncounterInfo/appointment",
                            "/proxy/quest-scheduler/guest/getEncounterInfo/demographics",
                            "/proxy/quest-scheduler/guest/getEncounterInfo/insurance",
                            "/proxy/quest-scheduler/guest/getEncounterInfo/secondaryInsurance",
                            "/proxy/quest-scheduler/guest/getPayorList/*",
                            "/proxy/quest-scheduler/guest/getAppointment/*",
                        ],
                    ),
                    # Quest uses POST for these lookups; their inputs and outputs can contain sensitive health data.
                    _rule(
                        QUEST_SCHEDULER_READ_POLICY,
                        "platform-sessions.allegedly.works",
                        method=PolicySetSpecForProviderRulesMethods.POST,
                        paths=[
                            "/proxy/quest-scheduler/guest/getPscsWithAvailability",
                            "/proxy/quest-scheduler/api/getOpenEorders",
                            "/proxy/quest-scheduler/api/getUserDemographics",
                            "/proxy/quest-scheduler/guest/examoneEligibility",
                            "/proxy/quest-scheduler/guest/verifyInsurance/V2",
                            "/proxy/quest-scheduler/guest/getPricing",
                        ],
                    ),
                ]
            ),
            reference_policies=follow_git_credentials(QUEST_SCHEDULER_READ_POLICY),
        ),
    )


def _thrive_read(scope: Construct, *, namespace: str) -> None:
    _credential(
        scope,
        THRIVE_READ_POLICY,
        namespace=namespace,
        credential=THRIVE_READ_POLICY,
        description="Read Thrive Market catalog, orders, account, cart, and autoship through Platform Sessions.",
        source=Source.secret_ref(name="platform-sessions-thrive-read-bearer", key="token"),
        targets=[_BEARER],
    )
    PolicySet(
        scope,
        "egresspolicy-thrive-read",
        metadata=ApiObjectMetadata(name=THRIVE_READ_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    _rule(
                        THRIVE_READ_POLICY,
                        "platform-sessions.allegedly.works",
                        method=PolicySetSpecForProviderRulesMethods.GET,
                        paths=[
                            "/proxy/thrive/products",
                            "/proxy/thrive/account/orders",
                            "/proxy/thrive/account",
                            "/proxy/thrive/carts",
                            "/proxy/thrive/autoship/items",
                            "/proxy/thrive/autoship/schedule/first",
                        ],
                    )
                ]
            ),
            reference_policies=follow_git_credentials(THRIVE_READ_POLICY),
        ),
    )


def _haku_mailbox(scope: Construct, *, reader: ServiceAccount, namespace: str, credentials_namespace: str) -> None:
    source = _copy_secret(
        scope,
        "haku-mail",
        reader=reader,
        credentials_namespace=credentials_namespace,
        source_namespace="flux-system",
        source=_HAKU_MAIL_TOKEN,
        key="jwt",
    )
    credential = "haku-mailbox"
    host = mailbox_endpoint.PUBLIC_HOSTNAME
    _present(
        scope,
        HAKU_MAILBOX_POLICY,
        namespace=namespace,
        credential=credential,
        description=(
            "The Authentik JWT of Haku's mailbox account (haku@allegedly.works on the Stalwart "
            "server, cluster/k8s/haku/mailbox), rotated by authentik-jwt-rotation and copied "
            "into this namespace by ESO. It reads and changes the contents of that one mailbox "
            "over JMAP; it cannot send mail or administer the server (haku/docs/security.md)."
        ),
        source=source,
        targets=[_BEARER],
        rules=[
            # JMAP only: the session document and the API, blob and event-source endpoints under
            # /jmap/. The same host serves Stalwart's management API, which stays unreachable.
            # JMAP's reads and writes share one POST endpoint, so no rule here can narrow it
            # to reads; the account itself is what bounds it.
            _rule(
                credential,
                host,
                method=PolicySetSpecForProviderRulesMethods.GET,
                paths=["/.well-known/jmap", "/jmap/**"],
            ),
            _rule(credential, host, method=PolicySetSpecForProviderRulesMethods.POST, paths=["/jmap/**"]),
        ],
    )


def _buildbuddy(scope: Construct, *, credentials_namespace: str) -> None:
    # The shared BuildBuddy API key lives in external-creds; this environment's ExternalSecret
    # copies it into the isolated namespace the shared egress credential reads.
    credential_external_secret(
        scope,
        namespace=credentials_namespace,
        target="buildbuddy-api-key",
        source="buildbuddy-api-key",
        key="api-key",
        store=external_creds.STORE_NAME,
    )


def _plaid_pgweb(scope: Construct, *, reader: ServiceAccount, namespace: str, credentials_namespace: str) -> None:
    source = _copy_secret(
        scope,
        "plaid-pgweb",
        reader=reader,
        credentials_namespace=credentials_namespace,
        source_namespace=plaid_pgweb.AUTH.secret.namespace,
        source=plaid_pgweb.AUTH.secret.name,
        key=plaid_pgweb.AUTH.key,
    )
    _credential(
        scope,
        PLAID_PGWEB_CREDENTIAL,
        namespace=namespace,
        credential=PLAID_PGWEB_CREDENTIAL,
        description=(
            f"The HTTP Basic password of pgweb's `{plaid_pgweb.AUTH_USER}` user "
            "(cluster/cdk8s/plaid_mcp/pgweb.py), minted in plaid-mcp and copied into this namespace by "
            "ESO. Send it as HTTP Basic under that username. pgweb runs SQL as `plaid_ro`, a Postgres "
            "role that can only SELECT from the Plaid mirror -- every linked account's balances, "
            "transactions and holdings -- and Agentplane's egress rules present the password only on "
            "pgweb's query API."
        ),
        source=source,
        targets=[_BASIC_PASSWORD],
    )


def _postgres_read(
    scope: Construct,
    *,
    env: Environment,
    reader: ServiceAccount,
    name: str,
    endpoint: ServiceRef,
    databases: Sequence[str],
    username: str,
    secret: str,
    server_ca: str,
    ca_copy: str,
    description: str,
) -> None:
    password = _copy_secret(
        scope,
        name,
        reader=reader,
        credentials_namespace=env.egress.credentials_namespace,
        source_namespace=endpoint.pods.namespace,
        source=secret,
        key="password",
        target=name,
    )
    # Trust-manager reads its bundle sources in cert-manager. Copy only the public CA certificate.
    ca_reader = ServiceAccount(
        scope,
        f"{ca_copy}-reader",
        metadata=ApiObjectMetadata(name=f"{ca_copy}-reader", namespace="cert-manager"),
        automount_token=False,
    )
    _copy_secret(
        scope,
        ca_copy.removeprefix("agentplane-"),
        reader=ca_reader,
        credentials_namespace="cert-manager",
        source_namespace=endpoint.pods.namespace,
        source=server_ca,
        key="ca.crt",
        target=ca_copy,
    )
    _present(
        scope,
        name,
        namespace=env.namespace,
        credential=name,
        description=description,
        source=password,
        targets=[
            EgressCredentialSpecForProviderTargets(
                method=EgressCredentialSpecForProviderTargetsMethod.POSTGRES_PASSWORD
            )
        ],
        rules=[
            PolicySetSpecForProviderRules(
                type=PolicySetSpecForProviderRulesType.POSTGRES,
                credential_ref=PolicySetSpecForProviderRulesCredentialRef(name=name),
                postgres=PolicySetSpecForProviderRulesPostgres(
                    host=endpoint.fqdn,
                    port=endpoint.port.number,
                    databases=databases,
                    username=username,
                    cluster_internal=True,
                ),
            )
        ],
    )
