"""Firecracker waits for a KVM resource without requiring VM admission policies."""

import json
from pathlib import Path

import pytest
import pytest_bazel
from tenacity import Retrying, stop_after_delay, wait_fixed

from agentplane.system_tests.firecracker import runtime
from agentplane.system_tests.k3s import baseline


def test_readiness_accepts_kubernetes_quantity_without_vm_policies(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("KVM_DEVICE_PLUGIN_IMAGE", "example.test/device-plugin:fixture")
    node = baseline.K3s(tmp_path, tmp_path / "unused-binary")
    calls: list[tuple[str, ...]] = []

    def kubectl(*args: str) -> str:
        calls.append(args)
        assert "clusterpolicy" not in args
        if args[:2] == ("get", "nodes"):
            return json.dumps({"items": [{"status": {"allocatable": {"devices.kubevirt.io/kvm": "1k"}}}]})
        return "condition met"

    monkeypatch.setattr(node, "kubectl", kubectl)
    runtime_setup = runtime.runtime(tmp_path).runtime_setup
    assert runtime_setup is not None
    runtime_setup.wait_until_ready(node)
    assert any(call[:2] == ("get", "nodes") for call in calls)


@pytest.mark.parametrize("deletion_fails", [False, True])
def test_retained_cleanup_certifies_only_the_removed_device_plugin(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, deletion_fails: bool
) -> None:
    monkeypatch.setenv("TEST_UNDECLARED_OUTPUTS_DIR", str(tmp_path / "outputs"))
    node = baseline.K3s(tmp_path, tmp_path / "unused-binary")
    deleted: list[str] = []

    def kubectl(*args: str) -> str:
        if args[0] == "delete":
            deleted.append(args[2])
            if deletion_fails:
                raise RuntimeError("injected namespace deletion failure")
            return ""
        if "--ignore-not-found=true" in args:
            return ""
        if args[:2] == ("get", "pods"):
            return json.dumps({"items": [{"metadata": {"uid": "fake-plugin-pod"}}]})
        return json.dumps({"metadata": {"uid": "fake-" + args[1]}})

    monkeypatch.setattr(node, "kubectl", kubectl)
    guest = runtime.FirecrackerGuestLifecycle()
    if deletion_fails:
        with pytest.raises(RuntimeError, match="injected namespace deletion failure"):
            guest.clean(node)
    else:
        guest.clean(node)
    receipt = json.loads((tmp_path / "outputs/firecracker-runtime.json").read_text())
    assert deleted == ["kvm-device-plugin"]
    assert receipt["namespace_uid"] == "fake-namespace"
    assert receipt["daemonset_uid"] == "fake-daemonset"
    assert receipt["pod_uids"] == ["fake-plugin-pod"]
    assert receipt["cleanup"] == ("pending" if deletion_fails else "complete")


def test_retains_unlinked_firecracker_console_and_only_namespace_logs(tmp_path: Path) -> None:
    storage, logs, outputs = (tmp_path / name for name in ("storage", "pods", "outputs"))
    console = storage / "pvc-uid_systest_sandbox-runtime/firecracker/firecracker.log"
    console.parent.mkdir(parents=True)
    console.write_text("VMM_START\n")
    foreign_console = storage / "pvc-uid_other_sandbox-runtime/firecracker/firecracker.log"
    foreign_console.parent.mkdir(parents=True)
    foreign_console.write_text("FOREIGN_VMM\n")

    runtime_log = logs / "systest_environment-runtime-abc_uid-one/environment-runtime/0.log"
    runtime_log.parent.mkdir(parents=True)
    runtime_log.write_text("CRI_RUNTIME\n")
    foreign_runtime_log = logs / "other_environment-runtime-abc_uid-two/environment-runtime/0.log"
    foreign_runtime_log.parent.mkdir(parents=True)
    foreign_runtime_log.write_text("FOREIGN_RUNTIME\n")

    def wait_for(text: str) -> None:
        for attempt in Retrying(stop=stop_after_delay(5), wait=wait_fixed(0.01), reraise=True):
            with attempt:
                assert text in "".join(path.read_text() for path in outputs.rglob("*.log*"))

    with (
        runtime.capture_guest_logs(log_root=logs, storage_root=storage, namespace="systest", destination=outputs),
        console.open("a") as original,
    ):
        wait_for("VMM_START")
        wait_for("CRI_RUNTIME")
        console.unlink()
        original.write("VMM_AFTER_UNLINK\n")
        original.flush()
        wait_for("VMM_AFTER_UNLINK")

    retained_console = list((outputs / "firecracker").rglob("*-firecracker.log.log"))
    assert len(retained_console) == 1
    assert retained_console[0].read_text() == "VMM_START\nVMM_AFTER_UNLINK\n"
    assert [path.read_text() for path in (outputs / "runtimes").rglob("*.cri.log")] == ["CRI_RUNTIME\n"]
    all_logs = "".join(path.read_text() for path in outputs.rglob("*.log*"))
    assert "FOREIGN_VMM" not in all_logs
    assert "FOREIGN_RUNTIME" not in all_logs


if __name__ == "__main__":
    pytest_bazel.main()
