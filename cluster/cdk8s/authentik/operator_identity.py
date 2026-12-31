"""Apply the Authentik operator Identity after the staging provider is available."""

from cdk8s import App, Chart
from pydantic import BaseModel

from cluster.cdk8s import opentofu
from cluster.cdk8s.authentik import sso_providers
from cluster.cdk8s.flux import Kustomization, RenderedDirectory
from cluster.cdk8s.manifest_roots import GENERATED_ROOT

NAME = "agentplane-operator-identity"
WORKSPACE_NAME = f"crossplane-{NAME}"
OUTPUT_DIR = f"{GENERATED_ROOT}/authentik/tf/{WORKSPACE_NAME}"


class IdentityVariables(BaseModel):
    identity_name: str
    identity_namespace: str


def chart(app: App) -> Chart:
    result = Chart(app, WORKSPACE_NAME, disable_resource_name_hashes=True)
    opentofu.gitops_workspace(
        result,
        "workspace",
        name=NAME,
        provider_config_name=WORKSPACE_NAME,
        # Creating a named workspace initializes PG state before the provider runs tofu state list.
        external_name=NAME,
        management_policies=["Observe", "Create", "Update"],
        kubernetes_identity=sso_providers.KUBERNETES_IDENTITY,
        variables=IdentityVariables(
            identity_name=sso_providers.STAGING_IDENTITY_NAME,
            identity_namespace=sso_providers.STAGING_IDENTITY_NAMESPACE,
        ),
    )
    return result


def workspace(
    flux_chart: Chart, directory: RenderedDirectory, *, sso: Kustomization, staging: Kustomization
) -> Kustomization:
    # GitLab depends on the SSO Workspace and serves the staging provider image.
    # Only this separate consumer may wait for the provider.
    return opentofu.workspace_kustomization(
        flux_chart,
        WORKSPACE_NAME,
        directory,
        depends_on=[sso, staging],
        description="Declare the staging Agentplane operator using the login published by Authentik.",
    )
