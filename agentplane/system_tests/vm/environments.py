"""Per-action VM guest configuration and diagnostics."""

import json
from collections.abc import Callable, Iterator
from typing import Any

Kubectl = Callable[..., str]
_PROFILE_ROOT_IMAGE = "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-vm-guest-root-profile:unset"
BOOT_RCU_OBSERVER_ARG = "agentplane.boot-rcu-observe=1"
BOOT_RCU_WINDOW_ARG = "agentplane.boot-rcu-observe-window=360"
SHUTDOWN_SYSRQ_ARG = "agentplane.shutdown-sysrq=1"
BOOT_EVIDENCE_ARG = "agentplane.boot-evidence=1"
NATIVE_PROFILE_ARG = "agentplane.env.native-profile=1"
# Runs the private supervisor checks before the Runtime starts.
SUPERVISION_CHECKS_ARG = "agentplane.supervision-checks=1"
# Publishes kernel counters and executor identity from a root service outside the execution slices.
CGROUP_OBSERVER_ARG = "agentplane.cgroup-observer=1"


def _setups(objects: list[dict[str, Any]]) -> Iterator[tuple[dict[str, str], dict[str, Any]]]:
    """Each VM setup's data and its VM, which is written back after each step."""
    for obj in objects:
        if obj["kind"] == "ConfigMap" and "vm.json" in obj.get("data", {}):
            vm = json.loads(obj["data"]["vm.json"])
            yield obj["data"], vm
            obj["data"]["vm.json"] = json.dumps(vm)


def select_native_profile(objects: list[dict[str, Any]], *, enabled: bool, profile_root: bool) -> None:
    """Select the manual profile root and opt-in sampler inside the VM test action."""
    if enabled and not profile_root:
        raise ValueError("native profiling requires //agentplane/system_tests/suites:test_vm_profile")
    if enabled:
        add_kernel_args(objects, NATIVE_PROFILE_ARG)
    if profile_root:
        for data, _ in _setups(objects):
            if "vm_root" not in data:
                raise ValueError("the profile guest root replaces a containerDisk root, not a host-disk root")
            data["vm_root"] = _PROFILE_ROOT_IMAGE


def add_kernel_args(objects: list[dict[str, Any]], *arguments: str) -> None:
    """Append the selected arguments once to every VM."""
    for _, vm in _setups(objects):
        boot = vm["template"]["spec"]["domain"]["firmware"]["kernelBoot"]
        args = boot["kernelArgs"].split()
        for argument in arguments:
            if argument not in args:
                args.append(argument)
        boot["kernelArgs"] = " ".join(args)


def select_libvirt_monitor_debug(objects: list[dict[str, Any]], *, enabled: bool) -> None:
    """Enable libvirt QEMU-monitor debug logs only on this test action's VMs."""
    if not enabled:
        return
    for _, vm in _setups(objects):
        metadata = vm["template"].setdefault("metadata", {})
        metadata.setdefault("labels", {})["debugLogs"] = "true"
        metadata.setdefault("annotations", {})["kubevirt.io/libvirt-log-filters"] = "1:qemu.qemu_monitor 3:*"


def report(kubectl: Kubectl, namespace: str) -> str:
    """KubeVirt's and Kyverno's view of the VMs, each guest's serial console, and what Pods pulled from
    registries rather than from the imported layouts."""
    parts = [
        kubectl(
            "get",
            "kubevirt,vm,vmi,mutatingpolicies.policies.kyverno.io,validatingpolicies.policies.kyverno.io",
            "-A",
            "-o",
            "yaml",
            check=False,
        ),
        kubectl("get", "events", "-A", "--field-selector=reason=Pulling", check=False),
    ]
    launchers = kubectl("get", "pods", "-n", namespace, "-l", "kubevirt.io=virt-launcher", "-o", "name", check=False)
    for launcher in launchers.split():
        parts.append(f"--- {launcher} guest console")
        parts.append(kubectl("logs", "-n", namespace, launcher, "-c", "guest-console-log", check=False))
    return "\n".join(parts)
