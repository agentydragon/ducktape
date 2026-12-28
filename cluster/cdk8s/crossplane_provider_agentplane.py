"""Install the Crossplane provider for Agentplane's declared records: Identities, policy records,
EnvironmentTemplates and StoragePools.

The provider authenticates to the Policy Controller and to Environments with its own service SVID from
the workload CA (`workload_tls`), mounted through a DeploymentRuntimeConfig. The Policy Controller
permits its Identity RPCs and reserves policy declaration mutations for this service principal;
Environments lists it in `template_writers` and `storage_pool_writers`.
"""

from pathlib import PurePosixPath

from cdk8s import ApiObjectMetadata, App, Chart
from crossplane_deploymentruntimeconfig_crds.io.crossplane.pkg import (
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersEnv,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumes,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesConfigMap,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesSecret,
)

from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import (
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
)
from cluster.cdk8s import crossplane
from cluster.cdk8s.agentplane import policy_controller, session_dispatcher, workload_tls
from cluster.cdk8s.agentplane.namespaces import STAGING_NAMESPACE
from cluster.cdk8s.cert_manager import cluster_ca
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.providers.crossplane.deployment_runtime_config import DeploymentRuntimeConfig
from cluster.cdk8s.service_ref import Pods
from cluster.cdk8s.settings_file import SettingsFile
from cluster.providers.agentplane.internal.policyservice import config_pb2

NAME = "crossplane-provider-agentplane"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/{NAME}-image-pins"
PROVIDER_NAME = "crossplane-provider-agentplane"
# The image tag comes from the Component in PINS_DIR.
_PACKAGE = f"{image_automation.GITLAB_REGISTRY}/crossplane-provider-agentplane:unset"
_SERVICE_ACCOUNT = "crossplane-provider-agentplane"
_SETTINGS_PATH = "/etc/crossplane-provider-agentplane/settings.yaml"
# The provider's only bootstrap environment variable (`policyservice.ConfigFileEnv`).
_CONFIG_FILE_ENV = "CROSSPLANE_PROVIDER_AGENTPLANE_CONFIG_FILE"
_SVID_SECRET = "crossplane-provider-agentplane-workload-tls"

# Crossplane labels a package's runtime Pods with the Provider's name.
PODS = Pods(namespace=crossplane.NAMESPACE, labels=(("pkg.crossplane.io/provider", PROVIDER_NAME),))


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespace = crossplane.NAMESPACE
    workload_tls.certificate_in_namespace(
        chart,
        "workload-certificate",
        namespace=namespace,
        name="crossplane-provider-agentplane-workload",
        secret_name=_SVID_SECRET,
        uri=CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    )
    settings = config_pb2.Settings(
        standing_workload_registrations=True,
        storage_pools=True,
        policy_service=peertls_config_pb2.PolicyServicePeer(
            target=policy_controller.tls_service(STAGING_NAMESPACE).authority,
            tls=workload_tls.service_client_tls(POLICY_CONTROLLER_URI, client_uri=CROSSPLANE_PROVIDER_AGENTPLANE_URI),
        ),
        environment_service=config_pb2.EnvironmentServicePeer(
            target=session_dispatcher.sessions_service(STAGING_NAMESPACE).authority,
            tls=workload_tls.service_client_tls(SESSION_DISPATCHER_URI, client_uri=CROSSPLANE_PROVIDER_AGENTPLANE_URI),
        ),
    )
    settings_file = SettingsFile(
        chart,
        "settings",
        metadata=ApiObjectMetadata(name="crossplane-provider-agentplane-settings", namespace=namespace),
        content=yaml_config(settings),
        path=_SETTINGS_PATH,
    )
    svid_dir = str(PurePosixPath(workload_tls.CERT_FILE).parent)
    trust_dir = str(PurePosixPath(workload_tls.TRUST_BUNDLE_FILE).parent)
    settings_dir = str(PurePosixPath(_SETTINGS_PATH).parent)
    runtime = DeploymentRuntimeConfig(
        chart,
        "runtime",
        metadata=ApiObjectMetadata(name=NAME),
        service_account_name=_SERVICE_ACCOUNT,
        mounts={
            svid_dir: DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumes(
                name="workload-tls",
                secret=DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesSecret(
                    secret_name=_SVID_SECRET
                ),
            ),
            trust_dir: DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumes(
                name="workload-trust",
                config_map=DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesConfigMap(
                    name=cluster_ca.WORKLOAD_BUNDLE
                ),
            ),
            settings_dir: DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumes(
                name="settings",
                config_map=DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesConfigMap(
                    name=settings_file.config_map.name
                ),
            ),
        },
        env=[
            DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersEnv(
                name=_CONFIG_FILE_ENV, value=_SETTINGS_PATH
            )
        ],
    )
    crossplane.Provider(
        chart,
        "provider",
        metadata=ApiObjectMetadata(name=PROVIDER_NAME),
        package=_PACKAGE,
        package_pull_secrets=crossplane.GITLAB_PULL_SECRETS,
        runtime_config=runtime,
    )
    return chart
