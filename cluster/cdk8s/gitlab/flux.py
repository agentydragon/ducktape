"""Deployment order for the GitLab production instance and its delivery integrations."""

from cdk8s import App, Chart
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy
from pydantic import BaseModel
from python.runfiles import Runfiles

from cluster.cdk8s import opentofu
from cluster.cdk8s.cnpg.health import database_health
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.manifest_roots import GENERATED_ROOT

GITOPS_NAME = "gitlab-gitops"
GITOPS_DIR = f"{GENERATED_ROOT}/gitlab/gitops"
KUBERNETES_IDENTITY = "opentofu-gitlab"
INTEGRATIONS_NAME = "gitlab-integrations"
INTEGRATIONS_DIR = f"{GENERATED_ROOT}/gitlab/integrations"


class SshKey(BaseModel):
    key: str


class Variables(BaseModel):
    human_ssh_keys: dict[str, SshKey]


def gitops_chart(app: App) -> Chart:
    chart = Chart(app, GITOPS_NAME, disable_resource_name_hashes=True)
    runfiles_root = Runfiles.CreateOrRaise().root()
    variables = Variables(
        human_ssh_keys={
            host: SshKey(key=(runfiles_root / f"ducktape/ssh_keys/{host}-forgejo.pub").read_text().strip())
            for host in ("atlas", "iguana", "rugged", "wyrm2")
        }
    )
    identity = opentofu.kubernetes_service_account(chart, KUBERNETES_IDENTITY)
    for access_id, namespace, reads, writes in (
        (
            "gitlab-secrets",
            "gitlab",
            ("gitlab-bootstrap-token", "gitlab-oidc"),
            (
                "cpap-data-gitlab-claude",
                "cpap-data-gitlab-haku",
                "cpap-data-gitlab-reader",
                "cpap-data-gitlab-writer",
                "finance-agent-agentplane",
                "finance-agent-flux",
                "finance-agent-haku",
                "gitlab-proof",
                "haku-gitlab",
                "haku-gitlab-runner",
                # CLEANUP(added 2026-12-12): drop haku-state-gitlab-{agentplane,runtime} once
                #   the gitlab Workspace apply has destroyed them (gone from its state).
                "haku-state-gitlab-agentplane",
                "haku-state-gitlab-claude",
                "haku-state-gitlab-flux-read",
                "haku-state-gitlab-flux-write",
                "haku-state-gitlab-runtime",
                "ledger-gitlab-claude",
                "ledger-gitlab-haku",
                "thrive-scrape-gitlab-writer",
                "thrive-scrape-gitlab-claude",
                "thrive-scrape-gitlab-haku",
            ),
        ),
        (
            "flux-secrets",
            "flux-system",
            (),
            (
                "finance-agent-gitlab-webhook",
                "gitlab-git",
                "gitlab-registry",
                "gitlab-webhook",
                "haku-state-gitlab-webhook",
            ),
        ),
        ("demo-secrets", "gitlab-demo", (), ("gitlab-registry",)),
        ("runner-secrets", "gitlab-ci", (), ("gitlab-runner",)),
    ):
        opentofu.secret_access(chart, access_id, identity=identity, namespace=namespace, read=reads, write=writes)
    opentofu.gitops_workspace(
        chart,
        "workspace",
        name="gitlab",
        provider_config_name="crossplane-gitlab",
        # A new named workspace initializes PG state before the provider runs tofu state list.
        external_name="gitlab",
        management_policies=["Observe", "Create", "Update"],
        kubernetes_identity=KUBERNETES_IDENTITY,
        variables=variables,
    )
    return chart


def dependencies(
    chart: Chart,
    directory: RenderedDirectory,
    external_secrets: Kustomization,
    cnpg: Kustomization,
    seaweedfs: Kustomization,
    valkey: Kustomization,
    piraeus: Kustomization,
) -> Kustomization:
    return flux_kustomization(
        chart,
        "gitlab-dependencies",
        directory,
        timeout="20m",
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        depends_on=flux_kustomization_depends_on_many(external_secrets, cnpg, seaweedfs, valkey, piraeus),
        health_check_exprs=[database_health()],
    )


def app(
    chart: Chart, directory: RenderedDirectory, dependencies: Kustomization, authentik: Kustomization
) -> Kustomization:
    return flux_kustomization(
        chart,
        "gitlab",
        directory,
        timeout="30m",
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        depends_on=flux_kustomization_depends_on_many(dependencies, authentik),
    )


def gitops(
    chart: Chart, directory: RenderedDirectory, bootstrap: Kustomization, crossplane_opentofu: Kustomization
) -> Kustomization:
    return flux_kustomization(
        chart,
        GITOPS_NAME,
        directory,
        timeout="15m",
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        depends_on=flux_kustomization_depends_on_many(bootstrap, crossplane_opentofu),
        health_check_exprs=[opentofu.WORKSPACE_HEALTH_CHECK_EXPR],
    )
