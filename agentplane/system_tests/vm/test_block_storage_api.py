"""Exercise block workspace control flow against envtest without loop devices."""

import asyncio
import threading
from pathlib import Path
from typing import Any

import pytest
import pytest_bazel
from kubernetes_asyncio import client as k8s
from kubernetes_asyncio.client.exceptions import ApiException

from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.vm import block_storage
from agentplane.system_tests.vm.block_storage import BlockStorage
from agentplane.system_tests.vm.block_storage_fixtures import workspace_claim
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer

pytest_plugins = ("agentplane.system_tests.vm.block_storage_fixtures",)


async def test_claim_list_retry_exhaustion_and_stop_preserve_control_flow(
    api_server: KubernetesApiServer, monkeypatch: pytest.MonkeyPatch
) -> None:
    core = k8s.CoreV1Api(api_server.api)
    attempts: list[TimeoutError] = []

    async def timeout_list(self: k8s.CoreV1Api, _namespace: str, **_kwargs: Any):
        error = TimeoutError(f"injected PVC list timeout {len(attempts) + 1}")
        attempts.append(error)
        raise error

    monkeypatch.setattr(k8s.CoreV1Api, "list_namespaced_persistent_volume_claim", timeout_list)
    stopped = threading.Event()
    with pytest.raises(TimeoutError) as caught:
        await block_storage._list_claims(core, "workspace-test", stopped)

    assert len(attempts) == block_storage._CLAIM_LIST_ATTEMPTS
    assert caught.value is attempts[-1]

    stopped.set()
    assert await block_storage._list_claims(core, "workspace-test", stopped) is None
    assert len(attempts) == block_storage._CLAIM_LIST_ATTEMPTS

    stop_after_error_calls = 0
    stopped.clear()

    async def timeout_and_stop(self: k8s.CoreV1Api, _namespace: str, **_kwargs: Any):
        nonlocal stop_after_error_calls
        stop_after_error_calls += 1
        stopped.set()
        raise TimeoutError("injected PVC list timeout during stop")

    monkeypatch.setattr(k8s.CoreV1Api, "list_namespaced_persistent_volume_claim", timeout_and_stop)
    assert await block_storage._list_claims(core, "workspace-test", stopped) is None
    assert stop_after_error_calls == 1

    started = asyncio.Event()
    cancellation_calls = 0
    stopped.clear()

    async def hanging_list(self: k8s.CoreV1Api, _namespace: str, **_kwargs: Any):
        nonlocal cancellation_calls
        cancellation_calls += 1
        started.set()
        await asyncio.Future()

    monkeypatch.setattr(k8s.CoreV1Api, "list_namespaced_persistent_volume_claim", hanging_list)
    task = asyncio.create_task(block_storage._list_claims(core, "workspace-test", stopped))
    await started.wait()
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    assert cancellation_calls == 1


async def test_forbidden_claim_list_is_not_retried(
    tmp_path: Path, workspace: tuple[k8s.CoreV1Api, Cluster], monkeypatch: pytest.MonkeyPatch
) -> None:
    _, cluster = workspace
    list_calls = 0

    async def forbidden_list(self: k8s.CoreV1Api, *args: Any, **kwargs: Any):
        nonlocal list_calls
        list_calls += 1
        raise ApiException(status=403, reason="Forbidden")

    monkeypatch.setattr(k8s.CoreV1Api, "list_namespaced_persistent_volume_claim", forbidden_list)
    with (
        BlockStorage(tmp_path) as storage,
        pytest.raises(ApiException) as caught,
        storage.provisioning(cluster, node_name="test-node"),
    ):
        pytest.fail("provisioner swallowed a forbidden PVC list")

    assert caught.value.status == 403
    assert list_calls == 1


async def test_worker_failure_reaches_the_fixture_owner(
    tmp_path: Path, workspace: tuple[k8s.CoreV1Api, Cluster]
) -> None:
    core, cluster = workspace
    claim = workspace_claim("unsupported")
    claim.spec.volume_mode = "Filesystem"
    await core.create_namespaced_persistent_volume_claim(cluster.namespace, claim)
    with BlockStorage(tmp_path) as storage:
        with (
            pytest.raises(ValueError, match="unsupported workspace claim"),
            storage.provisioning(cluster, node_name="test-node"),
        ):
            pytest.fail("provisioner accepted an unsupported workspace claim")
        assert not (await core.list_persistent_volume()).items


if __name__ == "__main__":
    pytest_bazel.main()
