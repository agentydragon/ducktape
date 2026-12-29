"""Retained state and workspace claims for Pod and KubeVirt templates."""

from typing import Any

from agentplane_m_environmenttemplate_crds.works.allegedly.m.agentplane import (
    EnvironmentTemplateSpecForProviderStateVolume,
    EnvironmentTemplateSpecForProviderStateVolumeLayout,
    EnvironmentTemplateSpecForProviderStateVolumeLayoutType,
    EnvironmentTemplateSpecForProviderWorkspaceVolume,
    EnvironmentTemplateSpecForProviderWorkspaceVolumeLayout,
    EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutFilesystem,
    EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType,
)
from cdk8s_plus_34 import k8s

# STATE and WORKSPACE are also named in agentplane/controlplane/environments/internal/controller/kubernetes_pod.go.
STATE = "state"
STATE_SIZE_GIB = 5
WORKSPACE = "workspace"


def _claim(storage_class: str, size: str, mode: str | None) -> dict[str, Any]:
    if not storage_class:
        raise ValueError("storage_class cannot be empty")
    claim: dict[str, Any] = k8s.KubePersistentVolumeClaim.manifest(
        spec=k8s.PersistentVolumeClaimSpec(
            storage_class_name=storage_class,
            access_modes=["ReadWriteOnce"],
            volume_mode=mode,
            resources=k8s.VolumeResourceRequirements(requests={"storage": k8s.Quantity.from_string(size)}),
        )
    )["spec"]
    return claim


def state_volume(
    storage_class: str, *, volume_mode: str | None = None
) -> EnvironmentTemplateSpecForProviderStateVolume:
    return EnvironmentTemplateSpecForProviderStateVolume(
        name=STATE,
        claim=_claim(storage_class, f"{STATE_SIZE_GIB}Gi", volume_mode),
        layout=EnvironmentTemplateSpecForProviderStateVolumeLayout(
            type=EnvironmentTemplateSpecForProviderStateVolumeLayoutType.DIRECTORY_TREE
        ),
    )


def workspace_volume(
    storage_class: str, layout: EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType, *, size: str
) -> EnvironmentTemplateSpecForProviderWorkspaceVolume:
    return EnvironmentTemplateSpecForProviderWorkspaceVolume(
        name=WORKSPACE,
        claim=_claim(
            storage_class,
            size,
            "Block"
            if layout == EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType.BLOCK_FILESYSTEM
            else "Filesystem",
        ),
        layout=EnvironmentTemplateSpecForProviderWorkspaceVolumeLayout(
            type=layout,
            filesystem=None
            if layout == EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType.DIRECTORY_TREE
            else EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutFilesystem.EXT4,
        ),
    )
