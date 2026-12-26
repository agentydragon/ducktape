"""The runner's VM template: the runner on the NixOS guest (agentplane/env/images/vm.nix), in a
KubeVirt VM the Sandbox Controller makes from `spec.vm` (agentplane/controlplane/environments/SPEC.md § VMs).

The guest gets what a runner Pod's container gets, as the disks vm.nix reads by serial: the public
launch config (platform instructions included), the egress trust bundle, the runner
and `agentplane` command on their own read-only disk, and the Sandbox-owned workspace disk, which
survives VM replacements. The controller attaches its PVC and
adds the state and Runtime PVCs as the virtiofs filesystems named after their volumes, along with the Sandbox's
own launch file as one more disk. The egress relay the guest dials at the masquerade gateway is the launcher policy's
(launcher_relay.py); the VM carries the runner Pods' labels, so the runner fence applies to its
launcher.
"""

from __future__ import annotations

from agentplane_m_environmenttemplate_crds.works.allegedly.m.agentplane import (
    EnvironmentTemplate,
    EnvironmentTemplateSpec,
    EnvironmentTemplateSpecForProvider,
    EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType,
)
from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ConfigMap
from constructs import Construct
from kubevirt_virtualmachine_crds.io.kubevirt import (
    VirtualMachine,
    VirtualMachineSpec,
    VirtualMachineSpecTemplateSpecDomainCpu,
    VirtualMachineSpecTemplateSpecDomainDevicesInterfacesPorts,
    VirtualMachineSpecTemplateSpecDomainFirmware,
    VirtualMachineSpecTemplateSpecDomainResources,
    VirtualMachineSpecTemplateSpecDomainResourcesRequests,
    VirtualMachineSpecTemplateSpecVolumes,
    VirtualMachineSpecTemplateSpecVolumesConfigMap,
    VirtualMachineSpecTemplateSpecVolumesContainerDisk,
)

from cluster.cdk8s.agentplane import template_storage
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.guest_contract import KUBEVIRT
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.kubevirt.virtual_machine import HostDiskRoot, container_disk_template

NAME = "environment-vm"
ROOT_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-environment-vm:unset"  # image-pins/ sets the tag
RUNNER_DISK_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-runner-disk:unset"  # image-pins/ sets the tag
# A listed port keeps masquerade from forwarding every other port, including kubelet's probe of
# the relay's readiness port, while exposing the Runner mTLS listener.
_UNUSED_GUEST_PORT = 22
_ENVIRONMENT_RUNTIME_PORT = 9090


def _memory_quantity(memory_bytes: int) -> str:
    mebibyte = 1024 * 1024
    return f"{memory_bytes // mebibyte}Mi" if memory_bytes % mebibyte == 0 else str(memory_bytes)


class EnvironmentVmTemplate(EnvironmentTemplate):
    """Build one VM template from an explicitly composed guest ConfigMap."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        template_name: str,
        root_image: str | HostDiskRoot,
        config_map: ConfigMap,
        labels: dict[str, str],
        state_storage_class: str,
        workspace_storage_class: str,
        firmware: VirtualMachineSpecTemplateSpecDomainFirmware | None = None,
        root_disk_serial: str | None = None,
    ) -> None:
        namespace = env.namespace
        resources = env.vm_resources
        if resources is None:
            raise ValueError("VM Sandboxes require vm_resources")
        guest_disks = KUBEVIRT["disks"]
        config_disk = guest_disks["config"]
        trust_disk = guest_disks["egress_trust"]
        runtime_disk = guest_disks["runtime"]
        workspace_disk = guest_disks["workspace"]
        template = container_disk_template(
            labels=labels,
            image=root_image,
            cpu=VirtualMachineSpecTemplateSpecDomainCpu(cores=resources.guest_vcpu_count),
            resources=VirtualMachineSpecTemplateSpecDomainResources(
                requests={
                    "memory": VirtualMachineSpecTemplateSpecDomainResourcesRequests.from_string(
                        _memory_quantity(resources.guest_memory_bytes)
                    )
                }
            ),
            ports=[
                VirtualMachineSpecTemplateSpecDomainDevicesInterfacesPorts(port=_UNUSED_GUEST_PORT),
                VirtualMachineSpecTemplateSpecDomainDevicesInterfacesPorts(port=_ENVIRONMENT_RUNTIME_PORT),
            ],
            disks={
                config_disk["serial"]: VirtualMachineSpecTemplateSpecVolumes(
                    name=config_disk["volume_name"],
                    config_map=VirtualMachineSpecTemplateSpecVolumesConfigMap(name=config_map.name),
                ),
                # Holds `ca-certificates.crt` and `ca-certificates.p12`, the names vm.nix mounts.
                trust_disk["serial"]: VirtualMachineSpecTemplateSpecVolumes(
                    name=trust_disk["volume_name"],
                    config_map=VirtualMachineSpecTemplateSpecVolumesConfigMap(name=env.egress.ca_secret_name),
                ),
                # An erofs with the runner and `agentplane` command, which vm.nix mounts executable.
                # The guest finds this disk via virtio-agentplane-runner in its fstab. Keep that
                # device serial stable; it names the payload disk, not the Runtime service.
                runtime_disk["serial"]: VirtualMachineSpecTemplateSpecVolumes(
                    name=runtime_disk["volume_name"],
                    container_disk=VirtualMachineSpecTemplateSpecVolumesContainerDisk(
                        image=RUNNER_DISK_IMAGE, image_pull_policy="IfNotPresent"
                    ),
                ),
            },
            controller_attached_disks=[workspace_disk["volume_name"]],
            firmware=firmware,
            root_disk_serial=root_disk_serial,
            autoattach_graphics_device=False,
        )
        vm = VirtualMachine.manifest(
            metadata=ApiObjectMetadata(name=template_name), spec=VirtualMachineSpec(template=template)
        )["spec"]
        super().__init__(
            scope,
            id,
            metadata=ApiObjectMetadata(name=template_name, namespace=namespace),
            spec=EnvironmentTemplateSpec(
                for_provider=EnvironmentTemplateSpecForProvider(
                    vm=vm,
                    state_volume=template_storage.state_volume(state_storage_class, volume_mode="Filesystem"),
                    runtime_volume=template_storage.runtime_volume(state_storage_class, volume_mode="Filesystem"),
                    workspace_volume=template_storage.workspace_volume(
                        workspace_storage_class,
                        EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType.BLOCK_FILESYSTEM,
                        size=env.workspace_claim_size,
                    ),
                )
            ),
        )
