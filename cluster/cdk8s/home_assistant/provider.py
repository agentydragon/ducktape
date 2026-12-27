"""Install the Home Assistant Crossplane provider (`cluster/providers/homeassistant`)."""

from cdk8s import ApiObjectMetadata, App, Chart

from cluster.cdk8s import crossplane
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.providers.crossplane.deployment_runtime_config import DeploymentRuntimeConfig

NAME = "crossplane-provider-homeassistant"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/{NAME}-image-pins"
# The image tag comes from the Component in PINS_DIR.
_PACKAGE = f"{image_automation.GITLAB_REGISTRY}/{NAME}:unset"
_SERVICE_ACCOUNT = "provider-homeassistant"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    runtime = DeploymentRuntimeConfig(
        chart,
        "runtime",
        metadata=ApiObjectMetadata(name="homeassistant"),
        service_account_name=_SERVICE_ACCOUNT,
        mounts={},
    )
    crossplane.Provider(
        chart,
        "provider",
        metadata=ApiObjectMetadata(name="provider-homeassistant"),
        package=_PACKAGE,
        package_pull_secrets=crossplane.GITLAB_PULL_SECRETS,
        runtime_config=runtime,
    )
    return chart
