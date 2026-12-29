"""VM-only per-action volumes, guest configuration and evidence collection."""

import contextlib
import json
import os
from collections.abc import Callable, Iterator
from contextlib import AbstractContextManager, contextmanager
from pathlib import Path
from types import TracebackType
from typing import Any

from agentplane.system_tests.deployment.virtualization import RuntimeCapabilities
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.k3s import baseline
from agentplane.system_tests.k3s.baseline import K3s
from agentplane.system_tests.vm import (
    block_storage,
    boot_interrupts,
    boot_rcu,
    environments as vm_environments,
    guest_logs,
    host_qemu,
    infrastructure as vm_infrastructure,
    stopped,
)
from agentplane.system_tests.vm.env_flags import strict_env_flag
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

BOOT_RCU_OBSERVER_ENV = "AGENTPLANE_VM_BOOT_RCU_OBSERVER"
SHUTDOWN_SYSRQ_ENV = "AGENTPLANE_VM_SHUTDOWN_SYSRQ"
SUPERVISION_CHECKS_ENV = "AGENTPLANE_VM_SUPERVISION_CHECKS"
CGROUP_OBSERVER_ENV = "AGENTPLANE_VM_CGROUP_OBSERVER"


class VmRuntime:
    def __init__(self) -> None:
        self._boot_rcu_observer = False

    def configure(self, objects: list[dict[str, Any]]) -> None:
        self._boot_rcu_observer = strict_env_flag(BOOT_RCU_OBSERVER_ENV)
        boot_evidence = os.environ.get("AGENTPLANE_VM_BOOT_EVIDENCE") == "1"
        shutdown_sysrq = strict_env_flag(SHUTDOWN_SYSRQ_ENV)
        if vm_infrastructure.requires_kvm() and not (self._boot_rcu_observer or boot_evidence or shutdown_sysrq):
            # Synchronous printk to nested serial is expensive. Keep warnings immediate.
            # The guest journal retains the full kernel log, including pre-userspace messages.
            vm_environments.add_kernel_args(objects, "loglevel=5")
        if self._boot_rcu_observer:
            vm_environments.add_kernel_args(
                objects, vm_environments.BOOT_RCU_OBSERVER_ARG, vm_environments.BOOT_RCU_WINDOW_ARG
            )
        if shutdown_sysrq:
            vm_environments.add_kernel_args(objects, vm_environments.SHUTDOWN_SYSRQ_ARG)
        if boot_evidence:
            vm_environments.add_kernel_args(objects, vm_environments.BOOT_EVIDENCE_ARG)
        if strict_env_flag(SUPERVISION_CHECKS_ENV):
            vm_environments.add_kernel_args(objects, vm_environments.SUPERVISION_CHECKS_ARG)
        if strict_env_flag(CGROUP_OBSERVER_ENV):
            vm_environments.add_kernel_args(objects, vm_environments.CGROUP_OBSERVER_ARG)
        vm_environments.select_libvirt_monitor_debug(
            objects, enabled=os.environ.get("AGENTPLANE_VM_LIBVIRT_MONITOR_DEBUG") == "1"
        )
        vm_environments.select_native_profile(
            objects,
            enabled=os.environ.get("AGENTPLANE_VM_NATIVE_PROFILE") == "1",
            profile_root=os.environ.get("K3S_PROFILE_GUEST_ROOT") == "1",
        )

    @contextmanager
    def capture(self, k3s: K3s, namespace: str, validate_shutdown: Callable[[], bool]) -> Iterator[None]:
        artifacts = undeclared_outputs_dir() / "vm-artifacts"
        passive_virtiofsd_timeline = host_qemu.virtiofsd_timeline_enabled()
        host_boot_samples = artifacts / "boot-rcu-host" / "full-suite.jsonl"
        active_error: BaseException | None = None
        try:
            with (
                guest_logs.capture(
                    log_root=Path("/var/log/pods"),
                    pod_root=Path("/var/lib/kubelet/pods"),
                    storage_root=k3s.data_dir / "storage",
                    namespace=namespace,
                    kubevirt_namespace=vm_infrastructure.KUBEVIRT_NAMESPACE,
                    destination=artifacts,
                    validate_shutdown=validate_shutdown,
                    require_boot_evidence=os.environ.get("AGENTPLANE_VM_BOOT_EVIDENCE") == "1",
                    record_shutdown_diagnostic=os.environ.get("AGENTPLANE_VM_SHUTDOWN_DIAGNOSTIC") == "1",
                ),
                boot_rcu.capture_namespace(k3s.kubectl, namespace, host_boot_samples)
                if self._boot_rcu_observer
                else contextlib.nullcontext(),
                boot_interrupts.capture(k3s.kubectl, namespace, artifacts),
                host_qemu.capture(
                    k3s.kubectl, namespace, artifacts, passive_virtiofsd_timeline=passive_virtiofsd_timeline
                ),
            ):
                yield
        except BaseException as error:
            active_error = error
            raise
        finally:
            if self._boot_rcu_observer:
                try:
                    boot_rcu.summarize_guest_serials(
                        artifacts, namespace, host_boot_samples.with_name("full-suite-summary.json")
                    )
                except Exception as summary_error:
                    marker_error: Exception | None = None
                    try:
                        boot_rcu.record_guest_summary_failure(artifacts, summary_error)
                    except Exception as error:
                        marker_error = error
                    if active_error is not None:
                        active_error.add_note(
                            "Opt-in boot RCU guest-summary generation failed "
                            f"({type(summary_error).__name__}); "
                            + (
                                "a failure marker was written."
                                if marker_error is None
                                else f"writing its marker also failed ({type(marker_error).__name__})."
                            )
                        )
                    else:
                        if marker_error is not None:
                            summary_error.add_note(
                                f"Also failed to write boot RCU summary failure marker ({type(marker_error).__name__})."
                            )
                        raise

    def report(self, k3s: K3s, namespace: str) -> str:
        if not host_qemu.virtiofsd_timeline_enabled():
            host_qemu.snapshot_pending(k3s.kubectl, namespace, undeclared_outputs_dir() / "vm-artifacts")
        return vm_environments.report(k3s.kubectl, namespace)

    def clean(self, k3s: K3s) -> None:
        if json.loads(k3s.kubectl("get", "vm,vmi", "-A", "-o", "json"))["items"]:
            raise RuntimeError("fixture-owned virtual machines survived namespace deletion")


class VmInfrastructure:
    def __init__(self) -> None:
        self.resources = vm_infrastructure.releases()

    def baseline_objects(self) -> list[dict[str, Any]]:
        return vm_infrastructure.baseline_objects()

    def baseline_helpers(self) -> dict[str, Path]:
        return {"vm_infrastructure.py": Path(vm_infrastructure.__file__)}

    def identity(self, k3s: K3s) -> dict[str, str]:
        return vm_infrastructure.baseline_identity(k3s.kubectl)

    def install(self, k3s: K3s) -> None:
        vm_infrastructure.install(k3s.kubectl, self.resources)

    def wait_for_apis(self, k3s: K3s) -> None:
        vm_infrastructure.wait_for_apis(k3s.kubectl)

    def wait_until_ready(self, k3s: K3s) -> None:
        vm_infrastructure.wait_until_ready(k3s.kubectl)


class VmWorkspaceStorage:
    def __init__(self, work: Path) -> None:
        self._storage = block_storage.BlockStorage(work)

    def __enter__(self) -> VmWorkspaceStorage:
        self._storage.__enter__()
        return self

    def __exit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, traceback: TracebackType | None
    ) -> None:
        self._storage.__exit__(exc_type, exc, traceback)

    @property
    def closed(self) -> bool:
        return self._storage.closed

    @property
    def released_devices(self) -> int:
        return len(self._storage.devices)

    def storage_class_uid(self, k3s: K3s) -> str:
        return k3s.kubectl("get", "storageclass", block_storage.STORAGE_CLASS, "-o", "jsonpath={.metadata.uid}")

    def provisioning(self, cluster: Cluster) -> AbstractContextManager[None]:
        return self._storage.provisioning(cluster, node_name="env")

    def clean(self, k3s: K3s) -> None:
        # The provisioner owns this cluster-scoped object outside the rendered fixture.
        k3s.kubectl("delete", "storageclass", block_storage.STORAGE_CLASS, "--wait=true")
        if k3s.kubectl("get", "storageclass", block_storage.STORAGE_CLASS, "--ignore-not-found=true", "-o", "name"):
            raise RuntimeError("fixture-owned StorageClass survived cleanup")


def runtime(work: Path) -> RuntimeCapabilities:
    restart = (
        os.environ.get("AGENTPLANE_K3S_EXECUTOR_PERSISTENCE") == "1"
        and not baseline.retain_running_baseline()
        and os.environ.get("AGENTPLANE_K3S_DATA_DIR") == str(baseline.RECYCLING_DATA)
    )
    return RuntimeCapabilities(
        guest=VmRuntime(),
        retained_infrastructure=VmInfrastructure(),
        workspace_storage=VmWorkspaceStorage(work),
        stopped_baseline=stopped.stopped_baseline if restart else None,
    )
