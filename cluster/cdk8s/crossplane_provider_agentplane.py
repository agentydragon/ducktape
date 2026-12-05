"""Install the Crossplane provider for Agentplane's declared records: Identities, policy records and
EnvironmentTemplates.

The provider authenticates to the Policy Controller and to Environments with its own service SVID from
the workload CA (`workload_tls`), mounted through a DeploymentRuntimeConfig. The Policy Controller
permits its Identity RPCs and reserves policy declaration mutations for this service principal;
Environments lists it in `template_writers`.
"""

from pathlib import PurePosixPath

from cdk8s import ApiObjectMetadata, App, Chart
from crossplane_deploymentruntimeconfig_crds.io.crossplane.pkg import (
    DeploymentRuntimeConfig,
    DeploymentRuntimeConfigSpec,
    DeploymentRuntimeConfigSpecDeploymentTemplate,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpec,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecSelector,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplate,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpec,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainers,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersEnv,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersVolumeMounts,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumes,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesConfigMap,
    DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesSecret,
    DeploymentRuntimeConfigSpecServiceAccountTemplate,
    DeploymentRuntimeConfigSpecServiceAccountTemplateMetadata,
)
from crossplane_pkg_provider_crds.io.crossplane.pkg import (
    Provider,
    ProviderSpec,
    ProviderSpecPackagePullSecrets,
    ProviderSpecRuntimeConfigRef,
)

from agentplane.net.peertls.config import (
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    PolicyServicePeer,
)
from cluster.cdk8s import crossplane
from cluster.cdk8s.agentplane import environment_service, policy_controller, workload_tls
from cluster.cdk8s.agentplane.namespaces import STAGING_NAMESPACE
from cluster.cdk8s.cert_manager import cluster_ca
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.forgejo_registry.pull_credentials import SECRET_NAME as FORGEJO_PULL_SECRET
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.service_ref import Pods
from cluster.cdk8s.settings_file import SettingsFile
from cluster.providers.agentplane.settings import EnvironmentServicePeer, Settings

NAME = "crossplane-provider-agentplane"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/{NAME}-image-pins"
PROVIDER_NAME = "crossplane-provider-agentplane"
# The image tag comes from the Component in PINS_DIR.
_PACKAGE = "git.allegedly.works/ducktape-ci/crossplane-provider-agentplane:unset"
_SERVICE_ACCOUNT = "crossplane-provider-agentplane"
_SETTINGS_PATH = "/etc/crossplane-provider-agentplane/settings.yaml"
_SVID_SECRET = "crossplane-provider-agentplane-workload-tls"
_CONTAINER = "package-runtime"

# Crossplane labels a package's runtime Pods with the Provider's name.
PODS = Pods(namespace=crossplane.NAMESPACE, labels=(("pkg.crossplane.io/provider", PROVIDER_NAME),))

_Volumes = DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumes
_VolumeMounts = DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersVolumeMounts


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
    settings = Settings(
        standing_workload_registrations=True,
        policy_service=PolicyServicePeer(
            target=policy_controller.tls_service(STAGING_NAMESPACE).authority,
            tls=workload_tls.service_client_tls(POLICY_CONTROLLER_URI, client_uri=CROSSPLANE_PROVIDER_AGENTPLANE_URI),
        ),
        environment_service=EnvironmentServicePeer(
            target=environment_service.environments_service(STAGING_NAMESPACE).authority,
            tls=workload_tls.service_client_tls(SANDBOX_CONTROLLER_URI, client_uri=CROSSPLANE_PROVIDER_AGENTPLANE_URI),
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
    runtime = DeploymentRuntimeConfig(
        chart,
        "runtime",
        metadata=ApiObjectMetadata(name=NAME),
        spec=DeploymentRuntimeConfigSpec(
            service_account_template=DeploymentRuntimeConfigSpecServiceAccountTemplate(
                metadata=DeploymentRuntimeConfigSpecServiceAccountTemplateMetadata(name=_SERVICE_ACCOUNT)
            ),
            deployment_template=DeploymentRuntimeConfigSpecDeploymentTemplate(
                spec=DeploymentRuntimeConfigSpecDeploymentTemplateSpec(
                    selector=DeploymentRuntimeConfigSpecDeploymentTemplateSpecSelector(),
                    template=DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplate(
                        spec=DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpec(
                            containers=[
                                DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainers(
                                    name=_CONTAINER,
                                    volume_mounts=[
                                        _VolumeMounts(name="workload-tls", mount_path=svid_dir, read_only=True),
                                        _VolumeMounts(name="workload-trust", mount_path=trust_dir, read_only=True),
                                        _VolumeMounts(
                                            name="settings",
                                            mount_path=str(PurePosixPath(_SETTINGS_PATH).parent),
                                            read_only=True,
                                        ),
                                    ],
                                    env=[
                                        DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersEnv(
                                            name=Settings.config_file_env, value=_SETTINGS_PATH
                                        )
                                    ],
                                )
                            ],
                            volumes=[
                                _Volumes(
                                    name="workload-tls",
                                    secret=DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesSecret(
                                        secret_name=_SVID_SECRET
                                    ),
                                ),
                                _Volumes(
                                    name="workload-trust",
                                    config_map=DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesConfigMap(
                                        name=cluster_ca.WORKLOAD_BUNDLE
                                    ),
                                ),
                                _Volumes(
                                    name="settings",
                                    config_map=DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumesConfigMap(
                                        name=settings_file.config_map.name
                                    ),
                                ),
                            ],
                        )
                    ),
                )
            ),
        ),
    )
    Provider(
        chart,
        "provider",
        metadata=ApiObjectMetadata(name=PROVIDER_NAME),
        spec=ProviderSpec(
            package=_PACKAGE,
            package_pull_secrets=[ProviderSpecPackagePullSecrets(name=FORGEJO_PULL_SECRET)],
            revision_activation_policy="Automatic",
            runtime_config_ref=ProviderSpecRuntimeConfigRef(name=runtime.name),
        ),
    )
    return chart


def resources(
    chart: Chart,
    directory: RenderedDirectory,
    crossplane_provider: Kustomization,
    cert_manager_environment: Kustomization,
) -> Kustomization:
    return flux_kustomization(
        chart,
        NAME,
        directory,
        timeout="15m",
        prune=False,
        wait=True,
        health_check_exprs=[crossplane.PROVIDER_HEALTH],
        depends_on=flux_kustomization_depends_on_many(crossplane_provider, cert_manager_environment),
        description="Install the Agentplane Identity provider after Crossplane, its registry credentials and the workload CA.",
    )
