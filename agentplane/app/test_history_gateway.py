"""The app's Runner Gateway and History Service path against authenticated gRPC peers."""

from uuid import UUID, uuid4

import httpx
import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict, ParseDict
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.app.testing.history import SessionHistory
from agentplane.env.e2e.testing import launches
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.grpc.calls import ServiceError
from agentplane.harness_host import harness_host_pb2
from agentplane.history_service.api.history import history_service_pb2
from agentplane.proto import command_pb2, identity_pb2, session_pb2
from agentplane.sandboxes.testing.kubernetes import SANDBOX, SandboxCluster
from agentplane.session_dispatcher.client import SandboxControlClient
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient, accepted_session, admitted
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.testing.scripted_model import ScriptedModel, Text

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//asyncpg
# gazelle:include_dep @pypi//grpcio


# gazelle:include_dep //agentplane/app/testing:integration_fixtures
# gazelle:include_dep //agentplane/app/testing:runtime_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures", "agentplane.app.testing.runtime_fixtures")


def _exact_session_spec(spec: session_pb2.SessionSpec, sandbox: str, sandbox_uid: str) -> session_pb2.SessionSpec:
    exact = session_pb2.SessionSpec()
    exact.CopyFrom(spec)
    if exact.placement.WhichOneof("kind") != "environment_hosted":
        raise ValueError("History gateway tests require an environment-hosted Session")
    exact.placement.environment_hosted.environment.name = sandbox
    exact.placement.environment_hosted.environment.uid = sandbox_uid
    return exact


async def test_production_bridge_reads_runner_history_across_gateway_restarts(
    sandbox: SandboxCluster,
    gateway_service: DispatcherProcess,
    sandbox_control: SandboxControlClient,
    session_dispatcher: SessionDispatcherClient,
    event_logs: SessionHistory,
    http: httpx.AsyncClient,
    runner: RunningRunner,
    spec: session_pb2.SessionSpec,
    model: ScriptedModel,
) -> None:
    exact_spec = _exact_session_spec(spec, SANDBOX, sandbox.uid)
    response = await http.post(
        f"/sandboxes/{SANDBOX}/sessions",
        json={
            "session_id": str(uuid4()),
            "sandbox_uid": sandbox.uid,
            "identity_name": sandbox.execution_identity_name,
            "spec": MessageToDict(exact_spec),
        },
    )
    assert response.status_code == 201, response.text
    session = ParseDict(response.json(), session_dispatcher_pb2.Session())
    await accepted_session(session_dispatcher, UUID(session.session_id))
    (runner_session,) = await sandbox_control.runner(sandbox.destination).list_sessions()
    assert runner_session.session_id == session.session_id
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            attached = await runner.history_snapshot(session.session_id)
            assert launches.PLATFORM_INSTRUCTIONS in attached.spec.instructions
    thread = UUID(session.session_id)
    runner_client = sandbox_control.runner(sandbox.destination)
    status = await runner_client.status()
    assert not status.processes
    (dormant,) = [row for row in await runner_client.list_sessions() if row.session_id == str(thread)]
    assert dormant.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    assert not dormant.active_turn_id
    first = command_pb2.Command(command_id="remote-first", submit_input=command_pb2.SubmitInput(text="first"))
    receipt = await admitted(
        session_dispatcher,
        (
            await session_dispatcher.unary(
                session_dispatcher.stub.SubmitInput,
                session_dispatcher_pb2.SubmitInputRequest(
                    command_id=first.command_id,
                    session_id=str(thread),
                    expected_sandbox_uid=sandbox.uid,
                    text=first.submit_input.text,
                ),
            )
        ).dispatch,
    )
    assert receipt.admission.event.command_admitted.command == first
    # The runner receipt can arrive before the independent app archive copy.
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            assert receipt.admission in await event_logs.events(thread, limit=1000)
    await model.reply(await model.request(), Text("FIRST"))
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            first_turn = await runner.history_entries(str(thread))
            assert any(entry.event.WhichOneof("observation") == "turn_completed" for entry in first_turn)
    summary = await event_logs.reader.get_session_summary(str(thread))
    assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE
    active = await runner_client.status()
    (active_session,) = [row for row in await runner_client.list_sessions() if row.session_id == str(thread)]
    assert active_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    assert len(active.processes) == 1
    starts = [entry for entry in first_turn if entry.event.WhichOneof("observation") == "harness_started"]
    assert starts[-1].event.harness_started.resumed is False
    await runner.restart()
    await gateway_service.environment_service.wait_for_runner(sandbox_control, sandbox.destination)
    stopped = await runner_client.status()
    assert not stopped.processes
    (stopped_session,) = [row for row in await runner_client.list_sessions() if row.session_id == str(thread)]
    assert stopped_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    assert not stopped_session.active_turn_id
    second = command_pb2.Command(command_id="remote-second", submit_input=command_pb2.SubmitInput(text="second"))
    next_receipt = await admitted(
        session_dispatcher,
        (
            await session_dispatcher.unary(
                session_dispatcher.stub.SubmitInput,
                session_dispatcher_pb2.SubmitInputRequest(
                    command_id=second.command_id,
                    session_id=str(thread),
                    expected_sandbox_uid=sandbox.uid,
                    text=second.submit_input.text,
                ),
            )
        ).dispatch,
    )
    assert next_receipt.admission.cursor > receipt.admission.cursor
    assert next_receipt.admission.origin.source_id == receipt.admission.origin.source_id
    await model.reply(await model.request(), Text("SECOND"))
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            history_entries = await runner.history_entries(str(thread))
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
    (resumed_session,) = [row for row in await runner_client.list_sessions() if row.session_id == str(thread)]
    assert resumed_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    assert len(resumed.processes) == 1
    await runner.restart()
    await gateway_service.environment_service.wait_for_runner(sandbox_control, sandbox.destination)
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(15), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            history_entries = await runner.history_entries(str(thread))
            archived = await event_logs.events(thread, limit=1000)
            assert archived == history_entries
            assert any(entry.event.HasField("harness_exited") for entry in archived)


async def test_runtime_proxy_is_independent_of_dispatcher_and_never_bypasses_environments(
    sandbox: SandboxCluster,
    sandbox_control: SandboxControlClient,
    gateway_service: DispatcherProcess,
    runner: RunningRunner,
) -> None:
    assert await sandbox_control.runner(sandbox.destination).list_sessions() == []
    await gateway_service.stop()
    assert await sandbox_control.runner(sandbox.destination).list_sessions() == []

    async def check_proxy_unavailable() -> None:
        assert runner.process.exit_code is None
        client = gateway_service.environment_runtime_client(request_timeout_s=0.25)
        with pytest.raises((ServiceError, TimeoutError)):
            await client.runner(sandbox.destination).list_sessions()

    await gateway_service.environment_service.restart(while_stopped=check_proxy_unavailable)
    await gateway_service.environment_service.wait_for_runner(sandbox_control, sandbox.destination)
    assert await sandbox_control.runner(sandbox.destination).list_sessions() == []


async def test_dispatcher_resumes_a_dormant_session_and_proxy_reports_it(
    sandbox: SandboxCluster,
    gateway_service: DispatcherProcess,
    sandbox_control: SandboxControlClient,
    session_dispatcher: SessionDispatcherClient,
    runner: RunningRunner,
    spec: session_pb2.SessionSpec,
    model: ScriptedModel,
) -> None:
    session_id = str(uuid4())
    exact_spec = _exact_session_spec(spec, SANDBOX, sandbox.uid)
    await session_dispatcher.unary(
        session_dispatcher.stub.CreateSession,
        session_dispatcher_pb2.CreateSessionRequest(
            session_id=session_id,
            spec=exact_spec,
            identity=identity_pb2.Identity(name=sandbox.execution_identity_name, uid=sandbox.execution_identity_uid),
        ),
    )
    await accepted_session(session_dispatcher, UUID(session_id))
    await admitted(
        session_dispatcher, await session_dispatcher.submit_input(session_id, "first", SANDBOX, sandbox.uid, "hi")
    )
    await model.reply(await model.request(), Text("hello"))
    client = sandbox_control.runner(sandbox.destination)
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
    ):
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
    await gateway_service.environment_service.wait_for_runner(sandbox_control, sandbox.destination)
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            (summary,) = await client.list_sessions()
            assert summary.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    status = await client.status()
    assert not status.processes
    (dormant,) = [row for row in await client.list_sessions() if row.session_id == session_id]
    assert dormant.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    assert not dormant.active_turn_id

    receipt = await admitted(
        session_dispatcher,
        (
            await session_dispatcher.unary(
                session_dispatcher.stub.SubmitInput,
                session_dispatcher_pb2.SubmitInputRequest(
                    session_id=session_id, command_id="wake-on-input", expected_sandbox_uid=sandbox.uid, text="again"
                ),
            )
        ).dispatch,
    )
    assert receipt.admission.event.command_admitted.command.command_id == "wake-on-input"
    await model.reply(await model.request(), Text("resumed"))
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
    ):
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
