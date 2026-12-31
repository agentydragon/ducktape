"""Environment lifecycle helpers wait for authoritative state and bound cleanup."""

import asyncio
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from typing import cast
from unittest.mock import AsyncMock, call, create_autospec
from uuid import uuid4

import httpx
import pytest
import pytest_bazel
from opentelemetry import trace

from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.proto import identity_pb2

# gazelle:include_dep @pypi//protobuf
from agentplane.system_tests.driver import app_environment
from agentplane.system_tests.driver.app_environment import EnvironmentNotReadyError, suspend_and_delete
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Backend
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient
from agentplane.system_tests.driver.runtime_kind import RunnerCredentialKind
from agentplane.system_tests.vm import app_readiness, boot_rcu, launcher_topology


def _environment(
    name: str, uid: str, *, ready: bool, operating_mode: str = "OPERATING_MODE_RUNNING", pod_uid: str | None = None
) -> environment_service_pb2.EnvironmentDescriptor:
    view = environment_service_pb2.EnvironmentDescriptor(
        name=name,
        uid=uid,
        observed_state=environment_service_pb2.EnvironmentObservedState(
            operating_mode=operating_mode,
            readiness=environment_service_pb2.Readiness(
                state=environment_service_pb2.READINESS_STATE_READY
                if ready
                else environment_service_pb2.READINESS_STATE_NOT_READY
            ),
        ),
    )
    if pod_uid is not None:
        view.kubernetes_diagnostics.pod.CopyFrom(
            environment_service_pb2.EnvironmentPod(name=f"virt-launcher-{name}", namespace="test", uid=pod_uid)
        )
    return view


def test_launch_transitions_preserve_controller_nanoseconds_and_pod_events() -> None:
    view = _environment("worker", "uid", ready=True, pod_uid="pod-uid")
    ready = view.observed_state.conditions.add(type="Ready", status="True")
    ready.last_transition_time.FromNanoseconds(1_800_000_000_000_000_001)
    view.observed_state.conditions.add(type="NoTimestamp", status="True")
    view.observed_state.conditions.add(type="Pending", status="False").last_transition_time.FromSeconds(1)
    view.kubernetes_diagnostics.pod.status.update(
        {"conditions": [{"type": "Scheduled", "status": "True", "lastTransitionTime": "1970-01-01T00:00:02Z"}]}
    )
    span = create_autospec(trace.Span, instance=True)
    app_environment.record_launch_transitions(span, view)
    assert span.add_event.call_args_list == [
        call("environment.Ready", timestamp=1_800_000_000_000_000_001),
        call("pod.Scheduled", timestamp=2_000_000_000),
    ]


async def _inventory(
    *snapshots: list[environment_service_pb2.EnvironmentDescriptor],
) -> AsyncIterator[list[environment_service_pb2.EnvironmentDescriptor]]:
    for snapshot in snapshots:
        yield snapshot


def _bind_runner_kind(view: environment_service_pb2.EnvironmentDescriptor, kind: RunnerCredentialKind) -> None:
    view.observed_state.runner_credential_kind = str(kind)


def _target(name: str, uid: str) -> identity_pb2.EnvironmentTarget:
    return identity_pb2.EnvironmentTarget(name=name, uid=uid)


def _create_targets(client: Client, *names: str) -> list[identity_pb2.EnvironmentTarget]:
    created = [_target(name, str(uuid4())) for name in names]
    cast(AsyncMock, client.create_environment).side_effect = created
    return created


def _ready_for_targets(
    *expected: identity_pb2.EnvironmentTarget,
) -> Callable[[Client, identity_pb2.EnvironmentTarget], Awaitable[environment_service_pb2.EnvironmentDescriptor]]:
    async def ready(
        _client: Client, target: identity_pb2.EnvironmentTarget
    ) -> environment_service_pb2.EnvironmentDescriptor:
        assert target in expected
        view = _environment(target.name, target.uid, ready=True)
        _bind_runner_kind(view, RunnerCredentialKind.POD)
        return view

    return ready


@pytest.fixture
def cluster() -> Cluster:
    access = create_autospec(Cluster, instance=True)
    access.namespace = "test"
    access.kubectl.side_effect = RuntimeError("test diagnostics unavailable")
    return cast(Cluster, access)


@pytest.fixture(autouse=True)
def identity_scope(monkeypatch: pytest.MonkeyPatch) -> None:
    async def fake_create_identity(_cluster: Cluster, name: str, _policy_sets: list[str]) -> dict[str, str]:
        return {"namespace": "test", "name": name, "uid": f"identity-{name}"}

    async def fake_delete_identity(_cluster: Cluster, _identity: dict[str, str]) -> None:
        return None

    async def fake_create_spec(
        _cluster: Cluster, backend: Backend, *, identity_uid: str
    ) -> environment_service_pb2.EnvironmentSpec:
        return backend.spec

    monkeypatch.setattr(app_environment, "create_spec", fake_create_spec)
    monkeypatch.setattr(app_environment, "create_scenario_identity", fake_create_identity)
    monkeypatch.setattr(app_environment, "delete_scenario_identity", fake_delete_identity)


async def test_readiness_accepts_an_already_ready_environment_from_initial_inventory() -> None:
    client = create_autospec(Client, instance=True)
    view = _environment("readiness-test", str(uuid4()), ready=True)
    closed = False

    async def snapshots() -> AsyncIterator[list[environment_service_pb2.EnvironmentDescriptor]]:
        nonlocal closed
        try:
            yield [view]
        finally:
            closed = True

    client.environment_snapshots.return_value = snapshots()

    assert await app_environment.wait_until_running(client, view) is view

    client.environment_snapshots.assert_called_once_with()
    assert closed


async def test_readiness_waits_for_a_later_ready_snapshot() -> None:
    client = create_autospec(Client, instance=True)
    uid = str(uuid4())
    ready = _environment("readiness-test", uid, ready=True)
    not_ready = _environment("readiness-test", uid, ready=False)
    suspended_ready_condition = _environment(
        "readiness-test", uid, ready=True, operating_mode="OPERATING_MODE_SUSPENDED"
    )

    client.environment_snapshots.return_value = _inventory([suspended_ready_condition], [not_ready], [ready])

    assert await app_environment.wait_until_running(client, ready) is ready


async def test_readiness_propagates_a_lost_inventory_source() -> None:
    client = create_autospec(Client, instance=True)

    async def snapshots() -> AsyncIterator[list[environment_service_pb2.EnvironmentDescriptor]]:
        yield []
        raise RuntimeError("environment watch source failed")

    client.environment_snapshots.return_value = snapshots()
    with pytest.raises(RuntimeError, match="source failed"):
        await app_environment.wait_until_running(client, _target("readiness-test", str(uuid4())))


async def test_readiness_rejects_a_replaced_environment_incarnation() -> None:
    client = create_autospec(Client, instance=True)
    expected_uid = str(uuid4())
    replacement = _environment("readiness-test", str(uuid4()), ready=True)
    expected = identity_pb2.EnvironmentTarget(name="readiness-test", uid=expected_uid)

    client.environment_snapshots.return_value = _inventory([replacement])

    with pytest.raises(EnvironmentNotReadyError, match="has been replaced"):
        await app_environment.wait_until_running(client, expected)


async def test_readiness_timeout_closes_the_watch(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(app_environment, "ENVIRONMENT_READY_SECONDS", 0.01)
    client = create_autospec(Client, instance=True)
    view = _environment("readiness-test", str(uuid4()), ready=False)
    closed = False

    async def snapshots() -> AsyncIterator[list[environment_service_pb2.EnvironmentDescriptor]]:
        nonlocal closed
        try:
            yield [view]
            await asyncio.Event().wait()
        finally:
            closed = True

    client.environment_snapshots.return_value = snapshots()

    with pytest.raises(EnvironmentNotReadyError) as raised:
        await app_environment.wait_until_running(client, view)

    assert isinstance(raised.value.__cause__, TimeoutError)
    assert raised.value.last_view is view
    assert closed


async def test_readiness_reports_last_view_when_inventory_ends_before_ready() -> None:
    client = create_autospec(Client, instance=True)
    view = _environment("readiness-test", str(uuid4()), ready=False)
    client.environment_snapshots.return_value = _inventory([], [view])

    with pytest.raises(EnvironmentNotReadyError, match="inventory stream ended") as raised:
        await app_environment.wait_until_running(client, view)

    assert raised.value.last_view is view


@pytest.fixture
def find_environment(monkeypatch: pytest.MonkeyPatch) -> AsyncMock:
    environment = create_autospec(EnvironmentServiceClient, instance=True)
    environment.find_environment.return_value = None

    @asynccontextmanager
    async def connect(cluster: Cluster) -> AsyncIterator[EnvironmentServiceClient]:
        yield environment

    monkeypatch.setattr(app_environment, "native_environment_client", connect)
    return cast(AsyncMock, environment.find_environment)


async def test_cleanup_waits_for_effective_suspension_and_actual_deletion(
    cluster: Cluster, find_environment: AsyncMock
) -> None:
    client = create_autospec(Client, instance=True)
    uid = str(uuid4())
    closed = False
    deletion_observed = False

    async def snapshots() -> AsyncIterator[list[environment_service_pb2.EnvironmentDescriptor]]:
        nonlocal closed, deletion_observed
        try:
            for mode, stage in [
                ("OPERATING_MODE_RUNNING", ""),
                ("OPERATING_MODE_SUSPENDED", "Quiescing"),
                ("OPERATING_MODE_SUSPENDED", "Stopped"),
            ]:
                client.delete_environment.assert_not_awaited()
                view = _environment("owned-test-environment", uid, ready=False, operating_mode=mode)
                view.observed_state.stop_stage = stage
                yield [view]
            client.delete_environment.assert_awaited_once_with(
                identity_pb2.EnvironmentTarget(name="owned-test-environment", uid=uid)
            )
            deletion_observed = True
            yield []
        finally:
            closed = True

    client.environment_snapshots.return_value = snapshots()
    # The caller-scoped Environment watch can remove an item before the controller removes its record.
    find_environment.side_effect = [_environment("owned-test-environment", uid, ready=False), None]

    await suspend_and_delete(cluster, client, "owned-test-environment", uid)
    assert find_environment.await_args_list == [call("owned-test-environment")] * 2

    assert client.mock_calls == [
        call.suspend_environment(identity_pb2.EnvironmentTarget(name="owned-test-environment", uid=uid)),
        call.environment_snapshots(),
        call.delete_environment(identity_pb2.EnvironmentTarget(name="owned-test-environment", uid=uid)),
    ]
    assert closed
    assert deletion_observed


async def test_cleanup_repeats_uid_scoped_suspend_after_unavailable(
    cluster: Cluster, find_environment: AsyncMock
) -> None:
    client = create_autospec(Client, instance=True)
    target = _target("owned-test-environment", str(uuid4()))
    request = httpx.Request("POST", "https://app.test.invalid/SuspendEnvironment")
    unavailable = httpx.HTTPStatusError("unavailable", request=request, response=httpx.Response(503, request=request))
    client.suspend_environment.side_effect = [unavailable, None]
    client.environment_snapshots.return_value = _inventory(
        [_environment(target.name, target.uid, ready=False, operating_mode="OPERATING_MODE_SUSPENDED")], []
    )

    await suspend_and_delete(cluster, client, target.name, target.uid)
    assert client.suspend_environment.await_args_list == [call(target), call(target)]
    client.delete_environment.assert_awaited_once_with(target)


async def test_cleanup_propagates_suspend_refusal(cluster: Cluster) -> None:
    client = create_autospec(Client, instance=True)
    target = _target("owned-test-environment", str(uuid4()))
    request = httpx.Request("POST", "https://app.test.invalid/SuspendEnvironment")
    client.suspend_environment.side_effect = httpx.HTTPStatusError(
        "forbidden", request=request, response=httpx.Response(403, request=request)
    )

    with pytest.raises(httpx.HTTPStatusError, match="forbidden"):
        await suspend_and_delete(cluster, client, target.name, target.uid)
    client.suspend_environment.assert_awaited_once_with(target)
    client.environment_snapshots.assert_not_called()
    client.delete_environment.assert_not_awaited()


async def test_cleanup_fences_replacement_after_inventory_removal(
    cluster: Cluster, find_environment: AsyncMock
) -> None:
    client = create_autospec(Client, instance=True)
    uid = str(uuid4())

    client.environment_snapshots.return_value = _inventory(
        [_environment("owned-test-environment", uid, ready=False, operating_mode="OPERATING_MODE_SUSPENDED")], []
    )
    find_environment.return_value = _environment("owned-test-environment", str(uuid4()), ready=False)
    with pytest.raises(EnvironmentNotReadyError, match="has been replaced"):
        await suspend_and_delete(cluster, client, "owned-test-environment", uid)
    client.delete_environment.assert_awaited_once_with(_target("owned-test-environment", uid))


async def test_cleanup_does_not_delete_a_replacement_environment(cluster: Cluster) -> None:
    client = create_autospec(Client, instance=True)

    client.environment_snapshots.return_value = _inventory(
        [_environment("owned-test-environment", str(uuid4()), ready=False, operating_mode="OPERATING_MODE_SUSPENDED")]
    )
    with pytest.raises(EnvironmentNotReadyError, match="has been replaced"):
        await suspend_and_delete(cluster, client, "owned-test-environment", str(uuid4()))
    client.delete_environment.assert_not_awaited()


async def test_cleanup_bounds_a_watch_that_stops_making_progress(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(app_environment, "ENVIRONMENT_READY_SECONDS", 0.01)
    client = create_autospec(Client, instance=True)
    closed = False

    async def snapshots() -> AsyncIterator[list[environment_service_pb2.EnvironmentDescriptor]]:
        nonlocal closed
        try:
            yield []
            await asyncio.Event().wait()
        finally:
            closed = True

    client.environment_snapshots.return_value = snapshots()
    with pytest.raises(TimeoutError):
        await suspend_and_delete(cluster, client, "owned-test-environment", str(uuid4()))
    client.delete_environment.assert_not_awaited()
    assert closed


async def test_cleanup_does_not_retry_an_authorization_refusal_or_delete(cluster: Cluster) -> None:
    client = create_autospec(Client, instance=True)
    request = httpx.Request("GET", "https://app.test.invalid/environments/owned-test-environment")
    refused = httpx.HTTPStatusError("read refused", request=request, response=httpx.Response(403, request=request))

    async def snapshots() -> AsyncIterator[list[environment_service_pb2.EnvironmentDescriptor]]:
        raise refused
        yield  # pragma: no cover

    client.environment_snapshots.return_value = snapshots()

    with pytest.raises(httpx.HTTPStatusError):
        await suspend_and_delete(cluster, client, "owned-test-environment", str(uuid4()))

    client.environment_snapshots.assert_called_once()
    client.delete_environment.assert_not_awaited()


_OWNER_NAMES = ("owned-0", "owned-1")


@pytest.fixture
def ready_pair_client(monkeypatch: pytest.MonkeyPatch) -> Client:
    client = create_autospec(Client, instance=True)
    targets = _create_targets(client, *_OWNER_NAMES)
    monkeypatch.setattr(app_environment, "wait_until_running", _ready_for_targets(*targets))
    return cast(Client, client)


async def _release_ready_pair(cluster: Cluster, client: Client) -> None:
    async with app_environment.environment_scope(cluster, client, trace.get_tracer(__name__)) as create:
        for name in _OWNER_NAMES:
            await create(name)


async def test_scope_releases_owned_environments_concurrently(
    cluster: Cluster, ready_pair_client: Client, monkeypatch: pytest.MonkeyPatch
) -> None:
    started: set[str] = set()
    all_started = asyncio.Event()
    release = asyncio.Event()
    finished: set[str] = set()

    async def delete(_cluster: Cluster, _client: Client, name: str, _uid: object) -> None:
        started.add(name)
        if started == set(_OWNER_NAMES):
            all_started.set()
        await release.wait()
        finished.add(name)

    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    closing = asyncio.create_task(_release_ready_pair(cluster, ready_pair_client))
    try:
        await asyncio.wait_for(all_started.wait(), timeout=5)
    except TimeoutError:
        release.set()
        await closing
        raise
    release.set()
    await closing
    assert started == set(_OWNER_NAMES)
    assert finished == set(_OWNER_NAMES)


async def test_scope_drains_other_owners_when_one_cleanup_fails(
    cluster: Cluster, ready_pair_client: Client, monkeypatch: pytest.MonkeyPatch
) -> None:
    started: set[str] = set()
    peer_started = asyncio.Event()
    release_peer = asyncio.Event()
    failed_owner = asyncio.Event()
    finished: set[str] = set()

    async def delete(_cluster: Cluster, _client: Client, name: str, _uid: object) -> None:
        started.add(name)
        if name == "owned-1":
            await peer_started.wait()
            failed_owner.set()
            raise RuntimeError("test cleanup failure")
        peer_started.set()
        await release_peer.wait()
        finished.add(name)

    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    closing = asyncio.create_task(_release_ready_pair(cluster, ready_pair_client))
    try:
        await asyncio.wait_for(failed_owner.wait(), timeout=5)
    except TimeoutError:
        release_peer.set()
        await closing
        raise
    assert not closing.done()
    release_peer.set()
    with pytest.raises(RuntimeError, match="test cleanup failure"):
        await closing
    assert started == set(_OWNER_NAMES)
    assert finished == {"owned-0"}


async def test_scope_preserves_multiple_cleanup_failures(
    cluster: Cluster, ready_pair_client: Client, monkeypatch: pytest.MonkeyPatch
) -> None:
    started: set[str] = set()
    all_started = asyncio.Event()
    release = asyncio.Event()

    async def delete(_cluster: Cluster, _client: Client, name: str, _uid: object) -> None:
        started.add(name)
        if started == set(_OWNER_NAMES):
            all_started.set()
        await release.wait()
        failure = RuntimeError(f"{name} cleanup failure")
        failure.add_note(f"{name} cleanup diagnostic")
        raise failure

    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    closing = asyncio.create_task(_release_ready_pair(cluster, ready_pair_client))
    try:
        await asyncio.wait_for(all_started.wait(), timeout=5)
    except TimeoutError:
        release.set()
        await closing
        raise
    assert not closing.done()
    release.set()
    with pytest.raises(ExceptionGroup, match="Environment cleanup failed") as raised:
        await closing
    assert started == set(_OWNER_NAMES)
    assert len(raised.value.exceptions) == 2
    assert {str(error) for error in raised.value.exceptions} == {"owned-0 cleanup failure", "owned-1 cleanup failure"}
    assert {note for error in raised.value.exceptions for note in error.__notes__} == {
        "owned-0 cleanup diagnostic",
        "owned-1 cleanup diagnostic",
    }


async def test_scope_keeps_scenario_error_when_environment_and_identity_cleanup_fail(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "owned")
    monkeypatch.setattr(app_environment, "wait_until_running", _ready_for_targets(created))
    scenario_error = AssertionError("scenario failure")
    events: list[str] = []

    async def fail_environment_cleanup(_cluster: Cluster, _client: Client, name: str, uid: object) -> None:
        assert (name, uid) == (created.name, created.uid)
        events.append("environment cleanup")
        raise RuntimeError("environment cleanup failure")

    async def fail_identity_cleanup(_cluster: Cluster, identity: dict[str, str]) -> None:
        assert identity["name"] == "owned"
        events.append("identity cleanup")
        raise RuntimeError("identity cleanup failure")

    monkeypatch.setattr(app_environment, "suspend_and_delete", fail_environment_cleanup)
    monkeypatch.setattr(app_environment, "delete_scenario_identity", fail_identity_cleanup)

    async def failing_scenario() -> None:
        async with app_environment.environment_scope(cluster, client, trace.get_tracer(__name__)) as create:
            await create("owned")
            raise scenario_error

    with pytest.raises(AssertionError, match="scenario failure") as raised:
        await failing_scenario()

    assert raised.value is scenario_error
    assert raised.value.__notes__ == [
        "Environment cleanup also failed (RuntimeError).",
        "Scenario Identity cleanup also failed (RuntimeError).",
    ]
    assert events == ["environment cleanup", "identity cleanup"]


async def test_scope_cleans_failed_boot_and_preserves_its_error(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "failed-boot")
    cleanup: list[tuple[str, object]] = []

    async def not_ready(
        _client: Client, target: identity_pb2.EnvironmentTarget
    ) -> environment_service_pb2.EnvironmentDescriptor:
        assert target == created
        raise RuntimeError("boot did not become ready")

    async def delete(_cluster: Cluster, _client: Client, name: str, uid: object) -> None:
        cleanup.append((name, uid))

    monkeypatch.setattr(app_environment, "wait_until_running", not_ready)
    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    with pytest.raises(RuntimeError, match="boot did not become ready"):
        async with app_environment.environment_scope(cluster, client, trace.get_tracer(__name__)) as create:
            await create("failed-boot")
    assert cleanup == [(created.name, created.uid)]


async def test_scope_selects_vm_validation_from_controller_binding(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "custom-vm")
    view = _environment(created.name, created.uid, ready=True, pod_uid="launcher-pod-uid")
    _bind_runner_kind(view, RunnerCredentialKind.VM)
    monkeypatch.setattr(app_environment, "wait_until_running", AsyncMock(return_value=view))
    admitted = AsyncMock()
    monkeypatch.setattr(launcher_topology, "assert_admitted_launcher_topology", admitted)
    monkeypatch.setattr(app_environment, "suspend_and_delete", AsyncMock())

    async with app_environment.environment_scope(cluster, client, trace.NoOpTracer(), vm=app_readiness) as create:
        assert await create("custom-vm") is view

    admitted.assert_awaited_once_with(cluster, created.name, created.uid, view.kubernetes_diagnostics.pod)


async def test_pod_scope_rejects_unexpected_vm_and_releases_it(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "unexpected-vm")
    view = _environment(created.name, created.uid, ready=True, pod_uid="launcher-pod-uid")
    _bind_runner_kind(view, RunnerCredentialKind.VM)
    monkeypatch.setattr(app_environment, "wait_until_running", AsyncMock(return_value=view))
    delete = AsyncMock()
    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    with pytest.raises(EnvironmentNotReadyError, match="Pod-only scope received a VM binding"):
        async with app_environment.environment_scope(cluster, client, trace.NoOpTracer()) as create:
            await create(created.name)

    delete.assert_awaited_once_with(cluster, client, created.name, created.uid)


async def test_scope_does_not_select_vm_validation_for_pod(cluster: Cluster, monkeypatch: pytest.MonkeyPatch) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "ordinary-pod")
    view = _environment(created.name, created.uid, ready=True)
    _bind_runner_kind(view, RunnerCredentialKind.POD)
    monkeypatch.setattr(app_environment, "wait_until_running", AsyncMock(return_value=view))
    admitted = AsyncMock()
    monkeypatch.setattr(launcher_topology, "assert_admitted_launcher_topology", admitted)
    monkeypatch.setattr(app_environment, "suspend_and_delete", AsyncMock())

    async with app_environment.environment_scope(cluster, client, trace.NoOpTracer(), vm=app_readiness) as create:
        assert await create("ordinary-pod") is view

    admitted.assert_not_awaited()


async def test_scope_rejects_ready_view_without_runner_binding(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "unbound-ready")
    view = _environment(created.name, created.uid, ready=True)
    monkeypatch.setattr(app_environment, "wait_until_running", AsyncMock(return_value=view))
    monkeypatch.setattr(app_environment, "suspend_and_delete", AsyncMock())

    with pytest.raises(EnvironmentNotReadyError, match="without a runner credential binding"):
        async with app_environment.environment_scope(cluster, client, trace.NoOpTracer(), vm=app_readiness) as create:
            await create("unbound-ready")


async def test_scope_rejects_malformed_ready_runner_binding(cluster: Cluster, monkeypatch: pytest.MonkeyPatch) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "malformed-ready")
    view = _environment(created.name, created.uid, ready=True)
    view.observed_state.runner_credential_kind = "unsupported"
    monkeypatch.setattr(app_environment, "wait_until_running", AsyncMock(return_value=view))
    monkeypatch.setattr(app_environment, "suspend_and_delete", AsyncMock())

    with pytest.raises(ValueError, match="unknown runner credential kind"):
        async with app_environment.environment_scope(cluster, client, trace.NoOpTracer(), vm=app_readiness) as create:
            await create("malformed-ready")


async def test_scope_captures_failed_vm_before_suspend_and_preserves_readiness_error(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "failed-vm")
    view = _environment(created.name, created.uid, ready=False, pod_uid=str(uuid4()))
    _bind_runner_kind(view, RunnerCredentialKind.VM)
    readiness_error = EnvironmentNotReadyError("VM did not reach Ready", last_view=view)
    events: list[str] = []

    def capture(
        failed_view: environment_service_pb2.EnvironmentDescriptor, artifact_root: object, *, namespace: str
    ) -> object:
        assert namespace == cluster.namespace == "test"
        assert failed_view is view
        events.append("capture")
        raise RuntimeError("/proc snapshot unavailable")

    async def delete(_cluster: Cluster, _client: Client, name: str, uid: str) -> None:
        assert (name, uid) == (created.name, created.uid)
        events.append("suspend-delete")

    readiness = AsyncMock(side_effect=readiness_error)
    monkeypatch.setattr(app_environment, "wait_until_running", readiness)
    monkeypatch.setattr(boot_rcu, "capture_readiness_failure", capture)
    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    with pytest.raises(EnvironmentNotReadyError, match="did not reach Ready") as raised:
        async with app_environment.environment_scope(cluster, client, trace.NoOpTracer(), vm=app_readiness) as create:
            await create(created.name)

    readiness.assert_awaited_once_with(client, created)
    assert raised.value is readiness_error
    assert events == ["capture", "suspend-delete"]
    assert any("Passive host QEMU readiness snapshot failed" in note for note in raised.value.__notes__)


async def test_scope_skips_capture_when_readiness_view_has_a_replacement_uid(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "failed-vm")
    replacement = _environment(created.name, str(uuid4()), ready=False, pod_uid=str(uuid4()))
    _bind_runner_kind(replacement, RunnerCredentialKind.VM)
    readiness_error = EnvironmentNotReadyError("VM was replaced", last_view=replacement)
    captures: list[str] = []

    def capture(view: environment_service_pb2.EnvironmentDescriptor, _artifact_root: object, *, namespace: str) -> None:
        captures.append(view.uid)

    async def delete(_cluster: Cluster, _client: Client, _name: str, _uid: str) -> None:
        return

    readiness = AsyncMock(side_effect=readiness_error)
    monkeypatch.setattr(app_environment, "wait_until_running", readiness)
    monkeypatch.setattr(boot_rcu, "capture_readiness_failure", capture)
    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    with pytest.raises(EnvironmentNotReadyError, match="VM was replaced") as raised:
        async with app_environment.environment_scope(cluster, client, trace.NoOpTracer(), vm=app_readiness) as create:
            await create("failed-vm")

    readiness.assert_awaited_once_with(client, created)
    assert raised.value is readiness_error
    assert replacement.uid != created.uid
    assert captures == []


async def test_scope_skips_capture_for_pod_failure_and_ready_vm(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = create_autospec(Client, instance=True)
    pod_target, vm_target = _create_targets(client, "failed-pod", "ready-vm")
    failed_pod = _environment(pod_target.name, pod_target.uid, ready=False, pod_uid=str(uuid4()))
    _bind_runner_kind(failed_pod, RunnerCredentialKind.POD)
    pod_error = EnvironmentNotReadyError("Pod did not reach Ready", last_view=failed_pod)
    ready_vm = _environment(vm_target.name, vm_target.uid, ready=True, pod_uid=str(uuid4()))
    _bind_runner_kind(ready_vm, RunnerCredentialKind.VM)
    captures: list[str] = []

    async def readiness(
        _client: Client, target: identity_pb2.EnvironmentTarget
    ) -> environment_service_pb2.EnvironmentDescriptor:
        if target.name == "failed-pod":
            raise pod_error
        return ready_vm

    def capture(view: environment_service_pb2.EnvironmentDescriptor, _artifact_root: object, *, namespace: str) -> None:
        captures.append(view.name)

    async def delete(_cluster: Cluster, _client: Client, _name: str, _uid: str) -> None:
        return

    async def admitted_launcher(*_args: object) -> None:
        return

    monkeypatch.setattr(app_environment, "wait_until_running", readiness)
    monkeypatch.setattr(boot_rcu, "capture_readiness_failure", capture)
    monkeypatch.setattr(launcher_topology, "assert_admitted_launcher_topology", admitted_launcher)
    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    async with app_environment.environment_scope(cluster, client, trace.NoOpTracer(), vm=app_readiness) as create:
        with pytest.raises(EnvironmentNotReadyError, match="Pod did not reach Ready"):
            await create("failed-pod")
        assert await create("ready-vm") is ready_vm

    assert captures == []


async def test_scope_keeps_generic_diagnostics_when_failed_readiness_has_no_binding(
    cluster: Cluster, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = create_autospec(Client, instance=True)
    [created] = _create_targets(client, "unbound-failure")
    view = _environment(created.name, created.uid, ready=False, pod_uid="launcher-pod-uid")
    readiness_error = EnvironmentNotReadyError("Environment did not reach Ready", last_view=view)
    diagnostic_views: list[environment_service_pb2.EnvironmentDescriptor | None] = []
    captures: list[environment_service_pb2.EnvironmentDescriptor] = []

    async def diagnostics(
        _cluster: Cluster,
        _client: Client,
        _name: str,
        _uid: str,
        views: list[environment_service_pb2.EnvironmentDescriptor] | None,
        *,
        stage: str,
    ) -> str:
        assert stage == "readiness"
        diagnostic_views.extend(views or [])
        return "generic-diagnostics.json"

    def capture(
        failed_view: environment_service_pb2.EnvironmentDescriptor, _artifact_root: object, *, namespace: str
    ) -> None:
        captures.append(failed_view)

    readiness = AsyncMock(side_effect=readiness_error)
    monkeypatch.setattr(app_environment, "wait_until_running", readiness)
    monkeypatch.setattr(app_environment, "_write_environment_diagnostics", diagnostics)
    monkeypatch.setattr(boot_rcu, "capture_readiness_failure", capture)
    monkeypatch.setattr(app_environment, "suspend_and_delete", AsyncMock())

    with pytest.raises(EnvironmentNotReadyError, match="did not reach Ready") as raised:
        async with app_environment.environment_scope(cluster, client, trace.NoOpTracer(), vm=app_readiness) as create:
            await create("unbound-failure")

    readiness.assert_awaited_once_with(client, created)
    assert raised.value is readiness_error
    assert diagnostic_views == [view]
    assert captures == []


async def test_scope_body_cancellation_waits_for_cleanup_and_keeps_failures(
    cluster: Cluster, ready_pair_client: Client, monkeypatch: pytest.MonkeyPatch
) -> None:
    body_started = asyncio.Event()
    cleanup_started = asyncio.Event()
    release = asyncio.Event()
    started: set[str] = set()
    finished: set[str] = set()

    async def delete(_cluster: Cluster, _client: Client, name: str, _uid: object) -> None:
        started.add(name)
        if started == set(_OWNER_NAMES):
            cleanup_started.set()
        await release.wait()
        if name == "owned-1":
            error = RuntimeError("test cleanup failure")
            error.add_note("test cleanup diagnostic")
            raise error
        finished.add(name)

    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    async def use_scope() -> None:
        async with app_environment.environment_scope(cluster, ready_pair_client, trace.get_tracer(__name__)) as create:
            for name in _OWNER_NAMES:
                await create(name)
            body_started.set()
            await asyncio.Event().wait()

    running = asyncio.create_task(use_scope())
    await body_started.wait()
    running.cancel("body cancellation")
    try:
        await asyncio.wait_for(cleanup_started.wait(), timeout=5)
    except TimeoutError:
        release.set()
        with pytest.raises(asyncio.CancelledError):
            await running
        raise
    assert not running.done()
    release.set()
    with pytest.raises(asyncio.CancelledError) as raised:
        await running
    assert str(raised.value) == "body cancellation"
    assert started == set(_OWNER_NAMES)
    assert finished == {"owned-0"}
    cleanup_error = raised.value.__cause__
    assert isinstance(cleanup_error, RuntimeError)
    assert str(cleanup_error) == "test cleanup failure"
    assert cleanup_error.__notes__ == ["test cleanup diagnostic"]


async def test_scope_cancellation_during_cleanup_waits_for_every_owner(
    cluster: Cluster, ready_pair_client: Client, monkeypatch: pytest.MonkeyPatch
) -> None:
    cleanup_started = asyncio.Event()
    release = asyncio.Event()
    started: set[str] = set()
    finished: set[str] = set()

    async def delete(_cluster: Cluster, _client: Client, name: str, _uid: object) -> None:
        started.add(name)
        if started == set(_OWNER_NAMES):
            cleanup_started.set()
        await release.wait()
        finished.add(name)

    monkeypatch.setattr(app_environment, "suspend_and_delete", delete)

    closing = asyncio.create_task(_release_ready_pair(cluster, ready_pair_client))
    try:
        await asyncio.wait_for(cleanup_started.wait(), timeout=5)
    except TimeoutError:
        release.set()
        await closing
        raise
    closing.cancel()
    release.set()
    with pytest.raises(asyncio.CancelledError):
        await closing
    assert started == set(_OWNER_NAMES)
    assert finished == set(_OWNER_NAMES)


if __name__ == "__main__":
    pytest_bazel.main()
