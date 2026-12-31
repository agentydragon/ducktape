"""Runtime proxy outages under a live central-sampler executor read: roll, crash, resume budget, exec-server loss."""

import asyncio
import json
import re
import shlex
from collections.abc import AsyncIterator
from contextlib import aclosing, asynccontextmanager
from dataclasses import dataclass
from itertools import count
from pathlib import Path
from typing import Literal
from uuid import UUID

import pytest
import pytest_bazel

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import admitted, create_and_wait
from agentplane.env.native.codex.testing.requests import InputMessage, ResponsesRequest
from agentplane.env.native.codex.testing.responses_sse import FunctionCall, Message, response_stream
from agentplane.env.native.testing.model_endpoint import ModelExchange
from agentplane.env.runtime.execution.testing.executor_companion import ExecutorCompanion
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.fixtures import workload_policy_controllers
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.proto import event_log_pb2, event_pb2
from agentplane.sampler.gateway_stack import (
    GatewayStack,
    assert_history_ready,
    capture_sampler_failure,
    cell_blocks,
    send_cell,
    session_events,
    turn_completed,
)
from agentplane.sampler.internal.executorintent import executor_intent_pb2
from agentplane.sampler.testing import Request, create_request, host_idle

# The generated stubs resolve protobuf's own stubs through direct deps.
# gazelle:include_dep @pypi//protobuf
pytest_plugins = ("agentplane.sampler.gateway_stack",)

policy_controllers = workload_policy_controllers(HISTORY_SERVICE_URI)

MODEL = "test-model"
FIRST_TURN = "outage-turn"
# The process appends a line here once per start; Code Mode's own host process never names it.
MARKER = "outage-marker"


@dataclass(frozen=True)
class LiveRead:
    """A model-facing process read in flight at the executor, waiting for its process to print."""

    session_id: str
    workspace: Path
    # The executor's process and the native session that runs it.
    process_id: str
    native_session_id: str
    # History cursor of the start cell's result; every later executor record belongs to the read or its recovery.
    cursor: int
    # Touching this file lets the process print `finished` and exit.
    release: Path


def _executor_request(entry: event_log_pb2.EventEntry) -> tuple[str, executor_intent_pb2.Request] | None:
    """The correlation ID and request of a whole executor intent dispatch record."""
    boundary = entry.event.boundary_record
    if not _whole_executor_record(entry, "dispatch"):
        return None
    return boundary.correlation_id, executor_intent_pb2.Request.FromString(boundary.payload)


def _executor_result(entry: event_log_pb2.EventEntry) -> tuple[str, executor_intent_pb2.Result] | None:
    """The correlation ID and result of a whole executor intent result record."""
    boundary = entry.event.boundary_record
    if not _whole_executor_record(entry, "result"):
        return None
    return boundary.correlation_id, executor_intent_pb2.Result.FromString(boundary.payload)


def _whole_executor_record(entry: event_log_pb2.EventEntry, direction: str) -> bool:
    boundary = entry.event.boundary_record
    return (
        entry.event.HasField("boundary_record")
        and boundary.boundary == "executor"
        and boundary.direction == direction
        and boundary.fragment_count == 1
    )


def _cell_result(entry: event_log_pb2.EventEntry) -> dict[str, object] | None:
    """The payload of a whole code-mode cell result record."""
    boundary = entry.event.boundary_record
    if not (
        entry.event.HasField("boundary_record")
        and boundary.boundary == "cell"
        and boundary.direction == "result"
        and boundary.fragment_count == 1
    ):
        return None
    result: dict[str, object] = json.loads(boundary.payload)
    return result


@asynccontextmanager
async def _follow(
    stack: GatewayStack, session_id: str, *, after: int
) -> AsyncIterator[AsyncIterator[event_log_pb2.EventEntry]]:
    """Follow the Session's History past `after` for at most 30 seconds."""
    async with (
        asyncio.timeout(30),
        aclosing(stack.history.reader.follow_session_entries(session_id, after_cursor=after)) as entries,
    ):
        yield entries


async def _native_session(
    stack: GatewayStack, session_id: str, *, after: int, original: str, expect: Literal["resume", "replacement"]
) -> str:
    """The native session a completed `initialize` after `after` opened: `original` resumed, or a replacement."""
    resumes: set[str] = set()
    async with _follow(stack, session_id, after=after) as entries:
        async for entry in entries:
            if (dispatched := _executor_request(entry)) is not None:
                correlation, request = dispatched
                if request.WhichOneof("operation") == "open_session":
                    resumes.add(correlation)
            elif (settled := _executor_result(entry)) is not None:
                correlation, result = settled
                if correlation in resumes and result.outcome == executor_intent_pb2.OUTCOME_COMPLETED:
                    opened = result.open_session.execution_session_id
                    assert opened, result
                    if (opened == original) == (expect == "resume"):
                        return opened
    raise AssertionError("History's follow ended")


async def _failed_resume(stack: GatewayStack, session_id: str, *, after: int, read_call_id: str) -> int:
    """The cursor of the first failed resume of the retained session; the model-facing read must still be open."""
    resumes: set[str] = set()
    async with _follow(stack, session_id, after=after) as entries:
        async for entry in entries:
            if (cell := _cell_result(entry)) is not None:
                assert cell.get("call_id") != read_call_id, (
                    "the model-facing read returned before a resume through the Runtime proxy failed"
                )
            if (dispatched := _executor_request(entry)) is not None:
                correlation, request = dispatched
                if request.WhichOneof("operation") == "open_session" and request.open_session.HasField(
                    "resume_session_id"
                ):
                    resumes.add(correlation)
            elif (settled := _executor_result(entry)) is not None:
                correlation, result = settled
                if correlation in resumes and result.failure.transport_error:
                    return entry.cursor
    raise AssertionError("History's follow ended")


async def _assert_history_active_through(stack: GatewayStack, session_id: str, cursor: int) -> None:
    """History folds the Session through `cursor` and still shows the turn as running."""
    summary = await stack.history.folded(UUID(session_id), cursor)
    assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE, summary
    assert summary.attached.active_turn_id == FIRST_TURN, summary


async def _settled_cell(
    stack: GatewayStack, exchange: ModelExchange[Request], call_id: str
) -> tuple[ModelExchange[Request], str]:
    """Wait on one running code-mode cell until it settles, never reissuing it.

    Returns the exchange to answer next and every block the cell produced.
    """
    blocks: list[str] = []
    async with asyncio.timeout(120):
        for waits in count(1):
            latest = cell_blocks(exchange, call_id)
            blocks += latest
            running = re.search(r"^Script running with cell ID (\S+)", "\n".join(latest), re.MULTILINE)
            if running is None:
                return exchange, "\n".join(blocks)
            call_id = f"{call_id.split('-wait-', maxsplit=1)[0]}-wait-{waits}"
            async with exchange:
                await exchange.send(
                    *response_stream(
                        [FunctionCall(call_id, "wait", {"cell_id": running[1], "yield_time_ms": 10000})], model=MODEL
                    ).events
                )
            exchange = await stack.endpoint.next_after_cold_tool()
    raise AssertionError("unreachable")


async def _start_live_read(
    stack: GatewayStack, environment: EnvironmentCluster, tmp_path: Path, read_call_id: str
) -> LiveRead:
    """Start a turn whose process prints `once` and waits; dispatch a blocking read of it to the executor."""
    workspace = tmp_path / "workspace"
    workspace.mkdir()
    release = workspace / "release"
    request = create_request(workspace)
    request.spec.placement.central_sampler_v1.executor_environment_uid = environment.uid
    session_id = request.session_id
    await create_and_wait(stack.dispatcher, request.spec, environment.execution_identity, session_id=session_id)
    await admitted(
        stack.dispatcher,
        await stack.dispatcher.submit_input(session_id, FIRST_TURN, "Run one process across a Runtime proxy outage."),
    )
    command = (
        f"printf 'once\\n' >> {MARKER}; while [ ! -f {shlex.quote(release.name)} ]; do sleep 0.1; done; "
        "printf 'finished\\n'"
    )
    await send_cell(
        await stack.endpoint.next(),
        "start-process",
        f"const started = await tools.exec_command({{cmd: {json.dumps(command)}, yield_time_ms: 1000}});\n"
        'if (started.session_id === undefined) throw new Error("process was not left running");\n'
        'store("handle", started.session_id);\n'
        "text(JSON.stringify(started));",
    )
    exchange = await stack.endpoint.next_after_cold_tool()
    assert "Script completed" in cell_blocks(exchange, "start-process")[0], cell_blocks(exchange, "start-process")
    process_ids: list[str] = []
    native_session_id = None
    initializes: set[str] = set()
    # The start cell's executor records all precede its result.
    async with _follow(stack, session_id, after=0) as entries:
        async for entry in entries:
            if (cell := _cell_result(entry)) is not None and cell.get("call_id") == "start-process":
                cursor = entry.cursor
                break
            if (dispatched := _executor_request(entry)) is not None:
                correlation, request = dispatched
                operation = request.WhichOneof("operation")
                if operation == "open_session":
                    initializes.add(correlation)
                elif operation == "start_process" and any(MARKER in arg for arg in request.start_process.argv):
                    process_ids.append(request.start_process.process_id)
            elif (settled := _executor_result(entry)) is not None:
                correlation, result = settled
                if correlation in initializes and result.outcome == executor_intent_pb2.OUTCOME_COMPLETED:
                    native_session_id = result.open_session.execution_session_id
        else:
            raise AssertionError("History's follow ended")
    (process_id,) = process_ids
    assert native_session_id

    await send_cell(
        exchange,
        read_call_id,
        'const handle = load("handle");\n'
        "const result = await tools.write_stdin({session_id: handle, yield_time_ms: 30000});\n"
        "text(JSON.stringify({handle, result}));\n"
        "if (result.session_id !== undefined) {\n"
        "  const terminal = await tools.write_stdin({session_id: handle, yield_time_ms: 30000});\n"
        "  text(JSON.stringify({handle, terminal}));\n"
        "}\n",
    )
    async with _follow(stack, session_id, after=cursor) as entries:
        async for entry in entries:
            if (dispatched := _executor_request(entry)) is None:
                continue
            _, request = dispatched
            if request.read_process.process_id == process_id and request.read_process.wait_ms > 0:
                break
    return LiveRead(
        session_id=session_id,
        workspace=workspace,
        process_id=process_id,
        native_session_id=native_session_id,
        cursor=cursor,
        release=release,
    )


async def _finish_and_accept_next_input(
    stack: GatewayStack, live: LiveRead, exchange: ModelExchange[Request], *, after: str
) -> None:
    """End the outage turn, then require a fresh input to run and both commands to settle once."""
    async with exchange:
        await exchange.send(*response_stream([Message(f"Done after {after}.")], model=MODEL).events)
    session_id = live.session_id
    completed = await turn_completed(stack.history, session_id, FIRST_TURN)
    assert completed.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    next_turn, prompt = "next-turn", f"Confirm this Session accepts input after {after}."
    await admitted(stack.dispatcher, await stack.dispatcher.submit_input(session_id, next_turn, prompt))
    async with await stack.endpoint.next() as next_exchange:
        parsed = ResponsesRequest.model_validate(next_exchange.request.body)
        assert any(isinstance(item, InputMessage) and item.text == prompt for item in parsed.input)
        await next_exchange.send(*response_stream([Message("The next input completed.")], model=MODEL).events)
    completed = await turn_completed(stack.history, session_id, next_turn)
    assert completed.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    host = await host_idle(stack.sampler, session_id)
    assert not host.central_sampler_v1.HasField("blocked"), host
    await assert_history_ready(stack.history, session_id, completed.cursor)
    retained = await session_events(stack.history, session_id)
    assert not [entry for entry in retained if entry.event.HasField("command_failed")]
    assert [
        command_id
        for entry in retained
        if entry.event.HasField("harness_user_message_confirmed")
        for command_id in entry.event.harness_user_message_confirmed.origin_command_ids
    ] == [FIRST_TURN, next_turn]


@pytest.mark.parametrize("stop", ["roll", "crash"])
async def test_live_read_resumes_across_runtime_proxy_outage(
    environment: EnvironmentCluster, gateway_stack: GatewayStack, tmp_path: Path, stop: Literal["roll", "crash"]
) -> None:
    """The in-flight read fails over to the same native session once a rolled or crashed proxy returns."""
    stack = gateway_stack
    proxy = stack.environments.runtime_proxy
    assert proxy is not None
    live = await _start_live_read(stack, environment, tmp_path, "read")
    async with capture_sampler_failure(stack, live.session_id):

        async def while_stopped() -> None:
            failed = await _failed_resume(stack, live.session_id, after=live.cursor, read_call_id="read")
            await _assert_history_active_through(stack, live.session_id, failed)

        await (proxy.restart if stop == "roll" else proxy.crash)(while_stopped=while_stopped)
        await _native_session(
            stack, live.session_id, after=live.cursor, original=live.native_session_id, expect="resume"
        )
        live.release.touch()
        exchange, read = await _settled_cell(stack, await stack.endpoint.next_after_cold_tool(), "read")
        assert "Script completed" in read, read
        assert "finished\\n" in read, read
        assert '"exit_code":0' in read, read
        assert (live.workspace / MARKER).read_text() == "once\n", "the process start was replayed or lost"
        await _finish_and_accept_next_input(stack, live, exchange, after=f"a Runtime proxy {stop}")


@pytest.mark.parametrize("executor_reconnect_timeout_s", [3])
async def test_outage_past_resume_budget_reports_unknown_outcome(
    environment: EnvironmentCluster, gateway_stack: GatewayStack, tmp_path: Path
) -> None:
    """An outage longer than the resume budget fails the read as uncertain; the next call resumes the session."""
    stack = gateway_stack
    proxy = stack.environments.runtime_proxy
    assert proxy is not None
    live = await _start_live_read(stack, environment, tmp_path, "read")
    async with capture_sampler_failure(stack, live.session_id):
        settled: list[tuple[ModelExchange[Request], str]] = []

        async def while_stopped() -> None:
            failed = await _failed_resume(stack, live.session_id, after=live.cursor, read_call_id="read")
            # The read settles while the proxy is still down.
            settled.append(await _settled_cell(stack, await stack.endpoint.next_after_cold_tool(), "read"))
            async with _follow(stack, live.session_id, after=failed) as entries:
                settled_read = await anext(entry async for entry in entries if _cell_result(entry) is not None)
            await _assert_history_active_through(stack, live.session_id, settled_read.cursor)

        await proxy.restart(while_stopped=while_stopped)
        ((exchange, read),) = settled
        assert "Script failed" in read, read
        assert "executor session resume retry budget exhausted" in read, read
        assert "command may still be running" in read, read
        assert "Output interrupted" in read, read
        assert "The command was not replayed" in read, read

        await stack.environments.wait_for_runner(stack.remote, environment)
        await send_cell(exchange, "probe", f'text((await tools.exec_command({{cmd: "cat {MARKER}"}})).output);')
        exchange, probe = await _settled_cell(stack, await stack.endpoint.next_after_cold_tool(), "probe")
        assert "Script completed" in probe, probe
        assert "once\n" in probe, "the process start was replayed or lost: " + probe
        await _native_session(
            stack, live.session_id, after=live.cursor, original=live.native_session_id, expect="resume"
        )
        await _finish_and_accept_next_input(stack, live, exchange, after="resume budget exhaustion")


async def test_exec_server_loss_during_outage_notifies_model(
    environment: EnvironmentCluster, gateway_stack: GatewayStack, executor_companion: ExecutorCompanion, tmp_path: Path
) -> None:
    """The exec-server dies while the proxy is down; the model learns its session is gone and continues on a new one."""
    stack = gateway_stack
    proxy = stack.environments.runtime_proxy
    assert proxy is not None
    live = await _start_live_read(stack, environment, tmp_path, "read")
    async with capture_sampler_failure(stack, live.session_id):

        async def while_stopped() -> None:
            await _failed_resume(stack, live.session_id, after=live.cursor, read_call_id="read")
            await asyncio.to_thread(executor_companion.kill_native_backend)

        await proxy.restart(while_stopped=while_stopped)
        exchange, _ = await _settled_cell(stack, await stack.endpoint.next_after_cold_tool(), "read")
        visible = json.dumps(exchange.request.body)
        fresh = f"printf 'fresh\\n' >> {MARKER}; cat {MARKER}"
        assert "retained exec-server session was definitively lost" in visible, visible
        assert "no mutation was replayed" in visible, visible
        await send_cell(exchange, "fresh", f"text((await tools.exec_command({{cmd: {json.dumps(fresh)}}})).output);")
        exchange, output = await _settled_cell(stack, await stack.endpoint.next_after_cold_tool(), "fresh")
        assert "Script completed" in output, output
        assert "once\nfresh\n" in output, output
        await _native_session(
            stack, live.session_id, after=live.cursor, original=live.native_session_id, expect="replacement"
        )
        await _finish_and_accept_next_input(stack, live, exchange, after="exec-server replacement")


if __name__ == "__main__":
    pytest_bazel.main()
