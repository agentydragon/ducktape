"""The generated Runner client against the Go runner and both native harnesses."""

import asyncio
import shlex
from collections.abc import Callable
from pathlib import Path
from uuid import UUID, uuid4

import grpc
import pytest
import pytest_bazel
from more_itertools import one

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient, EnvironmentRunner
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    admitted,
    create_and_wait,
)
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.env.e2e.testing import events, launches
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.grpc.calls import ServiceError
from agentplane.harness_host import harness_host_pb2
from agentplane.history_service.testing.fixtures import workload_policy_controllers
from agentplane.history_service.testing.go_service import wait_for_history_session, wait_for_history_snapshot
from agentplane.net.peertls.config import HISTORY_SERVICE_URI, SESSIONS_URI
from agentplane.proto import command_pb2, event_log_pb2, session_pb2
from agentplane.proto.identity_pb2 import EnvironmentDestination, Identity
from agentplane.testing.retry import assertion_attempts
from agentplane.testing.scripted_model import ScriptedModel, Text

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep //agentplane/controlplane/session_dispatcher:runner_client_fixtures
pytest_plugins = ("agentplane.controlplane.session_dispatcher.runner_client_fixtures",)


policy_controllers = workload_policy_controllers(SESSIONS_URI, HISTORY_SERVICE_URI)


@pytest.fixture
def remote(environment_control: EnvironmentControlClient, runner: RunningRunner) -> EnvironmentControlClient:
    """The app-authenticated Runner client routed through the deployed Go Gateway."""
    return environment_control


async def inspect(runner: EnvironmentRunner, session_id: str) -> harness_host_pb2.Session:
    return one(session for session in await runner.list_sessions() if session.session_id == session_id)


async def history_snapshot(runner: RunningRunner, session_id: str) -> session_pb2.Attached:
    return await runner.history_snapshot(session_id)


async def create_session(
    dispatcher: SessionDispatcherClient,
    runner: EnvironmentRunner,
    *,
    identity: Identity,
    session_id: UUID,
    spec: session_pb2.SessionSpec,
    setup_script: str | None = None,
) -> harness_host_pb2.Session:
    await create_and_wait(dispatcher, spec, identity, session_id=str(session_id), setup_script=setup_script)
    return await inspect(runner, str(session_id))


async def rejected_opening(
    dispatcher: SessionDispatcherClient, spec: session_pb2.SessionSpec, *, identity: Identity
) -> None:
    session_id = str(uuid4())
    await dispatcher.unary(
        dispatcher.stub.CreateSession,
        session_dispatcher_pb2.CreateSessionRequest(session_id=session_id, identity_uid=identity.uid, spec=spec),
    )
    # Native validation is a delivery outcome after durable Dispatcher admission.
    async for attempt in assertion_attempts(timeout=30, interval=0.1, reraise=True):
        with attempt:
            session = await dispatcher.get_session(session_id)
            assert session.status.materialization == session_dispatcher_pb2.SessionStatus.MATERIALIZATION_FAILED, (
                session
            )


async def submit_input(
    dispatcher: SessionDispatcherClient,
    destination: EnvironmentDestination,
    session_id: str,
    command: command_pb2.Command,
) -> event_log_pb2.EventEntry:
    assert command.WhichOneof("operation") == "submit_input"
    dispatch = await dispatcher.submit_input(session_id, command.command_id, command.submit_input.text)
    return (await admitted(dispatcher, dispatch)).admission


async def complete_turn(
    dispatcher: SessionDispatcherClient,
    local: RunningRunner,
    destination: EnvironmentDestination,
    model: ScriptedModel,
    session_id: str,
    command_id: str,
) -> list[event_log_pb2.EventEntry]:
    command = command_pb2.Command(command_id=command_id, submit_input=command_pb2.SubmitInput(text="Reply: GRPC_OK"))
    receipt = await submit_input(dispatcher, destination, session_id, command)
    assert receipt.event.command_admitted.command == command
    assert receipt.origin.source_id
    assert receipt.origin.sequence > 0
    # Neither admission nor exact receipt replay waits for model completion.
    assert await submit_input(dispatcher, destination, session_id, command) == receipt
    request = await model.request()
    assert launches.PLATFORM_INSTRUCTIONS in request.system_text
    assert "Test task guidance." in request.system_text
    assert f"Your Session ID is: {session_id}" in request.system_text
    assert destination.target.uid not in request.system_text
    await model.reply(request, Text("GRPC_OK"))
    entries = await wait_for_entries(
        local, session_id, receipt.cursor - 1, lambda rows: any(events.turn_completed(row) for row in rows)
    )
    assert events.of_kind(entries, "command_admitted") == [receipt]
    assert any(
        command.command_id in e.event.harness_user_message_confirmed.origin_command_ids
        for e in events.of_kind(entries, "harness_user_message_confirmed")
    )
    return entries


async def wait_for_entries(
    runner: RunningRunner, session_id: str, after: int, complete: Callable[[list[event_log_pb2.EventEntry]], bool]
) -> list[event_log_pb2.EventEntry]:
    """Wait for committed entries through History's authenticated reader and change watch."""
    entries: list[event_log_pb2.EventEntry] = []
    cursor = after
    watch = None
    try:
        async with asyncio.timeout(20):
            while True:
                try:
                    current = await runner.history.read_session_events(session_id, after_cursor=0, limit=1)
                except ServiceError as error:
                    if error.code != grpc.StatusCode.NOT_FOUND:
                        raise
                    await wait_for_history_session(runner.history, session_id)
                    continue
                # A control response can name an admission cursor before History commits it.
                # Start the raw watch from the current History prefix and filter older events below.
                cursor = min(cursor, current.last_cursor)
                new_entries = await runner.history_entries(session_id, cursor)
                entries.extend(entry for entry in new_entries if entry.cursor > after)
                if complete(entries):
                    return entries
                if new_entries:
                    cursor = new_entries[-1].cursor
                if watch is None:
                    watch = runner.history.follow_session(session_id=session_id, after_cursor=cursor)
                try:
                    changed = await anext(watch)
                except StopAsyncIteration:
                    await watch.aclose()
                    watch = None
                    continue
                if changed.HasField("reconnect_required"):
                    await watch.aclose()
                    watch = None
                    continue
                if changed.HasField("caught_up") and changed.through_cursor <= cursor:
                    continue
    finally:
        if watch is not None:
            await watch.aclose()


async def test_launch_delivery_and_restart_preserve_evidence_and_configuration(
    remote: EnvironmentControlClient,
    session_dispatcher: SessionDispatcherClient,
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
    workspace: Path,
    runner: RunningRunner,
) -> None:
    setup_marker = workspace / "setup-runs"
    spec.instructions = "Test task guidance."
    setup_started_marker = workspace / "setup-started"
    setup_release_marker = workspace / "setup-release"
    setup_script = (
        f"printf started > {shlex.quote(str(setup_started_marker))}; "
        f"while [ ! -e {shlex.quote(str(setup_release_marker))} ]; do sleep 0.01; done; "
        f"printf S >> {shlex.quote(str(setup_marker))}"
    )
    destination = remote.runner(environment.destination)
    requested = uuid4()
    created = await create_session(
        session_dispatcher,
        destination,
        identity=environment.execution_identity,
        session_id=requested,
        spec=spec,
        setup_script=setup_script,
    )
    session = created.session_id
    assert not (await destination.status()).processes
    async for attempt in assertion_attempts(timeout=15, interval=0.05, reraise=True):
        with attempt:
            assert setup_started_marker.exists()
    opened = await inspect(destination, session)
    assert opened.environment_hosted.setup == session_pb2.SETUP_STATE_RUNNING
    status = await destination.status()
    assert not status.processes
    assert opened.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    setup_release_marker.touch()
    async for attempt in assertion_attempts(timeout=15, interval=0.05, reraise=True):
        with attempt:
            opened = await inspect(destination, session)
            assert opened.environment_hosted.setup == session_pb2.SETUP_STATE_SUCCEEDED
    assert opened.environment_hosted.setup == session_pb2.SETUP_STATE_SUCCEEDED
    # Setup completion and the first History announcement are independent wakeups.
    await wait_for_history_session(runner.history, session)
    attached = await wait_for_history_snapshot(runner.history, session, timeout_s=10)
    assert session in attached.spec.instructions
    assert (
        await create_session(
            session_dispatcher,
            destination,
            identity=environment.execution_identity,
            session_id=requested,
            spec=spec,
            setup_script=setup_script,
        )
    ).session_id == session
    assert (await history_snapshot(runner, session)).spec == attached.spec
    assert (await inspect(destination, session)).environment_hosted.setup == session_pb2.SETUP_STATE_SUCCEEDED
    # Dispatcher refuses a retry whose spec differs from the recorded opening.
    different_spec = session_pb2.SessionSpec()
    different_spec.CopyFrom(spec)
    different_spec.instructions = "Different task"
    with pytest.raises(ServiceError) as refused:
        await create_session(
            session_dispatcher,
            destination,
            identity=environment.execution_identity,
            session_id=requested,
            spec=different_spec,
            setup_script=setup_script,
        )
    assert refused.value.code == grpc.StatusCode.ALREADY_EXISTS
    assert setup_marker.read_text() == "S"
    status = await destination.status()
    assert not status.processes
    dormant = await inspect(destination, session)
    assert dormant.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    entries = await complete_turn(session_dispatcher, runner, environment.destination, model, session, str(uuid4()))
    (started,) = events.of_kind(entries, "harness_started")
    assert not started.event.harness_started.resumed
    active = await destination.status()
    assert len(active.processes) == 1
    assert session in active.processes[0].assigned_session_ids
    active_session = await inspect(destination, session)
    assert active_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    await runner.restart()
    await gateway_service.environment_service.wait_for_runner(remote, environment)
    stopped_entries = await wait_for_entries(
        runner, session, entries[-1].cursor, lambda tail: any(events.kind(entry) == "harness_exited" for entry in tail)
    )
    stopped_host_session = await inspect(destination, session)
    assert stopped_host_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    stopped = await destination.status()
    assert not stopped.processes
    stopped_snapshot = await history_snapshot(runner, session)
    assert stopped_snapshot.spec == attached.spec
    assert stopped_snapshot.last_cursor >= stopped_entries[-1].cursor
    resumed_entries = await complete_turn(
        session_dispatcher, runner, environment.destination, model, session, str(uuid4())
    )
    destination = remote.runner(environment.destination)
    resumed_starts = events.of_kind(resumed_entries, "harness_started")
    assert len(resumed_starts) == 1
    assert resumed_starts[0].event.harness_started.resumed
    resumed = await destination.status()
    assert len(resumed.processes) == 1
    assert session in resumed.processes[0].assigned_session_ids
    resumed_host_session = await inspect(destination, session)
    assert resumed_host_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    resumed_snapshot = await history_snapshot(runner, session)
    assert resumed_snapshot.spec == attached.spec
    assert resumed_snapshot.last_cursor >= resumed_entries[-1].cursor
    invalid_spec = session_pb2.SessionSpec()
    invalid_spec.CopyFrom(spec)
    invalid_spec.model = ""
    await rejected_opening(session_dispatcher, invalid_spec, identity=environment.execution_identity)
    assert [summary.session_id for summary in await destination.list_sessions()] == [session]
    assert setup_marker.read_text() == "S"


async def test_failed_setup_reports_command_failure(
    remote: EnvironmentControlClient,
    environment: EnvironmentCluster,
    runner: RunningRunner,
    spec: session_pb2.SessionSpec,
    session_dispatcher: SessionDispatcherClient,
) -> None:
    destination = remote.runner(environment.destination)
    created = await create_session(
        session_dispatcher,
        destination,
        identity=environment.execution_identity,
        session_id=uuid4(),
        spec=spec,
        setup_script="exit 42",
    )
    async for attempt in assertion_attempts(timeout=15, interval=0.05, reraise=True):
        with attempt:
            opened = await inspect(destination, created.session_id)
            assert opened.environment_hosted.setup != session_pb2.SETUP_STATE_RUNNING
    assert opened.environment_hosted.setup == session_pb2.SETUP_STATE_FAILED
    command = str(uuid4())
    receipt = await submit_input(
        session_dispatcher,
        environment.destination,
        created.session_id,
        command_pb2.Command(command_id=command, submit_input=command_pb2.SubmitInput(text="not run")),
    )
    assert receipt.event.HasField("command_admitted")
    failures = await wait_for_entries(
        runner,
        created.session_id,
        receipt.cursor,
        lambda entries: any(events.kind(entry) == "command_failed" for entry in entries),
    )
    (failure,) = [entry for entry in failures if events.kind(entry) == "command_failed"]
    assert failure.event.command_failed.command_id == command
    assert "setup" in failure.event.command_failed.reason


if __name__ == "__main__":
    pytest_bazel.main()
