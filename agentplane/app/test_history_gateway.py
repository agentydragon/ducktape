"""The app's Session Dispatcher and History Service path against authenticated gRPC peers."""

from uuid import UUID, uuid4

import httpx
import pytest_bazel
from google.protobuf.json_format import MessageToDict

from agentplane.app.testing.client import Client
from agentplane.app.testing.history import SessionHistory
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    accepted_session,
    admitted,
    create_and_wait,
)
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.env.e2e.testing import launches
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.harness_host import harness_host_pb2
from agentplane.history_service.api import history_service_pb2
from agentplane.proto import command_pb2, session_pb2
from agentplane.testing.retry import assertion_attempts
from agentplane.testing.scripted_model import ScriptedModel, Text

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//asyncpg
# gazelle:include_dep @pypi//grpcio


# gazelle:include_dep //agentplane/app/testing:integration_fixtures
# gazelle:include_dep //agentplane/testing:runtime_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures", "agentplane.testing.runtime_fixtures")


async def test_production_bridge_reads_runner_history_across_gateway_restarts(
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    environment_control: EnvironmentControlClient,
    session_dispatcher: SessionDispatcherClient,
    event_logs: SessionHistory,
    http: httpx.AsyncClient,
    runner: RunningRunner,
    spec: session_pb2.SessionSpec,
    model: ScriptedModel,
) -> None:
    session = await Client(http).create_session(
        uuid4(),
        environment_uid=environment.uid,
        identity_uid=environment.execution_identity_uid,
        overrides=MessageToDict(spec),
    )
    await accepted_session(session_dispatcher, UUID(session.session_id))
    (runner_session,) = await environment_control.runner(environment.destination).list_sessions()
    assert runner_session.session_id == session.session_id
    async for attempt in assertion_attempts(timeout=10, interval=0.05):
        with attempt:
            attached = await runner.history_snapshot(session.session_id)
            assert launches.PLATFORM_INSTRUCTIONS in attached.spec.instructions
    session_id = UUID(session.session_id)
    runner_client = environment_control.runner(environment.destination)
    status = await runner_client.status()
    assert not status.processes
    (dormant,) = [row for row in await runner_client.list_sessions() if row.session_id == str(session_id)]
    assert dormant.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    assert not dormant.active_turn_id
    first = command_pb2.Command(command_id="remote-first", submit_input=command_pb2.SubmitInput(text="first"))
    receipt = await admitted(
        session_dispatcher,
        await session_dispatcher.submit_input(str(session_id), first.command_id, first.submit_input.text),
    )
    assert receipt.admission.event.command_admitted.command == first
    # The runner receipt can arrive before the independent app archive copy.
    async for attempt in assertion_attempts(timeout=10, interval=0.05):
        with attempt:
            assert receipt.admission in await event_logs.events(session_id, limit=1000)
    await model.reply(await model.request(), Text("FIRST"))
    async for attempt in assertion_attempts(timeout=10, interval=0.05):
        with attempt:
            first_turn = await runner.history_entries(str(session_id))
            assert any(entry.event.WhichOneof("observation") == "turn_completed" for entry in first_turn)
    summary = await event_logs.reader.get_session_summary(str(session_id))
    assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE
    active = await runner_client.status()
    (active_session,) = [row for row in await runner_client.list_sessions() if row.session_id == str(session_id)]
    assert active_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    assert len(active.processes) == 1
    starts = [entry for entry in first_turn if entry.event.WhichOneof("observation") == "harness_started"]
    assert starts[-1].event.harness_started.resumed is False
    await runner.restart()
    await gateway_service.environment_service.wait_for_runner(environment_control, environment)
    stopped = await runner_client.status()
    assert not stopped.processes
    (stopped_session,) = [row for row in await runner_client.list_sessions() if row.session_id == str(session_id)]
    assert stopped_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    assert not stopped_session.active_turn_id
    second = command_pb2.Command(command_id="remote-second", submit_input=command_pb2.SubmitInput(text="second"))
    next_receipt = await admitted(
        session_dispatcher,
        await session_dispatcher.submit_input(str(session_id), second.command_id, second.submit_input.text),
    )
    assert next_receipt.admission.cursor > receipt.admission.cursor
    assert next_receipt.admission.origin.source_id == receipt.admission.origin.source_id
    await model.reply(await model.request(), Text("SECOND"))
    async for attempt in assertion_attempts(timeout=10, interval=0.05):
        with attempt:
            history_entries = await runner.history_entries(str(session_id))
            starts = [entry for entry in history_entries if entry.event.WhichOneof("observation") == "harness_started"]
            assert len(starts) == 2
            assert starts[0].event.harness_started.resumed is False
            assert starts[1].event.harness_started.resumed is True
            second_turn = [
                entry
                for entry in history_entries
                if entry.event.WhichOneof("observation") == "turn_completed"
                and entry.cursor > next_receipt.admission.cursor
            ]
            assert second_turn
    resumed = await runner_client.status()
    (resumed_session,) = [row for row in await runner_client.list_sessions() if row.session_id == str(session_id)]
    assert resumed_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    assert len(resumed.processes) == 1
    await runner.restart()
    await gateway_service.environment_service.wait_for_runner(environment_control, environment)
    async for attempt in assertion_attempts(timeout=15, interval=0.1):
        with attempt:
            history_entries = await runner.history_entries(str(session_id))
            archived = await event_logs.events(session_id, limit=1000)
            assert archived == history_entries
            assert any(entry.event.HasField("harness_exited") for entry in archived)


async def test_runtime_proxy_is_independent_of_dispatcher_during_brief_environments_restart(
    environment: EnvironmentCluster,
    environment_control: EnvironmentControlClient,
    gateway_service: DispatcherProcess,
    runner: RunningRunner,
) -> None:
    assert await environment_control.runner(environment.destination).list_sessions() == []
    await gateway_service.stop()
    assert await environment_control.runner(environment.destination).list_sessions() == []

    async def check_proxy_available() -> None:
        assert runner.process.exit_code is None
        assert await environment_control.runner(environment.destination).list_sessions() == []

    await gateway_service.environment_service.restart(while_stopped=check_proxy_available)
    await gateway_service.environment_service.wait_for_runner(environment_control, environment)
    assert await environment_control.runner(environment.destination).list_sessions() == []


async def test_dispatcher_resumes_a_dormant_session_and_proxy_reports_it(
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    environment_control: EnvironmentControlClient,
    session_dispatcher: SessionDispatcherClient,
    runner: RunningRunner,
    spec: session_pb2.SessionSpec,
    model: ScriptedModel,
) -> None:
    session_id = await create_and_wait(session_dispatcher, spec, environment.execution_identity)
    await admitted(session_dispatcher, await session_dispatcher.submit_input(session_id, "first", "hi"))
    await model.reply(await model.request(), Text("hello"))
    client = environment_control.runner(environment.destination)
    async for attempt in assertion_attempts(timeout=10, interval=0.05):
        with attempt:
            (summary,) = await client.list_sessions()
            assert summary.session_id == session_id
            assert not summary.active_turn_id
    status = await client.status()
    (active,) = [row for row in await client.list_sessions() if row.session_id == session_id]
    assert active.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    assert len(status.processes) == 1
    # This exercises orderly runner shutdown and recovery. Killing the harness
    # directly is a process-loss failure, which is reported as FAILED.
    await runner.restart()
    await gateway_service.environment_service.wait_for_runner(environment_control, environment)
    async for attempt in assertion_attempts(timeout=10, interval=0.05):
        with attempt:
            (summary,) = await client.list_sessions()
            assert summary.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    status = await client.status()
    assert not status.processes
    (dormant,) = [row for row in await client.list_sessions() if row.session_id == session_id]
    assert dormant.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    assert not dormant.active_turn_id

    receipt = await admitted(
        session_dispatcher, await session_dispatcher.submit_input(session_id, "wake-on-input", "again")
    )
    assert receipt.admission.event.command_admitted.command.command_id == "wake-on-input"
    await model.reply(await model.request(), Text("resumed"))
    async for attempt in assertion_attempts(timeout=10, interval=0.05):
        with attempt:
            entries = await runner.history_entries(session_id)
            starts = [entry for entry in entries if entry.event.WhichOneof("observation") == "harness_started"]
            assert len(starts) == 2
            assert starts[0].event.harness_started.resumed is False
            assert starts[1].event.harness_started.resumed is True
            assert any(
                entry.event.WhichOneof("observation") == "turn_completed" and entry.cursor > receipt.admission.cursor
                for entry in entries
            )
    status = await client.status()
    (resumed,) = [row for row in await client.list_sessions() if row.session_id == session_id]
    assert resumed.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    assert len(status.processes) == 1
    summaries = await client.list_sessions()
    assert [summary.session_id for summary in summaries] == [str(session_id)]


if __name__ == "__main__":
    pytest_bazel.main()
