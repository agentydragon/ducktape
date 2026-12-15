"""Crossplane provider runtime pods."""

from collections.abc import Mapping, Sequence

from cdk8s import ApiObjectMetadata
from constructs import Construct
from crossplane_deploymentruntimeconfig_crds.io.crossplane import pkg

PACKAGE_RUNTIME = "package-runtime"


class DeploymentRuntimeConfig(pkg.DeploymentRuntimeConfig):
    """Mount each volume read-only at its given path on Crossplane's package-runtime container."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        *,
        metadata: ApiObjectMetadata,
        service_account_name: str,
        mounts: Mapping[str, pkg.DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecVolumes],
        env: Sequence[pkg.DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersEnv] | None = None,
    ) -> None:
        container = pkg.DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainers(
            name=PACKAGE_RUNTIME,
            env=env,
            volume_mounts=[
                pkg.DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpecContainersVolumeMounts(
                    name=volume.name, mount_path=path, read_only=True
                )
                for path, volume in mounts.items()
            ],
        )
        pod = pkg.DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplateSpec(
            containers=[container], volumes=list(mounts.values())
        )
        super().__init__(
            scope,
            id,
            metadata=metadata,
            spec=pkg.DeploymentRuntimeConfigSpec(
                service_account_template=pkg.DeploymentRuntimeConfigSpecServiceAccountTemplate(
                    metadata=pkg.DeploymentRuntimeConfigSpecServiceAccountTemplateMetadata(name=service_account_name)
                ),
                deployment_template=pkg.DeploymentRuntimeConfigSpecDeploymentTemplate(
                    spec=pkg.DeploymentRuntimeConfigSpecDeploymentTemplateSpec(
                        selector=pkg.DeploymentRuntimeConfigSpecDeploymentTemplateSpecSelector(),
                        template=pkg.DeploymentRuntimeConfigSpecDeploymentTemplateSpecTemplate(spec=pod),
                    )
                ),
            ),
        )
