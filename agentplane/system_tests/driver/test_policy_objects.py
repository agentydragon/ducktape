"""Policy resource scope teardown survives repeated cancellation."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Awaitable, Callable, Mapping
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any

import pytest
import pytest_bazel

from agentplane.policy.api import policy_service_pb2
from agentplane.system_tests.driver import policy_objects
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.policy_objects import PolicyObjects


def _policy_manager(
    monkeypatch: pytest.MonkeyPatch, delete: Callable[[str, str], Awaitable[None]]
) -> list[tuple[str, ...]]:
    operations: list[tuple[str, ...]] = []

    class Manager:
        async def create_policy_set(
            self, name: str, spec: Mapping[str, Any], *, idempotency_key: str
        ) -> policy_service_pb2.PolicySet:
            assert spec == {"rules": []}
            assert idempotency_key
            operations.append(("create", name))
            result = policy_service_pb2.PolicySet()
            result.identity.name = name
            result.identity.uid = f"{name}-uid"
            return result

        async def delete_policy_set(self, name: str, *, record_uid: str) -> None:
            operations.append(("delete", name, record_uid))
            await delete(name, record_uid)

    @asynccontextmanager
    async def manager(_cluster: Cluster) -> AsyncIterator[Manager]:
        yield Manager()

    monkeypatch.setattr(policy_objects, "policy_manager_client", manager)
    return operations


async def test_policy_scope_finishes_deletion_before_propagating_cancellation(monkeypatch: pytest.MonkeyPatch) -> None:
    cluster = Cluster(Path("/unused/kubeconfig"), "test", ("kubectl",))
    resources_created = asyncio.Event()
    deleting = asyncio.Event()
    finish_deletion = asyncio.Event()
    deleted = asyncio.Event()

    async def delete(_name: str, _record_uid: str) -> None:
        deleting.set()
        await finish_deletion.wait()
        deleted.set()

    operations = _policy_manager(monkeypatch, delete)

    async def case() -> None:
        async with PolicyObjects(cluster) as policies:
            await policies.create_policy_set("test-policy", [])
            resources_created.set()
            await asyncio.Event().wait()

    task = asyncio.create_task(case())
    await resources_created.wait()
    task.cancel()
    await deleting.wait()
    task.cancel()

    cancellation_delivered = asyncio.get_running_loop().create_future()
    asyncio.get_running_loop().call_soon(cancellation_delivered.set_result, None)
    await cancellation_delivered
    assert not task.done()

    finish_deletion.set()
    with pytest.raises(asyncio.CancelledError):
        await task

    assert deleted.is_set()
    assert operations == [("create", "test-policy"), ("delete", "test-policy", "test-policy-uid")]


async def test_policy_scope_preserves_primary_failure_when_cleanup_fails(monkeypatch: pytest.MonkeyPatch) -> None:
    cluster = Cluster(Path("/unused/kubeconfig"), "test", ("kubectl",))
    original_error = ValueError("scenario failed")

    async def delete(_name: str, _record_uid: str) -> None:
        raise RuntimeError("sensitive cleanup details")

    _policy_manager(monkeypatch, delete)

    async def scenario() -> None:
        async with PolicyObjects(cluster) as policies:
            await policies.create_policy_set("test-policy", [])
            raise original_error

    with pytest.raises(ValueError, match="scenario failed") as raised:
        await scenario()

    assert raised.value is original_error
    assert raised.value.__notes__ == ["Policy resource cleanup also failed (ExceptionGroup of 1)."]
    assert "sensitive cleanup details" not in str(raised.value.__notes__)


async def test_policy_scope_attempts_all_deletions_and_aggregates_failures(monkeypatch: pytest.MonkeyPatch) -> None:
    cluster = Cluster(Path("/unused/kubeconfig"), "test", ("kubectl",))

    async def delete(name: str, _record_uid: str) -> None:
        if name in {"test-policy-a", "test-policy-c"}:
            raise RuntimeError(name)

    operations = _policy_manager(monkeypatch, delete)

    async def scenario() -> None:
        async with PolicyObjects(cluster) as policies:
            await policies.create_policy_set("test-policy-a", [])
            await policies.create_policy_set("test-policy-b", [])
            await policies.create_policy_set("test-policy-c", [])

    with pytest.raises(ExceptionGroup, match="Policy resource cleanup failed") as raised:
        await scenario()

    assert operations[3:] == [
        ("delete", "test-policy-c", "test-policy-c-uid"),
        ("delete", "test-policy-b", "test-policy-b-uid"),
        ("delete", "test-policy-a", "test-policy-a-uid"),
    ]
    assert [str(error) for error in raised.value.exceptions] == ["test-policy-c", "test-policy-a"]


if __name__ == "__main__":
    pytest_bazel.main()
