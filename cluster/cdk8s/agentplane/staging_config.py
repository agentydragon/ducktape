"""Generates agentplane-staging's `app-config` ConfigMap's `config.yaml`
content -- agentplane/app/config.proto's `Settings`, mounted by the Deployment. See
model_catalog/catalog.py for the model-name scheme.
"""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path
from uuid import UUID

from google.protobuf.duration_pb2 import Duration
from pydantic import AnyHttpUrl

from agentplane.app import config_pb2, public_config_pb2
from agentplane.controlplane.environments.runtimeconfig import catalog_pb2
from agentplane.proto import session_pb2
from cluster.cdk8s import headlamp
from cluster.cdk8s.agentplane import gaffer_archive, kubernetes_account_ref, llm_route_sets
from cluster.cdk8s.agentplane.actions_staging_policies import (
    ALERTMANAGER_READS_POLICY,
    COINBASE_POLICY,
    COMMON_GITHUB_READ_SET,
    DUCKTAPE_PR_FAILED_JOBS_SET,
    GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET,
    GITHUB_DOWNLOADS_POLICY,
    GITHUB_IDENTITY_READS_SET,
    HAKU_SHARED_ACTION_SETS,
    HAKU_SHARED_CORE_POLICIES,
    HAKU_SHARED_GITHUB_POLICIES,
    OVH_BILLING_POLICY,
    SANDBOX_SELF_SET,
    SEAWEEDFS_STATUS_POLICY,
    SSH_READS_SET,
)
from cluster.cdk8s.agentplane.app_settings import (
    DUCKTAPE_PR_INSTRUCTIONS,
    PRESET_POD,
    environment_preset,
    environment_preset_named,
    langfuse_search,
    session_preset,
    settings,
)
from cluster.cdk8s.agentplane.egress import (
    BUILDBUDDY_POLICY,
    DEFAULT_POLICIES,
    GITHUB_ACTIONS_LOGS_POLICY,
    GITHUB_AGENTYDRAGON_AGENT_POLICY,
    GITHUB_CLONE_POLICY,
    PACKAGES_POLICY,
    PUBLIC_CODER_VISUALS_POLICY,
)
from cluster.cdk8s.agentplane.egress_staging_credentials import (
    AIQUOTA_READ_POLICY,
    FINANCE_AGENT_POLICY,
    GAFFER_CONTRIBUTE_POLICY,
    HEALTH_INSURANCE_READ_POLICY,
    PLAID_POSTGRES_READ_POLICY,
    POSTSCANMAIL_READ_POLICY,
)
from cluster.cdk8s.monitoring.grafana_instance import GRAFANA_BASE_URL, TEMPO_DATASOURCE_UID
from model_catalog.catalog import BASALT_MUSE, GPT6_LUNA_RESPONSES
from util.urls import HttpEndpointUrl

_SESSION_PRESET_FINANCE_AGENT_CODEX = "finance-agent-codex"
_SESSION_PRESET_HAKU_CODEX = "haku-codex"
# The Environment preset whose new Volumes go on SSD.
SSD_PRESET = "public-coder-ducktape-ssd"
_HAKU_SESSION_SETUP = Path(__file__).with_name("haku_session_setup.sh").read_text(encoding="utf-8")
_DUCKTAPE_SESSION_SETUP = Path(__file__).with_name("ducktape_session_setup.sh").read_text(encoding="utf-8")
_FINANCE_AGENT_INSTRUCTIONS = "\n\n".join(
    [
        Path(__file__).with_name("finance_agent_instructions.md").read_text(encoding="utf-8").strip(),
        DUCKTAPE_PR_INSTRUCTIONS,
    ]
)
_FINANCE_AGENT_SESSION_SETUP = Path(__file__).with_name("finance_agent_session_setup.sh").read_text(encoding="utf-8")


@dataclass(frozen=True)
class PresetIdentity:
    """An Identity a group of launch presets acts as, and the PolicySets its binding names."""

    name: str
    # PolicyService's UID for the Identity, read from staging: the record's own UID that grants pin. Re-creating the
    # Identity gives it a new UID, which this must then be changed to.
    uid: UUID
    description: str
    policy_sets: list[str]

    @property
    def send_to(self) -> str:
        """The PolicySet that lets its holder send inbox messages to this Identity's Sessions."""
        return f"send-to-{self.name}"


_PUBLIC_CODER_IDENTITY = "public-coder"
_HAKU_IDENTITY = "haku"
_FINANCE_AGENT_IDENTITY = "finance-agent"


def preset_identities(namespace: str) -> list[PresetIdentity]:
    """One Identity per group of launch presets, so a group's Sessions send each other inbox messages without a grant.

    Every binding starts with the defaults, so it shows all a launch grants: the baseline sets and the shared
    diagnostics account (operator, 2026-11-12).
    """
    defaults = [
        *DEFAULT_POLICIES,
        kubernetes_account_ref.shared_diagnostics(namespace).credential_name,
        ALERTMANAGER_READS_POLICY,
    ]

    def identity(name: str, uid: UUID, description: str, policy_sets: list[str]) -> PresetIdentity:
        return PresetIdentity(
            name=name, uid=uid, description=description, policy_sets=list(dict.fromkeys([*defaults, *policy_sets]))
        )

    return [
        identity(
            _PUBLIC_CODER_IDENTITY,
            UUID("a1e481d9-9c78-4a1d-a4f9-a095c8b5eb50"),
            "Agents launched from the public-coder presets.",
            [
                PACKAGES_POLICY,
                GITHUB_AGENTYDRAGON_AGENT_POLICY,
                GITHUB_CLONE_POLICY,
                GITHUB_ACTIONS_LOGS_POLICY,
                BUILDBUDDY_POLICY,
                PUBLIC_CODER_VISUALS_POLICY,
                GAFFER_CONTRIBUTE_POLICY,
                COMMON_GITHUB_READ_SET,
                GITHUB_IDENTITY_READS_SET,
                SSH_READS_SET,
                gaffer_archive.NAME,
                # The reviewed egress and Action sets, including the write-capable agentydragon-agent GitHub token
                # (operator, 2026-10-24).
                SANDBOX_SELF_SET,
                # Every LLM route set (operator, 2026-12-29: "my public coder preset can have all of those allowed").
                *llm_route_sets.account_route_sets(),
                llm_route_sets.HAIKU_CANARY,
                SEAWEEDFS_STATUS_POLICY,
                kubernetes_account_ref.account(namespace, "public-coder").credential_name,
                DUCKTAPE_PR_FAILED_JOBS_SET,
            ],
        ),
        # The haku and finance-agent Identities name staging's own credentials (haku: haku-gitlab, haku-mailbox;
        # finance-agent: finance-agent-agentplane). haku-agent, the Identity Haku's own ServiceAccount acts as, stays
        # separate: it does not rerun failed ducktape CI jobs.
        identity(
            _HAKU_IDENTITY,
            UUID("c2c9d940-d231-4f35-b7ca-f0e5805cd5a8"),
            "Agents launched from the haku preset.",
            [
                *HAKU_SHARED_CORE_POLICIES,
                POSTSCANMAIL_READ_POLICY,
                GITHUB_DOWNLOADS_POLICY,
                *HAKU_SHARED_GITHUB_POLICIES,
                *HAKU_SHARED_ACTION_SETS,
                # Operator, 2026-12-30: "Haku should get local and anthropic routes".
                llm_route_sets.LOCAL,
                llm_route_sets.ANTHROPIC,
                DUCKTAPE_PR_FAILED_JOBS_SET,
                SEAWEEDFS_STATUS_POLICY,
                COINBASE_POLICY,
                OVH_BILLING_POLICY,
                kubernetes_account_ref.account(namespace, "haku").credential_name,
            ],
        ),
        identity(
            _FINANCE_AGENT_IDENTITY,
            UUID("20d365b2-aeff-46d4-8084-5557be9afb21"),
            "Agents launched from the finance-agent preset.",
            [
                PACKAGES_POLICY,
                AIQUOTA_READ_POLICY,
                FINANCE_AGENT_POLICY,
                HEALTH_INSURANCE_READ_POLICY,
                PLAID_POSTGRES_READ_POLICY,
                GITHUB_AGENTYDRAGON_AGENT_POLICY,
                GITHUB_CLONE_POLICY,
                GITHUB_ACTIONS_LOGS_POLICY,
                BUILDBUDDY_POLICY,
                # Same GitHub read sets as public-coder: finance-agent forks/pushes/PRs ducktape through the same
                # agentydragon-agent account. Gaffer branch and PR creation are the only additional auto-approved
                # writes for this Identity; pushes and other changes remain gated.
                COMMON_GITHUB_READ_SET,
                GITHUB_IDENTITY_READS_SET,
                SSH_READS_SET,
                GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET,
                # Operator, 2026-12-30: "Finance agent should get all routes".
                *llm_route_sets.account_route_sets(),
                SEAWEEDFS_STATUS_POLICY,
                COINBASE_POLICY,
                OVH_BILLING_POLICY,
                kubernetes_account_ref.account(namespace, "finance-agent").credential_name,
                DUCKTAPE_PR_FAILED_JOBS_SET,
            ],
        ),
    ]


def config(
    *,
    namespace: str,
    action_federation: config_pb2.ActionFederation,
    connection_service_url: HttpEndpointUrl,
    runtime: catalog_pb2.Catalog,
    app_origin: str,
    oidc_issuer: str,
) -> config_pb2.Settings:
    cfg = settings(
        namespace=namespace,
        runtime_catalog=runtime,
        session_preset_codex_model=GPT6_LUNA_RESPONSES,
        action_federation=action_federation,
        connection_service_url=connection_service_url,
        app_origin=app_origin,
        oidc_issuer=oidc_issuer,
        public_coder_identity=_PUBLIC_CODER_IDENTITY,
        thread_service_enabled=True,
        frontend_config=public_config_pb2.FrontendConfig(
            authored_threads=True,
            trace_search=public_config_pb2.TraceSearch(
                grafana_base_url=str(AnyHttpUrl(GRAFANA_BASE_URL)),
                tempo_datasource_uid=TEMPO_DATASOURCE_UID,
                deployment_environment=namespace,
            ),
            langfuse_search=langfuse_search(
                base_url=AnyHttpUrl("https://langfuse.allegedly.works"),
                project_id="langfuse-litellm-project",
                identity_key="attributes.litellm.metadata.spend_logs_metadata.agentplane.identity",
                identity_uid_key="attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid",
            ),
            headlamp=public_config_pb2.Headlamp(
                base_url=str(AnyHttpUrl(headlamp.BASE_URL)), cluster_name=headlamp.CLUSTER_NAME
            ),
        ),
    )
    # Preset order here is the launch form's order.
    #
    # Haku uses Basalt Muse through central Chat Completions.
    # TODO(#9121): consider switching Haku back to a Claude default after validating the
    # Antigravity routes and their quotas in Agentplane. Existing Haku Sessions retain
    # their existing harness; this preset affects new Sessions only.
    cfg.session_presets[_SESSION_PRESET_HAKU_CODEX].CopyFrom(
        session_preset(
            title="Haku",
            harness=session_pb2.HARNESS_CENTRAL_SAMPLER,
            model=BASALT_MUSE.id,
            cwd="/state/workspaces/{session_id}/haku-state",
            reasoning_effort="high",
            # Keep Haku's identity and run-procedure pointer aligned with its other runtimes.
            # Add the hosted Session's repository layout and durability rule.
            instructions=(
                "You are Haku, the operator's tireless background executive "
                "assistant. Your current directory is your haku-state checkout: "
                "your durable home for memory, notes, and other agent state. The "
                "ducktape checkout is at ../ducktape. Make changes in the checkout "
                "of the repository that owns them; never copy another repository "
                "into haku-state. Commit and push every persistent change to the "
                "owning repository's upstream or authorized fork as you go. A new "
                "Session starts from fresh checkouts. Git auth is already in place. "
                "For finance-agent, use GitLab even if older notes point to Forgejo. Clone "
                "https://oauth2:agentplane-credential-finance-agent-haku@gitlab.allegedly.works/agentydragon/finance-agent.git "
                "beside haku-state when needed. "
                "For your GitLab account, glab is configured; before scripts that need "
                "HAKU_GITLAB_USERNAME and HAKU_GITLAB_TOKEN, source ~/.config/haku/gitlab.env. "
                "haku-state also holds who "
                "you are: read AGENTS.md, SOUL.md and MEMORY.md at its root, then "
                "your run procedure at memory/procedures/run.md. Read those, then "
                "execute the run procedure end to end."
            ),
            # The haku-gitlab egress policy substitutes the inert password placeholder in the
            # setup script with haku-agent's GitLab token.
            setup_script=_HAKU_SESSION_SETUP,
        )
    )
    cfg.environment_preset_list.append(
        environment_preset(
            name="haku",
            kubernetes_pod=PRESET_POD,
            existing_identity=_HAKU_IDENTITY,
            session_preset=_SESSION_PRESET_HAKU_CODEX,
            # Each new Session gets its own haku-state and ducktape checkout.
        )
    )
    cfg.session_presets[_SESSION_PRESET_FINANCE_AGENT_CODEX].CopyFrom(
        session_preset(
            title="Finance agent / Codex",
            harness=session_pb2.HARNESS_CODEX,
            model=GPT6_LUNA_RESPONSES.id,
            cwd="/state/workspaces/{session_id}/finance-agent",
            reasoning_effort="medium",
            instructions=_FINANCE_AGENT_INSTRUCTIONS,
            # The egress policy substitutes the inert GitLab password placeholder in this script.
            setup_script=_FINANCE_AGENT_SESSION_SETUP,
        )
    )
    cfg.environment_preset_list.append(
        environment_preset(
            name="finance-agent",
            kubernetes_pod=PRESET_POD,
            existing_identity=_FINANCE_AGENT_IDENTITY,
            session_preset=_SESSION_PRESET_FINANCE_AGENT_CODEX,
        )
    )
    public_coder = environment_preset_named(cfg, "public-coder")
    ducktape_session = cfg.session_presets["public-coder-ducktape-codex"]
    ducktape_session.CopyFrom(cfg.session_presets[public_coder.session_preset])
    ducktape_session.title = "Public coder / ducktape / Codex"
    ducktape_session.setup_script = _DUCKTAPE_SESSION_SETUP
    ducktape_session.instructions += (
        "\n\n" + Path(__file__).with_name("ducktape_container_instructions.md").read_text().strip()
    )
    ducktape_preset = cfg.environment_preset_list.add()
    ducktape_preset.CopyFrom(public_coder)
    ducktape_preset.name = "public-coder-ducktape"
    ducktape_preset.session_preset = "public-coder-ducktape-codex"
    ssd_preset = cfg.environment_preset_list.add()
    ssd_preset.CopyFrom(ducktape_preset)
    ssd_preset.name = SSD_PRESET
    threads = cfg.environment_preset_list.add()
    threads.CopyFrom(ducktape_preset)
    threads.name = "public-coder-threads"
    threads.session_preset = "public-coder-threads"
    messenger = cfg.session_presets[threads.session_preset]
    messenger.CopyFrom(ducktape_session)
    messenger.title = "Public coder / Threads / Central sampler"
    messenger.harness = session_pb2.HARNESS_CENTRAL_SAMPLER
    messenger.instructions += "\n\n" + Path(__file__).with_name("threads_instructions.md").read_text().strip()
    # A new staging Environment suspends after 15 idle minutes and wakes for a message (operator, 2026-10-24).
    cfg.new_environment_defaults.CopyFrom(
        public_config_pb2.NewEnvironmentDefaults(wake_on_send=True, idle_suspend_after=Duration(seconds=15 * 60))
    )
    return cfg
