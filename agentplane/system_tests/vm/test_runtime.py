"""VM cleanup must finish before a retained node becomes reusable."""

import contextlib
import json
from pathlib import Path
from typing import Any

import pytest
import pytest_bazel

from agentplane.system_tests.deployment import rendered_fixture, stack
from agentplane.system_tests.k3s import baseline
from agentplane.system_tests.vm import (
    boot_rcu,
    environments as vm_environments,
    host_qemu,
    infrastructure as vm_infrastructure,
)
from agentplane.system_tests.vm.runtime import VmRuntime, runtime as vm_runtime


@pytest.mark.parametrize("leftover", [None, "vm", "storage_class"])
def test_vm_clean_certification_requires_empty_vm_inventory_and_removed_storage_class(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, leftover: str | None
) -> None:
    monkeypatch.setattr(vm_infrastructure, "releases", list)
    monkeypatch.setattr(baseline, "_BASELINE_MARKER", tmp_path / "server.json")
    runtime = vm_runtime(tmp_path)
    guest = runtime.guest
    storage = runtime.workspace_storage
    assert storage is not None
    node = baseline.K3s(tmp_path, tmp_path / "unused-binary")
    marker: dict[str, Any] = {"state": "dirty"}
    baseline.write_marker(marker)
    namespaces_deleted = False
    storage_class_deleted = False

    def clean_workloads(_node: baseline.K3s, _fixture: rendered_fixture.RenderedFixture) -> None:
        nonlocal namespaces_deleted
        namespaces_deleted = True
        assert not storage.closed

    def kubectl(*args: str) -> str:
        nonlocal storage_class_deleted
        assert namespaces_deleted
        assert not storage.closed
        if args[:2] == ("get", "vm,vmi"):
            return json.dumps({"items": [{"metadata": {"name": "test-leftover-vm"}}] if leftover == "vm" else []})
        if args[:2] == ("delete", "storageclass"):
            storage_class_deleted = True
            return ""
        if args[:2] == ("get", "storageclass"):
            assert storage_class_deleted
            return "storageclass/test-leftover" if leftover == "storage_class" else ""
        raise AssertionError(args)

    monkeypatch.setattr(stack, "_no_environments_left", lambda _node, _fixture: None)
    monkeypatch.setattr(stack, "_baseline_clean", clean_workloads)
    monkeypatch.setattr(node, "kubectl", kubectl)
    fixture = rendered_fixture.RenderedFixture(
        backend=rendered_fixture.Backend.LOCAL_MODEL,
        runtime=rendered_fixture.EnvironmentRuntime.KUBEVIRT,
        namespace="systest",
        app_origin="http://app.test.invalid",
        browser_services=[],
        objects=[],
    )
    with contextlib.ExitStack() as resources, contextlib.ExitStack() as volumes:
        volumes.enter_context(storage)
        if leftover is not None:
            with pytest.raises(RuntimeError):
                stack._certify_baseline(node, fixture, guest, storage, marker, resources, volumes)
            assert not storage.closed
            assert json.loads((tmp_path / "server.json").read_text())["state"] == "dirty"
        else:
            assert stack._certify_baseline(node, fixture, guest, storage, marker, resources, volumes) == 0
            assert storage.closed
            assert json.loads((tmp_path / "server.json").read_text())["state"] == "clean"


def test_vm_runtime_skips_qmp_report_probe_for_opted_in_passive_timeline(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    calls: list[str] = []
    monkeypatch.setenv(host_qemu.VIRTIOFSD_TIMELINE_ENV, "1")
    monkeypatch.setattr(host_qemu, "snapshot_pending", lambda *_args: calls.append("qmp"))
    monkeypatch.setattr(vm_environments, "report", lambda *_args: "report")

    runtime = VmRuntime()
    k3s = baseline.K3s(tmp_path, tmp_path / "unused-binary")
    assert runtime.report(k3s, "systest") == "report"
    assert calls == []


def test_kvm_flag_controls_emulation_and_rejects_other_values(monkeypatch: pytest.MonkeyPatch) -> None:
    name = "AGENTPLANE_K3S_REQUIRE_KVM"

    def use_emulation() -> bool:
        (kubevirt,) = vm_infrastructure.baseline_objects()
        enabled = kubevirt["spec"]["configuration"]["developerConfiguration"]["useEmulation"]
        assert isinstance(enabled, bool)
        return enabled

    monkeypatch.delenv(name, raising=False)
    assert use_emulation() is True
    monkeypatch.setenv(name, "0")
    assert use_emulation() is True
    monkeypatch.setenv(name, "1")
    assert use_emulation() is False
    monkeypatch.setenv(name, "true")
    with pytest.raises(ValueError, match=f"{name} must be '0' or '1'"):
        use_emulation()


def _vm_setup() -> dict[str, Any]:
    vm = {"template": {"spec": {"domain": {"firmware": {"kernelBoot": {"kernelArgs": "console=ttyS0"}}}}}}
    return {
        "apiVersion": "v1",
        "kind": "ConfigMap",
        "metadata": {"name": "test-vm-setup"},
        "data": {"vm.json": json.dumps(vm)},
    }


def _kernel_args(obj: dict[str, Any]) -> str:
    vm = json.loads(obj["data"]["vm.json"])
    value = vm["template"]["spec"]["domain"]["firmware"]["kernelBoot"]["kernelArgs"]
    assert isinstance(value, str)
    return value


@pytest.mark.parametrize(
    ("kvm", "diagnostic", "limit_serial"),
    [
        ("0", None, False),
        ("1", None, True),
        ("1", "AGENTPLANE_VM_BOOT_RCU_OBSERVER", False),
        ("1", "AGENTPLANE_VM_BOOT_EVIDENCE", False),
        ("1", "AGENTPLANE_VM_SHUTDOWN_SYSRQ", False),
    ],
)
def test_kernel_console_policy(
    monkeypatch: pytest.MonkeyPatch, kvm: str, diagnostic: str | None, limit_serial: bool
) -> None:
    monkeypatch.setenv("AGENTPLANE_K3S_REQUIRE_KVM", kvm)
    if diagnostic:
        monkeypatch.setenv(diagnostic, "1")
    setup = _vm_setup()
    VmRuntime().configure([setup])
    args = _kernel_args(setup).split()
    assert "console=ttyS0" in args
    assert args.count("loglevel=5") == int(limit_serial)


@pytest.mark.parametrize(
    ("flag", "argument"),
    [
        ("AGENTPLANE_VM_BOOT_EVIDENCE", vm_environments.BOOT_EVIDENCE_ARG),
        ("AGENTPLANE_VM_CGROUP_OBSERVER", vm_environments.CGROUP_OBSERVER_ARG),
        ("AGENTPLANE_VM_SUPERVISION_CHECKS", vm_environments.SUPERVISION_CHECKS_ARG),
    ],
)
def test_a_suite_selects_a_guest_feature(monkeypatch: pytest.MonkeyPatch, flag: str, argument: str) -> None:
    monkeypatch.delenv("AGENTPLANE_K3S_REQUIRE_KVM", raising=False)
    monkeypatch.setenv(flag, "1")
    setup = _vm_setup()
    VmRuntime().configure([setup])
    assert _kernel_args(setup) == f"console=ttyS0 {argument}"


def test_boot_rcu_observer_is_off_by_default(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("AGENTPLANE_VM_BOOT_RCU_OBSERVER", raising=False)
    monkeypatch.delenv("AGENTPLANE_VM_BOOT_EVIDENCE", raising=False)
    monkeypatch.delenv("AGENTPLANE_VM_LIBVIRT_MONITOR_DEBUG", raising=False)
    monkeypatch.delenv("AGENTPLANE_VM_NATIVE_PROFILE", raising=False)
    monkeypatch.setenv("AGENTPLANE_VM_SHUTDOWN_SYSRQ", "0")
    objects = [_vm_setup(), {"kind": "ConfigMap", "metadata": {"name": "other"}}]

    runtime = VmRuntime()
    runtime.configure(objects)

    assert runtime._boot_rcu_observer is False
    assert _kernel_args(objects[0]) == "console=ttyS0"


def test_boot_rcu_observer_opt_in_adds_its_arguments_once(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("AGENTPLANE_VM_BOOT_RCU_OBSERVER", "1")
    monkeypatch.delenv("AGENTPLANE_VM_BOOT_EVIDENCE", raising=False)
    monkeypatch.delenv("AGENTPLANE_VM_LIBVIRT_MONITOR_DEBUG", raising=False)
    monkeypatch.delenv("AGENTPLANE_VM_NATIVE_PROFILE", raising=False)
    objects = [_vm_setup()]
    runtime = VmRuntime()

    runtime.configure(objects)
    runtime.configure(objects)

    args = _kernel_args(objects[0]).split()
    assert args.count(vm_environments.BOOT_RCU_OBSERVER_ARG) == 1
    assert args.count(vm_environments.BOOT_RCU_WINDOW_ARG) == 1
    assert runtime._boot_rcu_observer is True


def test_boot_rcu_observer_rejects_malformed_opt_in(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("AGENTPLANE_VM_BOOT_RCU_OBSERVER", "true")
    runtime = VmRuntime()

    with pytest.raises(ValueError, match="AGENTPLANE_VM_BOOT_RCU_OBSERVER"):
        runtime.configure([_vm_setup()])


def test_shutdown_sysrq_is_opt_in(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("AGENTPLANE_VM_SHUTDOWN_SYSRQ", raising=False)
    objects = [_vm_setup(), {"kind": "ConfigMap", "metadata": {"name": "other"}}]
    runtime = VmRuntime()
    runtime.configure(objects)

    assert vm_environments.SHUTDOWN_SYSRQ_ARG not in _kernel_args(objects[0]).split()
    monkeypatch.setenv("AGENTPLANE_VM_SHUTDOWN_SYSRQ", "1")
    runtime.configure(objects)
    runtime.configure(objects)
    assert _kernel_args(objects[0]).split().count(vm_environments.SHUTDOWN_SYSRQ_ARG) == 1
    monkeypatch.setenv("AGENTPLANE_VM_SHUTDOWN_SYSRQ", "invalid")
    with pytest.raises(ValueError, match="AGENTPLANE_VM_SHUTDOWN_SYSRQ"):
        runtime.configure(objects)


@pytest.mark.parametrize("enabled", [False, True])
def test_boot_rcu_capture_lifecycle_is_opt_in_and_wraps_host_capture(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, enabled: bool
) -> None:
    events: list[str] = []
    monkeypatch.setenv("AGENTPLANE_VM_BOOT_RCU_OBSERVER", "1" if enabled else "0")
    monkeypatch.delenv(host_qemu.VIRTIOFSD_TIMELINE_ENV, raising=False)
    monkeypatch.setattr("agentplane.system_tests.vm.runtime.undeclared_outputs_dir", lambda: tmp_path)

    @contextlib.contextmanager
    def fake_capture(name: str):
        events.append(f"{name}:enter")
        try:
            yield
        finally:
            events.append(f"{name}:exit")

    monkeypatch.setattr(
        "agentplane.system_tests.vm.runtime.guest_logs.capture", lambda **_kwargs: fake_capture("guest")
    )
    monkeypatch.setattr(
        "agentplane.system_tests.vm.runtime.host_qemu.capture", lambda *_args, **_kwargs: fake_capture("qemu")
    )
    boot_capture_calls: list[str] = []

    def fake_boot_capture(*_args, **_kwargs):
        boot_capture_calls.append("capture")
        return fake_capture("boot")

    monkeypatch.setattr(boot_rcu, "capture_namespace", fake_boot_capture)
    monkeypatch.setattr(boot_rcu, "summarize_guest_serials", lambda *_args: events.append("guest-summary"))
    runtime = VmRuntime()
    runtime.configure([_vm_setup()])
    k3s = baseline.K3s(tmp_path, tmp_path / "unused-binary")

    with runtime.capture(k3s, "scope", lambda: True):
        events.append("body")

    assert ("boot:enter" in events) is enabled
    assert ("guest-summary" in events) is enabled
    assert bool(boot_capture_calls) is enabled
    assert events.index("guest:enter") < events.index("qemu:enter")
    assert events.index("qemu:exit") < events.index("guest:exit")
    if enabled:
        assert events.index("guest:enter") < events.index("boot:enter") < events.index("qemu:enter")
        assert events.index("qemu:exit") < events.index("boot:exit") < events.index("guest:exit")
        assert events[-1] == "guest-summary"


@pytest.mark.parametrize(("body_fails", "marker_fails"), [(False, False), (True, False), (True, True)])
def test_boot_rcu_summary_failure_does_not_mask_test_failure(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, body_fails: bool, marker_fails: bool
) -> None:
    monkeypatch.setenv("AGENTPLANE_VM_BOOT_RCU_OBSERVER", "1")
    monkeypatch.delenv(host_qemu.VIRTIOFSD_TIMELINE_ENV, raising=False)
    monkeypatch.setattr("agentplane.system_tests.vm.runtime.undeclared_outputs_dir", lambda: tmp_path)
    monkeypatch.setattr(
        "agentplane.system_tests.vm.runtime.guest_logs.capture", lambda **_kwargs: contextlib.nullcontext()
    )
    monkeypatch.setattr(
        "agentplane.system_tests.vm.runtime.host_qemu.capture", lambda *_args, **_kwargs: contextlib.nullcontext()
    )
    monkeypatch.setattr(boot_rcu, "capture_namespace", lambda *_args, **_kwargs: contextlib.nullcontext())

    def fail_summary(*_args: Any) -> None:
        raise ValueError("summary detail is deliberately not copied to artifacts")

    monkeypatch.setattr(boot_rcu, "summarize_guest_serials", fail_summary)
    if marker_fails:
        monkeypatch.setattr(boot_rcu, "record_guest_summary_failure", fail_summary)

    runtime = VmRuntime()
    runtime.configure([_vm_setup()])
    k3s = baseline.K3s(tmp_path, tmp_path / "unused-binary")
    expected_error = RuntimeError if body_fails else ValueError

    def exercise_capture() -> None:
        with runtime.capture(k3s, "scope", lambda: True):
            if body_fails:
                raise RuntimeError("primary shutdown/test failure")

    with pytest.raises(expected_error) as raised:
        exercise_capture()

    if body_fails:
        assert str(raised.value) == "primary shutdown/test failure"
        assert raised.value.__notes__
        assert "guest-summary generation failed" in raised.value.__notes__[0]
        if marker_fails:
            assert "writing its marker also failed" in raised.value.__notes__[0]
        else:
            marker = json.loads((tmp_path / "vm-artifacts" / "boot-rcu-guest-summary-error.json").read_text())
            assert marker["status"] == "failed"
            assert marker["error_type"] == "ValueError"
            assert "summary detail" not in json.dumps(marker)
    else:
        assert "summary detail" in str(raised.value)
        marker = json.loads((tmp_path / "vm-artifacts" / "boot-rcu-guest-summary-error.json").read_text())
        assert marker["status"] == "failed"
        assert marker["error_type"] == "ValueError"


if __name__ == "__main__":
    pytest_bazel.main()
