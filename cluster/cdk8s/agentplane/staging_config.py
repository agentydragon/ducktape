"""Generates agentplane-staging's `app-config` ConfigMap's `config.yaml`
content -- agentplane/app/config.proto's `Settings`, mounted by the Deployment. See
model_catalog/catalog.py for the model-name scheme.
"""

from __future__ import annotations

from pathlib import Path

from google.protobuf.duration_pb2 import Duration
from pydantic import AnyHttpUrl

from agentplane.app import config_pb2, public_config_pb2
from agentplane.proto import session_pb2
from agentplane.sandboxes.runtimeconfig import catalog_pb2
from cluster.cdk8s import agent_access_profiles, headlamp
from cluster.cdk8s.agentplane import gaffer_archive, kubernetes_account_ref
from cluster.cdk8s.agentplane.actions_staging_policies import (
    ASSIGNABLE_EGRESS_RULES,
    COMMON_GITHUB_READ_SET,
    DUCKTAPE_PR_FAILED_JOBS_SET,
    GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET,
    GITHUB_IDENTITY_READS_SET,
    HAKU_SHARED_ACTION_SETS,
    HAKU_SHARED_CORE_POLICIES,
    HAKU_SHARED_GITHUB_POLICIES,
    SANDBOX_SELF_SET,
    SSH_READS_SET,
)
from cluster.cdk8s.agentplane.app_settings import (
    DUCKTAPE_PR_INSTRUCTIONS,
    langfuse_search,
    sandbox_preset,
    sandbox_preset_named,
    settings,
    thread_preset,
)
from cluster.cdk8s.agentplane.egress import (
    BUILDBUDDY_POLICY,
    DEFAULT_POLICIES,
    GITHUB_ACTIONS_LOGS_POLICY,
    GITHUB_AGENTYDRAGON_AGENT_POLICY,
    GITHUB_CLONE_POLICY,
    PACKAGES_POLICY,
)
from cluster.cdk8s.agentplane.egress_staging_credentials import (
    AIQUOTA_READ_POLICY,
    FINANCE_AGENT_POLICY,
    GAFFER_CONTRIBUTE_POLICY,
    HEALTH_INSURANCE_READ_POLICY,
    PLAID_POSTGRES_READ_POLICY,
    POSTSCANMAIL_READ_POLICY,
)
from cluster.cdk8s.agentplane.model_selections import HAKU_MODEL_ROUTE, HAKU_REASONING_EFFORT
from cluster.cdk8s.monitoring.grafana_instance import GRAFANA_BASE_URL, TEMPO_DATASOURCE_UID
from model_catalog.catalog import GPT6_LUNA_RESPONSES
from util.urls import HttpEndpointUrl

_THREAD_PRESET_FINANCE_AGENT_CODEX = "finance-agent-codex"
_THREAD_PRESET_HAKU_CODEX = "haku-codex"
_HAKU_THREAD_SETUP = Path(__file__).with_name("haku_thread_setup.sh").read_text(encoding="utf-8")
_DUCKTAPE_THREAD_SETUP = Path(__file__).with_name("ducktape_thread_setup.sh").read_text(encoding="utf-8")
_FINANCE_AGENT_INSTRUCTIONS = "\n\n".join(
    [
        Path(__file__).with_name("finance_agent_instructions.md").read_text(encoding="utf-8").strip(),
        DUCKTAPE_PR_INSTRUCTIONS,
    ]
)
_FINANCE_AGENT_THREAD_SETUP = Path(__file__).with_name("finance_agent_thread_setup.sh").read_text(encoding="utf-8")

# Inbox groups and the presets that launch into them (operator, 2026-10-21 07:51 UTC). A group's Sandboxes carry
# its inbox tag and hold its `send_to` PolicySet, so they may message one another.
INBOX_GROUPS = {
    "public-coder": ("public-coder", "public-coder-ducktape", "public-coder-ducktape-ssd", "public-coder-threads"),
    "haku": ("haku",),
    "finance-agent": ("finance-agent",),
}


def send_to(group: str) -> str:
    """The PolicySet that lets its holder message every Sandbox tagged `group`."""
    return f"send-to-{group}"


def _launch_sets(preset: str, *, namespace: str) -> list[str]:
    """Identity-supported egress sets for a preset, plus its own Kubernetes account use set."""
    sets = agent_access_profiles.PRESET_ROLE_SETS[preset]
    return [
        *(name for name in sets if name in ASSIGNABLE_EGRESS_RULES),
        kubernetes_account_ref.account(namespace, preset).credential_name,
    ]


def config(
    *,
    namespace: str,
    sandbox_template: str,
    ssd_sandbox_template: str,
    firecracker_template: str,
    action_federation: config_pb2.ActionFederation,
    connection_service_url: HttpEndpointUrl,
    runtime: catalog_pb2.Catalog,
    app_origin: str,
    oidc_issuer: str,
    electric_url: HttpEndpointUrl,
) -> config_pb2.Settings:
    cfg = settings(
        namespace=namespace,
        sandbox_template=sandbox_template,
        runtime_catalog=runtime,
        thread_preset_codex_model=GPT6_LUNA_RESPONSES,
        action_federation=action_federation,
        connection_service_url=connection_service_url,
        app_origin=app_origin,
        oidc_issuer=oidc_issuer,
        electric_url=electric_url,
        public_coder_policy_sets=[
            GAFFER_CONTRIBUTE_POLICY,
            COMMON_GITHUB_READ_SET,
            GITHUB_IDENTITY_READS_SET,
            SSH_READS_SET,
            gaffer_archive.NAME,
            # This preset explicitly grants its Sandbox Identity the reviewed egress and Action sets,
            # including the write-capable agentydragon-agent GitHub token (operator, 2026-10-24).
            SANDBOX_SELF_SET,
            *_launch_sets("public-coder", namespace=namespace),
        ],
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
    # The "haku" and "finance-agent" launch presets name staging's own credentials (haku:
    # haku-gitlab, haku-mailbox; finance-agent: finance-agent-agentplane). Preset order here is the launch form's order.
    #
    # Haku follows the selected Wyrm2 backend. TabbyAPI retains its stock EXL3 route and
    # Basalt uses Qwen4 NVFP4 through central Chat Completions.
    # TODO(#9121): consider switching Haku back to a Claude default after validating the
    # Antigravity routes and their quotas in Agentplane. Existing Haku Threads retain
    # their existing harness; this preset affects new sessions only.
    cfg.thread_presets[_THREAD_PRESET_HAKU_CODEX].CopyFrom(
        thread_preset(
            title="Haku",
            harness=session_pb2.HARNESS_CENTRAL_SAMPLER,
            model=HAKU_MODEL_ROUTE.id,
            cwd="/state/workspaces/{session_id}/haku-state",
            reasoning_effort=HAKU_REASONING_EFFORT,
            # Keep Haku's identity and run-procedure pointer aligned with its other runtimes.
            # Add the hosted Thread's repository layout and durability rule.
            instructions=(
                "You are Haku, the operator's tireless background executive "
                "assistant. Your current directory is your haku-state checkout: "
                "your durable home for memory, notes, and other agent state. The "
                "ducktape checkout is at ../ducktape. Make changes in the checkout "
                "of the repository that owns them; never copy another repository "
                "into haku-state. Commit and push every persistent change to the "
                "owning repository's upstream or authorized fork as you go. A new "
                "Thread starts from fresh checkouts. Git auth is already in place. "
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
            setup_script=_HAKU_THREAD_SETUP,
        )
    )
    cfg.sandbox_preset_list.append(
        sandbox_preset(
            name="haku",
            title="Haku",
            template=sandbox_template,
            # These policies are what a *launch* is granted, independent of which
            # Identity launches it.
            policy_sets=[
                *HAKU_SHARED_CORE_POLICIES,
                POSTSCANMAIL_READ_POLICY,
                *HAKU_SHARED_GITHUB_POLICIES,
                *HAKU_SHARED_ACTION_SETS,
                # Only the launched Sandbox gets to rerun failed ducktape CI jobs.
                DUCKTAPE_PR_FAILED_JOBS_SET,
                *_launch_sets("haku", namespace=namespace),
            ],
            thread_preset=_THREAD_PRESET_HAKU_CODEX,
            # Each new Thread gets its own haku-state and ducktape checkout.
        )
    )
    cfg.thread_presets[_THREAD_PRESET_FINANCE_AGENT_CODEX].CopyFrom(
        thread_preset(
            title="Finance agent / Codex",
            harness=session_pb2.HARNESS_CODEX,
            model=GPT6_LUNA_RESPONSES.id,
            cwd="/state/workspaces/{session_id}/finance-agent",
            reasoning_effort="medium",
            instructions=_FINANCE_AGENT_INSTRUCTIONS,
            # The egress policy substitutes the inert GitLab password placeholder in this script.
            setup_script=_FINANCE_AGENT_THREAD_SETUP,
        )
    )
    cfg.sandbox_preset_list.append(
        sandbox_preset(
            name="finance-agent",
            title="Finance agent",
            template=sandbox_template,
            policy_sets=[
                PACKAGES_POLICY,
                AIQUOTA_READ_POLICY,
                FINANCE_AGENT_POLICY,
                HEALTH_INSURANCE_READ_POLICY,
                PLAID_POSTGRES_READ_POLICY,
                GITHUB_AGENTYDRAGON_AGENT_POLICY,
                GITHUB_CLONE_POLICY,
                GITHUB_ACTIONS_LOGS_POLICY,
                BUILDBUDDY_POLICY,
                # Same GitHub read sets as public-coder: finance-agent forks/pushes/PRs ducktape
                # through the same agentydragon-agent account. Gaffer branch and PR creation are the only
                # additional auto-approved writes for this preset; pushes and other changes remain gated.
                COMMON_GITHUB_READ_SET,
                GITHUB_IDENTITY_READS_SET,
                SSH_READS_SET,
                GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET,
                *_launch_sets("finance-agent", namespace=namespace),
            ],
            thread_preset=_THREAD_PRESET_FINANCE_AGENT_CODEX,
        )
    )
    for preset in ("public-coder", "finance-agent"):
        sandbox_preset_named(cfg, preset).policy_sets.append(DUCKTAPE_PR_FAILED_JOBS_SET)
    public_coder = sandbox_preset_named(cfg, "public-coder")
    thread = cfg.thread_presets["public-coder-ducktape-codex"]
    thread.CopyFrom(cfg.thread_presets[public_coder.thread_preset])
    thread.title = "Public coder / ducktape / Codex"
    thread.setup_script = _DUCKTAPE_THREAD_SETUP
    thread.instructions += "\n\n" + Path(__file__).with_name("ducktape_container_instructions.md").read_text().strip()
    sandbox = cfg.sandbox_preset_list.add()
    sandbox.CopyFrom(public_coder)
    sandbox.name = "public-coder-ducktape"
    sandbox.title = "Public coder / ducktape"
    sandbox.thread_preset = "public-coder-ducktape-codex"
    ssd_sandbox = cfg.sandbox_preset_list.add()
    ssd_sandbox.CopyFrom(sandbox)
    ssd_sandbox.name = "public-coder-ducktape-ssd"
    ssd_sandbox.title = "Public coder / ducktape / SSD"
    ssd_sandbox.template = ssd_sandbox_template
    threads = cfg.sandbox_preset_list.add()
    threads.CopyFrom(public_coder)
    threads.name = "public-coder-threads"
    threads.title = "Public coder / Threads"
    threads.thread_preset = "public-coder-threads"
    messenger = cfg.thread_presets[threads.thread_preset]
    messenger.CopyFrom(cfg.thread_presets[public_coder.thread_preset])
    messenger.title = "Public coder / Threads / Central sampler"
    messenger.harness = session_pb2.HARNESS_CENTRAL_SAMPLER
    messenger.instructions += "\n\n" + Path(__file__).with_name("threads_instructions.md").read_text().strip()
    for group, presets in INBOX_GROUPS.items():
        for name in presets:
            inbox_preset = sandbox_preset_named(cfg, name)
            inbox_preset.inbox_tags[:] = [group]
            inbox_preset.policy_sets.append(send_to(group))
    cfg.thread_presets["firecracker-codex"].CopyFrom(
        thread_preset(
            title="Firecracker / Codex",
            harness=session_pb2.HARNESS_CODEX,
            model=GPT6_LUNA_RESPONSES.id,
            reasoning_effort="medium",
        )
    )
    cfg.sandbox_preset_list.append(
        sandbox_preset(
            name="firecracker", title="Firecracker", template=firecracker_template, thread_preset="firecracker-codex"
        )
    )
    # Every preset grants the defaults itself, so a preset shows all a launch of it grants: the
    # baseline sets and the shared diagnostics account (operator, 2026-11-12).
    defaults = [*DEFAULT_POLICIES, kubernetes_account_ref.shared_diagnostics(namespace).credential_name]
    for launch in cfg.sandbox_preset_list:
        launch.policy_sets[:] = list(dict.fromkeys([*defaults, *launch.policy_sets]))
    # A new staging Sandbox suspends after 15 idle minutes and wakes for a message (operator, 2026-10-24).
    cfg.new_sandbox_defaults.CopyFrom(
        public_config_pb2.NewSandboxDefaults(wake_on_send=True, idle_suspend_after=Duration(seconds=15 * 60))
    )
    return cfg
