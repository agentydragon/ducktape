"""Crossplane OpenTofu Workspaces for the active Forgejo Terraform roots."""

from __future__ import annotations

from cdk8s import App, Chart

from cluster.cdk8s import opentofu
from cluster.cdk8s.manifest_roots import GENERATED_ROOT


def _kustomization_name(module_name: str) -> str:
    return f"crossplane-{module_name}"


HAKU_STATE_NAME = _kustomization_name("haku-state")
BUDGET_LEDGER_NAME = _kustomization_name("budget-ledger")
CPAP_DATA_NAME = _kustomization_name("cpap-data")
FINANCE_AGENT_NAME = _kustomization_name("finance-agent")
AGENTYDRAGON_REPOS_NAME = _kustomization_name("forgejo-agentydragon-repos")


def output_dir(module_name: str) -> str:
    # The forgejo-gitops ArtifactGenerator copies this parent recursively; child
    # Kustomizations consume their own paths from the shared artifact.
    return f"{GENERATED_ROOT}/forgejo/gitops/{_kustomization_name(module_name)}"


HAKU_STATE_IDENTITY = "opentofu-haku-state"
BUDGET_LEDGER_IDENTITY = "opentofu-budget-ledger"
CPAP_DATA_IDENTITY = "opentofu-cpap-data"
FINANCE_AGENT_IDENTITY = "opentofu-finance-agent"
AGENTYDRAGON_REPOS_IDENTITY = "opentofu-forgejo-agentydragon-repos"


def haku_state_chart(app: App) -> Chart:
    return opentofu.gitops_workspace_chart(
        app,
        module_name="haku-state",
        identity_name=HAKU_STATE_IDENTITY,
        secret_accesses=(
            (
                "haku-state-forgejo-secrets",
                "forgejo",
                ("forgejo-admin-password",),
                (
                    "haku-forgejo-git",
                    # CLEANUP(added 2026-12-12): drop once the haku-state Workspace apply has
                    #   destroyed forgejo-token-mint-haku (gone from its state).
                    "forgejo-token-mint-haku",
                    "haku-forgejo-registry-pull",
                    # CLEANUP(added 2026-12-12): Remove once an apply of tf/gitops/haku-state has
                    #   deleted this retired Forgejo runner Secret.
                    "haku-ci-runner-token",
                    "forgejo-webhook-token",
                ),
            ),
        ),
    )


def budget_ledger_chart(app: App) -> Chart:
    return opentofu.gitops_workspace_chart(
        app,
        module_name="budget-ledger",
        identity_name=BUDGET_LEDGER_IDENTITY,
        secret_accesses=(("budget-ledger-forgejo-secrets", "forgejo", ("forgejo-admin-password",), ()),),
    )


def cpap_data_chart(app: App) -> Chart:
    return opentofu.gitops_workspace_chart(
        app,
        module_name="cpap-data",
        identity_name=CPAP_DATA_IDENTITY,
        secret_accesses=(("cpap-data-forgejo-secrets", "forgejo", ("forgejo-admin-password",), ()),),
    )


def finance_agent_chart(app: App) -> Chart:
    return opentofu.gitops_workspace_chart(
        app,
        module_name="finance-agent",
        identity_name=FINANCE_AGENT_IDENTITY,
        secret_accesses=(("finance-agent-forgejo-secrets", "forgejo", ("forgejo-admin-password",), ()),),
    )


def agentydragon_repos_chart(app: App) -> Chart:
    return opentofu.gitops_workspace_chart(
        app,
        module_name="forgejo-agentydragon-repos",
        identity_name=AGENTYDRAGON_REPOS_IDENTITY,
        # This root's state predates its current module name. Keep its historical schema.
        schema="forgejo_codex",
        secret_accesses=(("forgejo-agentydragon-repos-forgejo-secrets", "forgejo", ("forgejo-admin-password",), ()),),
    )
