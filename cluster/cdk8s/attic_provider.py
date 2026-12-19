"""Install the Attic Crossplane provider (`cluster/providers/attic`)."""

from cdk8s import ApiObjectMetadata, App, Chart
from crossplane_deploymentruntimeconfig_crds.io.crossplane.pkg import (
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersEnv,
)

from cluster.cdk8s import crossplane
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.providers.crossplane.deployment_runtime_config import DeploymentRuntimeConfig

NAME = "crossplane-provider-attic"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/{NAME}-image-pins"
# The image tag comes from the Component in PINS_DIR.
_PACKAGE = f"{image_automation.GITLAB_REGISTRY}/{NAME}:unset"
_SERVICE_ACCOUNT = "provider-attic"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    runtime = DeploymentRuntimeConfig(
        chart,
        "runtime",
        metadata=ApiObjectMetadata(name="attic"),
        service_account_name=_SERVICE_ACCOUNT,
        mounts={},
        env=[
            # Destroying a cache destroys its stored objects, so no Cache may do it until someone
            # deliberately turns this on (cluster/providers/attic/README.md).
            DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersEnv(
                name="ALLOW_REMOTE_DELETE", value="false"
            )
        ],
    )
    crossplane.Provider(
        chart,
        "provider",
        metadata=ApiObjectMetadata(name="provider-attic"),
        package=_PACKAGE,
        package_pull_secrets=crossplane.GITLAB_PULL_SECRETS,
        runtime_config=runtime,
    )
    return chart
