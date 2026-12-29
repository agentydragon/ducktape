"""The runner's VM template: the runner on the NixOS guest (agentplane/env/images/vm.nix), in a
KubeVirt VM the Environment Controller makes from `spec.vm` (agentplane/controlplane/environments/SPEC.md § VMs).

The guest gets what a runner Pod's container gets, as the disks vm.nix reads by serial: the public
launch config (platform instructions included), the egress trust bundle, the runner
and `agentplane` command on their own read-only disk, and the Sandbox-owned workspace disk, which
survives VM replacements. The controller attaches its PVC and
adds the state PVC as a virtiofs filesystem named after its volume, along with the Sandbox's
own launch file as one more disk. The egress relay the guest dials at the masquerade gateway is the launcher policy's
(launcher_relay.py); the VM carries the runner Pods' labels, so the runner fence applies to its
launcher.
"""

from __future__ import annotations

import copy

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
from cluster.cdk8s.config_format import json_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.kubevirt.virtual_machine import HostDiskRoot, container_disk_template

NAME = "environment-vm"
SETUP_NAME = f"{NAME}-setup"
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
        self._namespace = namespace
        self._vm = vm
        self._images = {"runner_disk": RUNNER_DISK_IMAGE}
        if isinstance(root_image, str):
            self._images["vm_root"] = root_image
        if firmware is not None and firmware.kernel_boot is not None and firmware.kernel_boot.container is not None:
            self._images["vm_kernel"] = firmware.kernel_boot.container.image
        super().__init__(
            scope,
            id,
            metadata=ApiObjectMetadata(name=template_name, namespace=namespace),
            spec=EnvironmentTemplateSpec(
                for_provider=EnvironmentTemplateSpecForProvider(
                    vm=vm,
                    state_volume=template_storage.state_volume(state_storage_class, volume_mode="Filesystem"),
                    workspace_volume=template_storage.workspace_volume(
                        workspace_storage_class,
                        EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType.BLOCK_FILESYSTEM,
                        size=env.workspace_claim_size,
                    ),
                )
            ),
        )

    def add_vm_setup(self) -> None:
        """This VM as a ConfigMap, for Environments launched from a typed spec. Each image is its own key, as in
        RunnerPodTemplate.add_pod_setup; the controller adds the state and workspace volumes."""
        keys = {reference: key for key, reference in self._images.items()}
        vm = copy.deepcopy(self._vm)
        spec = vm["template"]["spec"]
        for volume in spec["volumes"]:
            if "containerDisk" in volume:
                volume["containerDisk"]["image"] = keys[volume["containerDisk"]["image"]]
        if "vm_kernel" in self._images:
            container = spec["domain"]["firmware"]["kernelBoot"]["container"]
            container["image"] = keys[container["image"]]
        ConfigMap(
            self,
            "vm-setup",
            metadata=ApiObjectMetadata(name=SETUP_NAME, namespace=self._namespace),
            data={**self._images, "vm.json": json_config(vm)},
        )
