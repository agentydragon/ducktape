"""A central sampler killed mid-turn with live executor work: its successor settles that work once and continues."""

import json
from collections.abc import Callable
from pathlib import Path
from uuid import UUID

import pytest_bazel

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import admitted, create_and_wait
from agentplane.env.native.codex.testing.responses_sse import Message, response_stream
from agentplane.harness_host import harness_host_pb2
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.fixtures import workload_policy_controllers
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.proto import event_pb2
from agentplane.sampler.api import sampler_pb2
from agentplane.sampler.gateway_stack import (
    GatewayStack,
    assert_history_ready,
    capture_sampler_failure,
    cell_blocks,
    send_cell,
)
from agentplane.sampler.testing import create_request, follow_until, turn_completed, wait_for_command
from agentplane.sampler.testing_store import end_lease

# The generated stubs resolve protobuf's own stubs through direct deps.
# gazelle:include_dep @pypi//protobuf
pytest_plugins = ("agentplane.sampler.gateway_stack",)

policy_controllers = workload_policy_controllers(HISTORY_SERVICE_URI)

MODEL = "test-model"
TURN, NEXT_TURN = "crash-turn", "next-turn"
# The process appends a line here each time it starts.
EFFECTS = "crash-effects"


def _progress(
    kind: event_pb2.ExecutionProgress.Kind, phase: event_pb2.ExecutionProgress.Phase
) -> Callable[[event_pb2.Event], bool]:
    return lambda event: (
        event.HasField("execution_progress")
        and event.execution_progress.kind == kind
        and event.execution_progress.phase == phase
    )


async def _host_session(stack: GatewayStack, session_id: str) -> harness_host_pb2.Session:
    listed: harness_host_pb2.ListSessionsResponse = await stack.sampler.harness_host.ListSessions(
        harness_host_pb2.ListSessionsRequest(), timeout=10
    )
    (session,) = [session for session in listed.sessions if session.session_id == session_id]
    return session


async def test_sampler_crash_settles_live_work_once_and_continues_the_turn(
    sandbox: EnvironmentCluster, gateway_stack: GatewayStack, tmp_path: Path
) -> None:
    stack = gateway_stack
    workspace = tmp_path / "workspace"
    workspace.mkdir()
    request = create_request(workspace)
    request.spec.placement.central_sampler_v1.executor_environment.name = sandbox.name
    request.spec.placement.central_sampler_v1.executor_environment.uid = sandbox.uid
    session_id = request.session_id
    await create_and_wait(stack.dispatcher, request.spec, sandbox.execution_identity, session_id=session_id)
    await admitted(
        stack.dispatcher,
        await stack.dispatcher.submit_input(session_id, TURN, "Start an executor process and keep this turn active."),
    )
    async with capture_sampler_failure(stack.store, session_id):
        await send_cell(
            await stack.endpoint.next(),
            "live-cell",
            '// @exec: {"yield_time_ms": 1}\n'
            f"let result = await tools.exec_command({{cmd: {json.dumps(f'echo started >> {EFFECTS}; sleep 300')}, "
            "yield_time_ms: 1});\n"
            "while (result.session_id !== undefined) {\n"
            "  result = await tools.write_stdin({session_id: result.session_id, yield_time_ms: 300000});\n"
            "}\n"
            "text(result.output);",
        )
        await follow_until(
            stack.sampler,
            session_id,
            _progress(event_pb2.ExecutionProgress.KIND_PROCESS, event_pb2.ExecutionProgress.PHASE_RUNNING),
            timeout_s=30,
        )
        # The yielded cell's continuation stays unanswered: the sampler dies with this provider request open.
        continuation = await stack.endpoint.next_after_cold_tool()
        assert "Script running with cell ID" in cell_blocks(continuation, "live-cell")[0]
        assert (await _host_session(stack, session_id)).active_turn_id == TURN
        summary = await stack.history.folded(UUID(session_id), (await stack.store.get_session(session_id)).cursor)
        assert summary.attached.active_turn_id == TURN, summary
        prefix = list(
            (await stack.history.reader.read_session_events(session_id, limit=summary.committed_cursor)).entries
        )
        (confirmed,) = [
            entry
            for entry in prefix
            if entry.event.HasField("harness_user_message_confirmed")
            and TURN in entry.event.harness_user_message_confirmed.origin_command_ids
        ]
        (started,) = [entry for entry in prefix if entry.event.HasField("turn_started")]
        assert confirmed.cursor < started.cursor

        async def while_stopped() -> None:
            await continuation.wait_client_closed()
            # End the dead owner's lease instead of sitting it out; the successor claims the Session on start.
            await end_lease(stack.store, session_id)

        # The JavaScript host dies with the sampler; the executor and its process stay up.
        await stack.sampler.crash(while_stopped=while_stopped)
        async with await stack.endpoint.next_after_cold_tool() as exchange:
            await exchange.send(
                *response_stream([Message("The sampler changed; the process outcome is unknown.")], model=MODEL).events
            )
        assert (await turn_completed(stack.sampler, session_id, TURN, timeout_s=20)).status == (
            event_pb2.TURN_STATUS_COMPLETED
        )
        summary = await stack.history.folded(UUID(session_id), (await stack.store.get_session(session_id)).cursor)
        assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE, summary
        assert not summary.attached.active_turn_id, summary
        assert summary.last_turn_status == event_pb2.TURN_STATUS_COMPLETED, summary
        retained = list((await stack.history.reader.read_session_events(session_id, limit=1000)).entries)
        assert retained[: len(prefix)] == prefix
        assert [entry.cursor for entry in retained] == sorted({entry.cursor for entry in retained})
        assert len({(entry.origin.source_id, entry.origin.sequence) for entry in retained}) == len(retained)
        assert not [entry for entry in retained if entry.event.HasField("command_failed")]
        (completed,) = [entry for entry in retained if entry.event.HasField("turn_completed")]
        (reconciled,) = [
            entry
            for entry in retained
            if _progress(event_pb2.ExecutionProgress.KIND_CODE_HOST_LOSS, event_pb2.ExecutionProgress.PHASE_COMMITTED)(
                entry.event
            )
        ]
        for kind in (event_pb2.ExecutionProgress.KIND_CELL, event_pb2.ExecutionProgress.KIND_PROCESS):
            (abandoned,) = [
                entry for entry in retained if _progress(kind, event_pb2.ExecutionProgress.PHASE_ABANDONED)(entry.event)
            ]
            assert prefix[-1].cursor < abandoned.cursor < reconciled.cursor < completed.cursor

        await admitted(
            stack.dispatcher,
            await stack.dispatcher.submit_input(
                session_id, NEXT_TURN, "Read the process marker without starting the earlier command again."
            ),
        )
        await send_cell(
            await stack.endpoint.next(),
            "read-effects",
            f"text((await tools.exec_command({{cmd: {json.dumps(f'cat {EFFECTS}')}}})).output);",
        )
        async with await stack.endpoint.next_after_cold_tool() as exchange:
            read = "\n".join(cell_blocks(exchange, "read-effects"))
            await exchange.send(
                *response_stream([Message("The next input ran on the same executor.")], model=MODEL).events
            )
        assert read.startswith("Script completed"), read
        assert read.count("started") == 1, read
        assert (await turn_completed(stack.sampler, session_id, NEXT_TURN, timeout_s=20)).status == (
            event_pb2.TURN_STATUS_COMPLETED
        )
        for command_id in (TURN, NEXT_TURN):
            await wait_for_command(stack.store, session_id, command_id, sampler_pb2.COMMAND_OUTCOME_APPLIED)
        session = await stack.store.get_session(session_id)
        assert not session.blocked
        await assert_history_ready(stack.history, session_id, session.cursor)
        retained = list((await stack.history.reader.read_session_events(session_id, limit=1000)).entries)
        assert not [entry for entry in retained if entry.event.HasField("command_failed")]
        assert [
            command_id
            for entry in retained
            if entry.event.HasField("harness_user_message_confirmed")
            for command_id in entry.event.harness_user_message_confirmed.origin_command_ids
        ] == [TURN, NEXT_TURN]
        host = await _host_session(stack, session_id)
        assert not host.central_sampler_v1.HasField("blocked"), host
        assert not host.active_turn_id, host
        assert host.pending_commands == 0, host


if __name__ == "__main__":
    pytest_bazel.main()
