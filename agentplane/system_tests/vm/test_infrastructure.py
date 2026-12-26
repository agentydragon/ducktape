"""Exercise the gap between CRD creation and the first status update."""

import pytest
import pytest_bazel
from tenacity import wait_none

from agentplane.system_tests.k3s import crds
from agentplane.system_tests.vm import infrastructure


def test_null_vm_conditions_retry_only_establishment(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(crds, "wait_fixed", lambda _: wait_none())
    calls: list[tuple[str, ...]] = []

    def kubectl(*args: str) -> str:
        calls.append(args)
        if len(calls) == 2:
            raise RuntimeError(".status.conditions accessor error: <nil> is of the type <nil>, expected []interface{}")
        return ""

    infrastructure.wait_for_apis(kubectl)

    create, initial, retry, service, addresses = calls
    assert create[:2] == ("wait", "--for=create")
    assert initial[:2] == ("wait", "--for=condition=Established")
    assert "crd/virtualmachines.kubevirt.io" in initial
    assert retry[:-1] == initial[:-1]
    assert "endpoints/kyverno-svc" in service
    assert "endpoints/kyverno-svc" in addresses


if __name__ == "__main__":
    pytest_bazel.main()
