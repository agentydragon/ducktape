"""Runtime proxy outages under a live central-sampler executor read: roll, crash, resume budget, exec-server loss."""

import asyncio
import json
import re
import shlex
from collections.abc import AsyncIterator
from dataclasses import dataclass
from itertools import count
from pathlib import Path
from typing import Literal
from uuid import UUID

import pytest
import pytest_bazel

from agentplane.controlplane.environments.testing.sandboxcluster.kubernetes import SandboxCluster
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import admitted, create_and_wait
from agentplane.env.runtime.execution.testing.executor_companion import ExecutorCompanion
from agentplane.history_service.api.history import history_service_pb2
from agentplane.history_service.testing.fixtures import workload_policy_controllers
from agentplane.native.codex.testing.requests import InputMessage, InputText, ResponsesRequest
from agentplane.native.codex.testing.responses_sse import CustomToolCall, FunctionCall, Message, response_stream
from agentplane.native.testing.model_endpoint import ModelExchange
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.proto import event_log_pb2, event_pb2
from agentplane.sampler.api import sampler_pb2
from agentplane.sampler.gateway_stack import GatewayStack, assert_history_ready, capture_sampler_failure
from agentplane.sampler.testing import Request, create_request, turn_completed, wait_for_command
from agentplane.sampler.testing_store import Store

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
    # Journal cursor just before the read cell; every later executor record belongs to the read or its recovery.
    cursor: int
    # Touching this file lets the process print `finished` and exit.
    release: Path


def _executor_record(entry: event_log_pb2.EventEntry) -> tuple[str, str, dict[str, object]] | None:
    """The direction, correlation ID and payload of a whole executor boundary record."""
    boundary = entry.event.boundary_record
    if not entry.event.HasField("boundary_record") or boundary.boundary != "executor" or boundary.fragment_count != 1:
        return None
    return boundary.direction, boundary.correlation_id, json.loads(boundary.payload)


async def _journal(store: Store, session_id: str, *, after: int) -> AsyncIterator[event_log_pb2.EventEntry]:
    """Follow the sampler's journal past `after`; the caller bounds the wait."""
    cursor = after
    while True:
        entries = await store.events(session_id, cursor)
        if not entries:
            await asyncio.sleep(0.05)
            continue
        for entry in entries:
            cursor = entry.cursor
            yield entry


async def _native_session(
    store: Store, session_id: str, *, after: int, original: str, expect: Literal["resume", "replacement"]
) -> str:
    """The native session a completed `initialize` after `after` opened: `original` resumed, or a replacement."""
    resumes: set[str] = set()
    async with asyncio.timeout(30):
        async for entry in _journal(store, session_id, after=after):
            if (record := _executor_record(entry)) is None:
                continue
            direction, correlation, payload = record
            if direction == "dispatch" and payload.get("method") == "initialize":
                resumes.add(correlation)
            elif direction == "result" and correlation in resumes and payload.get("outcome") == "completed":
                opened = payload["execution_session_id"]
                assert isinstance(opened, str), payload
                assert opened, payload
                if (opened == original) == (expect == "resume"):
                    return opened
    raise AssertionError("journal ended")


async def _failed_resume(store: Store, session_id: str, *, after: int, read_call_id: str) -> int:
    """The cursor of the first failed resume of the retained session; the model-facing read must still be open."""
    resumes: set[str] = set()
    async with asyncio.timeout(30):
        async for entry in _journal(store, session_id, after=after):
            boundary = entry.event.boundary_record
            if boundary.boundary == "cell" and boundary.direction == "result" and boundary.fragment_count == 1:
                assert json.loads(boundary.payload).get("call_id") != read_call_id, (
                    "the model-facing read returned before a resume through the Runtime proxy failed"
                )
            if (record := _executor_record(entry)) is None:
                continue
            direction, correlation, payload = record
            if direction == "dispatch" and payload.get("method") == "initialize" and payload.get("resume_session_id"):
                resumes.add(correlation)
            elif direction == "result" and correlation in resumes and payload.get("transport_error"):
                return entry.cursor
    raise AssertionError("journal ended")


async def _assert_history_active_through(stack: GatewayStack, session_id: str, cursor: int) -> None:
    """History folds the sampler's journal through `cursor` and still shows the turn as running."""
    summary = await stack.history.folded(UUID(session_id), cursor)
    assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE, summary
    assert summary.attached.active_turn_id == FIRST_TURN, summary


def _cell_blocks(exchange: ModelExchange[Request], call_id: str) -> list[str]:
    """The text blocks of one code-mode cell's result the model receives.

    A lost exec-server session also reaches the model as a separate notice output under the cell's call ID.
    """
    request = ResponsesRequest.model_validate(exchange.request.body)
    (blocks,) = [
        blocks
        for item in (*request.custom_tool_call_outputs, *request.function_call_outputs)
        if item.call_id == call_id
        for blocks in [
            [item.output] if isinstance(item.output, str) else [p.text for p in item.output if isinstance(p, InputText)]
        ]
        if blocks and blocks[0].startswith(("Script running", "Script completed", "Script failed"))
    ]
    return blocks


async def _send_cell(exchange: ModelExchange[Request], call_id: str, source: str) -> None:
    async with exchange:
        await exchange.send(*response_stream([CustomToolCall(call_id, "exec", source)], model=MODEL).events)


async def _settled_cell(
    stack: GatewayStack, exchange: ModelExchange[Request], call_id: str
) -> tuple[ModelExchange[Request], str]:
    """Wait on one running code-mode cell until it settles, never reissuing it.

    Returns the exchange to answer next and every block the cell produced.
    """
    blocks: list[str] = []
    async with asyncio.timeout(120):
        for waits in count(1):
            latest = _cell_blocks(exchange, call_id)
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


async def _start_live_read(stack: GatewayStack, sandbox: SandboxCluster, tmp_path: Path, read_call_id: str) -> LiveRead:
    """Start a turn whose process prints `once` and waits; dispatch a blocking read of it to the executor."""
    workspace = tmp_path / "workspace"
    workspace.mkdir()
    release = workspace / "release"
    request = create_request(workspace)
    request.spec.placement.central_sampler_v1.executor_environment.name = sandbox.name
    request.spec.placement.central_sampler_v1.executor_environment.uid = sandbox.uid
    session_id = request.session_id
    await create_and_wait(stack.dispatcher, request.spec, sandbox.execution_identity, session_id=session_id)
    await admitted(
        stack.dispatcher,
        await stack.dispatcher.submit_input(session_id, FIRST_TURN, "Run one process across a Runtime proxy outage."),
    )
    command = (
        f"printf 'once\\n' >> {MARKER}; while [ ! -f {shlex.quote(release.name)} ]; do sleep 0.1; done; "
        "printf 'finished\\n'"
    )
    await _send_cell(
        await stack.endpoint.next(),
        "start-process",
        f"const started = await tools.exec_command({{cmd: {json.dumps(command)}, yield_time_ms: 1000}});\n"
        'if (started.session_id === undefined) throw new Error("process was not left running");\n'
        'store("handle", started.session_id);\n'
        "text(JSON.stringify(started));",
    )
    exchange = await stack.endpoint.next_after_cold_tool()
    assert "Script completed" in _cell_blocks(exchange, "start-process")[0], _cell_blocks(exchange, "start-process")
    # The model sees the start's result only once the sampler journaled it.
    cursor = (await stack.store.get_session(session_id)).cursor
    process_ids: list[str] = []
    native_session_id = None
    initializes: set[str] = set()
    for entry in await stack.store.events(session_id, 0, limit=10_000):
        if (record := _executor_record(entry)) is None:
            continue
        direction, correlation, payload = record
        params = payload.get("params")
        if direction == "dispatch" and payload.get("method") == "initialize":
            initializes.add(correlation)
        elif direction == "result" and correlation in initializes and payload.get("outcome") == "completed":
            native_session_id = payload["execution_session_id"]
        elif (
            direction == "dispatch"
            and payload.get("method") == "process/start"
            and isinstance(params, dict)
            and MARKER in json.dumps(params)
        ):
            process_ids.append(params["processId"])
    (process_id,) = process_ids
    assert isinstance(native_session_id, str)
    assert native_session_id

    await _send_cell(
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
    async with asyncio.timeout(30):
        async for entry in _journal(stack.store, session_id, after=cursor):
            record = _executor_record(entry)
            if record is None or record[0] != "dispatch" or record[2].get("method") != "process/read":
                continue
            params = record[2]["params"]
            assert isinstance(params, dict)
            if params.get("processId") == process_id and params.get("waitMs", 0) > 0:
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
    assert (await turn_completed(stack.sampler, session_id, FIRST_TURN, timeout_s=20)).status == (
        event_pb2.TURN_STATUS_COMPLETED
    )
    next_turn, prompt = "next-turn", f"Confirm this Session accepts input after {after}."
    await admitted(stack.dispatcher, await stack.dispatcher.submit_input(session_id, next_turn, prompt))
    async with await stack.endpoint.next() as next_exchange:
        parsed = ResponsesRequest.model_validate(next_exchange.request.body)
        assert any(isinstance(item, InputMessage) and item.text == prompt for item in parsed.input)
        await next_exchange.send(*response_stream([Message("The next input completed.")], model=MODEL).events)
    assert (await turn_completed(stack.sampler, session_id, next_turn, timeout_s=20)).status == (
        event_pb2.TURN_STATUS_COMPLETED
    )
    for command_id in (FIRST_TURN, next_turn):
        await wait_for_command(stack.store, session_id, command_id, sampler_pb2.COMMAND_OUTCOME_APPLIED)
    session = await stack.store.get_session(session_id)
    assert not session.blocked
    await assert_history_ready(stack.history, session_id, session.cursor)


@pytest.mark.parametrize("stop", ["roll", "crash"])
async def test_live_read_resumes_across_runtime_proxy_outage(
    sandbox: SandboxCluster, gateway_stack: GatewayStack, tmp_path: Path, stop: Literal["roll", "crash"]
) -> None:
    """The in-flight read fails over to the same native session once a rolled or crashed proxy returns."""
    stack = gateway_stack
    proxy = stack.environments.runtime_proxy
    assert proxy is not None
    live = await _start_live_read(stack, sandbox, tmp_path, "read")
    async with capture_sampler_failure(stack.store, live.session_id):

        async def while_stopped() -> None:
            failed = await _failed_resume(stack.store, live.session_id, after=live.cursor, read_call_id="read")
            await _assert_history_active_through(stack, live.session_id, failed)

        await (proxy.restart if stop == "roll" else proxy.crash)(while_stopped=while_stopped)
        await _native_session(
            stack.store, live.session_id, after=live.cursor, original=live.native_session_id, expect="resume"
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
    sandbox: SandboxCluster, gateway_stack: GatewayStack, tmp_path: Path
) -> None:
    """An outage longer than the resume budget fails the read as uncertain; the next call resumes the session."""
    stack = gateway_stack
    proxy = stack.environments.runtime_proxy
    assert proxy is not None
    live = await _start_live_read(stack, sandbox, tmp_path, "read")
    async with capture_sampler_failure(stack.store, live.session_id):
        settled: list[tuple[ModelExchange[Request], str]] = []

        async def while_stopped() -> None:
            await _failed_resume(stack.store, live.session_id, after=live.cursor, read_call_id="read")
            # The read settles while the proxy is still down.
            settled.append(await _settled_cell(stack, await stack.endpoint.next_after_cold_tool(), "read"))
            await _assert_history_active_through(
                stack, live.session_id, (await stack.store.get_session(live.session_id)).cursor
            )

        await proxy.restart(while_stopped=while_stopped)
        ((exchange, read),) = settled
        assert "Script failed" in read, read
        assert "executor session resume retry budget exhausted" in read, read
        assert "command may still be running" in read, read
        assert "Output interrupted" in read, read
        assert "The command was not replayed" in read, read

        await stack.environments.wait_for_runner(stack.remote, sandbox)
        await _send_cell(exchange, "probe", f'text((await tools.exec_command({{cmd: "cat {MARKER}"}})).output);')
        exchange, probe = await _settled_cell(stack, await stack.endpoint.next_after_cold_tool(), "probe")
        assert "Script completed" in probe, probe
        assert "once\n" in probe, "the process start was replayed or lost: " + probe
        await _native_session(
            stack.store, live.session_id, after=live.cursor, original=live.native_session_id, expect="resume"
        )
        await _finish_and_accept_next_input(stack, live, exchange, after="resume budget exhaustion")


async def test_exec_server_loss_during_outage_notifies_model(
    sandbox: SandboxCluster, gateway_stack: GatewayStack, executor_companion: ExecutorCompanion, tmp_path: Path
) -> None:
    """The exec-server dies while the proxy is down; the model learns its session is gone and continues on a new one."""
    stack = gateway_stack
    proxy = stack.environments.runtime_proxy
    assert proxy is not None
    live = await _start_live_read(stack, sandbox, tmp_path, "read")
    async with capture_sampler_failure(stack.store, live.session_id):

        async def while_stopped() -> None:
            await _failed_resume(stack.store, live.session_id, after=live.cursor, read_call_id="read")
            await asyncio.to_thread(executor_companion.kill_native_backend)

        await proxy.restart(while_stopped=while_stopped)
        exchange, _ = await _settled_cell(stack, await stack.endpoint.next_after_cold_tool(), "read")
        visible = json.dumps(exchange.request.body)
        fresh = f"printf 'fresh\\n' >> {MARKER}; cat {MARKER}"
        assert "retained exec-server session was definitively lost" in visible, visible
        assert "no mutation was replayed" in visible, visible
        await _send_cell(exchange, "fresh", f"text((await tools.exec_command({{cmd: {json.dumps(fresh)}}})).output);")
        exchange, output = await _settled_cell(stack, await stack.endpoint.next_after_cold_tool(), "fresh")
        assert "Script completed" in output, output
        assert "once\nfresh\n" in output, output
        await _native_session(
            stack.store, live.session_id, after=live.cursor, original=live.native_session_id, expect="replacement"
        )
        await _finish_and_accept_next_input(stack, live, exchange, after="exec-server replacement")


if __name__ == "__main__":
    pytest_bazel.main()
