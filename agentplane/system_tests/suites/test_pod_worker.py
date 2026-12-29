"""Worker-local reuse and the boundary after a failed guest deletion."""

import asyncio
import json
from collections.abc import AsyncIterator
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from pathlib import Path
from typing import cast
from unittest.mock import create_autospec

import pytest
import pytest_bazel

from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import session_pb2
from agentplane.system_tests.driver import scenario
from agentplane.system_tests.driver.case_batch import Case, CaseBatch
from agentplane.system_tests.driver.cleanup import CleanupError
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Environments
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.suites.pod_worker import Worker

# gazelle:include_dep @pypi//protobuf


@pytest.mark.parametrize("delete_fails", [False, True], ids=["reuse", "failed-deletion"])
async def test_worker_reuse_and_fresh_case_ownership(monkeypatch: pytest.MonkeyPatch, delete_fails: bool) -> None:
    created: list[environment_service_pb2.EnvironmentDescriptor] = []
    deleted: list[str] = []
    client = create_autospec(Client, instance=True)
    client.get_environment.side_effect = lambda target: next(view for view in created if view == target)

    @asynccontextmanager
    async def resources(*args: object, **kwargs: object) -> AsyncIterator[tuple[Client, Environments]]:
        owned: list[str] = []

        async def create(name: str) -> environment_service_pb2.EnvironmentDescriptor:
            view = environment_service_pb2.EnvironmentDescriptor()
            view.name = name
            view.uid = f"uid-{len(created)}"
            view.kubernetes_diagnostics.pod.uid = f"pod-{len(created)}"
            created.append(view)
            owned.append(view.uid)
            return view

        try:
            yield client, create
        finally:
            deleted.extend(owned)
            if owned and delete_fails:
                raise RuntimeError("guest deletion failed")

    monkeypatch.setattr(scenario, "open_resources", resources)

    def worker_scope() -> AbstractAsyncContextManager[Worker]:
        return Worker.open(cast(Cluster, object()), "", "", ScriptedUpstream(), cast(SessionDispatcherClient, object()))

    original: environment_service_pb2.EnvironmentDescriptor | None = None

    async def reused(worker: Worker) -> None:
        nonlocal original
        async with worker.reused_environment() as case:
            if original is None:
                original = case.environment
            assert case.environment is original

    async def fresh(worker: Worker) -> None:
        async with worker.fresh_environments() as case:
            assert original is not None
            assert original.uid in deleted
            await case.environments("fresh")

    async def after(worker: Worker) -> None:
        async with worker.reused_environment() as case:
            assert original is not None
            assert case.environment.uid != original.uid

    cases = {
        "first": Case("first", reused),
        "second": Case("second", reused),
        "fresh": Case("fresh", fresh),
        "after": Case("after", after),
    }

    async def failed_batch() -> None:
        async with CaseBatch.running(cases, limit=1, worker_scope=worker_scope) as batch:
            assert (await batch.result("first")).error is None
            assert (await batch.result("second")).error is None
            assert isinstance((await batch.result("after")).error, ExceptionGroup)

    if delete_fails:
        with pytest.raises(ExceptionGroup) as aborted:
            await failed_batch()
        assert aborted.value.subgroup(CleanupError) is not None
        assert len(created) == 1
    else:
        async with CaseBatch.running(cases, limit=1, worker_scope=worker_scope) as batch:
            for name in cases:
                assert (await batch.result(name)).error is None
        assert len(created) == 3
    assert deleted == [view.uid for view in created]
    client.runtime_diagnostics.assert_not_called()
    client.session_views.assert_not_called()


@pytest.mark.parametrize("reuse", [False, True], ids=["delegation", "reused"])
async def test_case_deadline_captures_live_environments_before_deletion(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, reuse: bool
) -> None:
    monkeypatch.setenv("TEST_UNDECLARED_OUTPUTS_DIR", str(tmp_path))
    snapshots = {}

    @asynccontextmanager
    async def resources(*args: object, **kwargs: object) -> AsyncIterator[tuple[Client, Environments]]:
        client = create_autospec(Client, instance=True)
        client.opened_environment_uids = set()
        client.get_environment.side_effect = lambda target: target
        client.runtime_diagnostics.return_value = session_pb2.GetStatusResponse(environment_runtime_boot_id="boot")
        client.session_views.side_effect = RuntimeError("unavailable")

        async def create(name: str) -> environment_service_pb2.EnvironmentDescriptor:
            client.opened_environment_uids.add(name)
            view = environment_service_pb2.EnvironmentDescriptor(name=name, uid=name)
            view.kubernetes_diagnostics.pod.uid = f"pod-{name}"
            return view

        try:
            yield client, create
        finally:
            for uid in client.opened_environment_uids:
                snapshots[uid] = json.loads((tmp_path / f"pod-interrupted-{uid}.json").read_text())

    monkeypatch.setattr(scenario, "open_resources", resources)
    expected: set[str] = set()

    async def expire(worker: Worker) -> None:
        async with asyncio.timeout(None) as deadline:

            async def miss_request() -> None:
                deadline.reschedule(asyncio.get_running_loop().time())
                await asyncio.Event().wait()

            if reuse:
                async with worker.reused_environment() as shared:
                    expected.add(shared.environment.uid)
                    await miss_request()
            else:
                async with worker.fresh_environments() as fresh:
                    for name in ("delegator", "worker"):
                        expected.add((await fresh.environments(name)).uid)
                    await miss_request()

    async with Worker.open(
        cast(Cluster, object()), "", "", ScriptedUpstream(), cast(SessionDispatcherClient, object())
    ) as worker:
        with pytest.raises(TimeoutError):
            await expire(worker)

    assert snapshots.keys() == expected
    for uid, snapshot in snapshots.items():
        assert snapshot["environment_uid"] == uid
        assert snapshot["runtime"]["environment_runtime_boot_id"] == "boot"
        assert snapshot["sessions_error"] == "RuntimeError"


if __name__ == "__main__":
    pytest_bazel.main()
