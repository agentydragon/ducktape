"""Crossplane OpenTofu Workspaces for the active Forgejo Terraform roots."""

from __future__ import annotations

from cdk8s import App, Chart

from cluster.cdk8s import opentofu
from cluster.cdk8s.manifest_roots import GENERATED_ROOT


def _kustomization_name(module_name: str) -> str:
    return f"crossplane-{module_name}"


HAKU_STATE_NAME = _kustomization_name("haku-state")


def output_dir(module_name: str) -> str:
    # The forgejo-gitops ArtifactGenerator copies this parent recursively; child
    # Kustomizations consume their own paths from the shared artifact.
    return f"{GENERATED_ROOT}/forgejo/gitops/{_kustomization_name(module_name)}"


HAKU_STATE_IDENTITY = "opentofu-haku-state"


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
                ("haku-forgejo-git", "haku-forgejo-registry-pull", "forgejo-webhook-token"),
            ),
        ),
    )
