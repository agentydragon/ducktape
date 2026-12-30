"""Standalone API with real Postgres, V8 host and executor; no Runner or History."""

import asyncio
import base64
import io
import json
import re
import shlex
import textwrap
from pathlib import Path
from typing import Any, Literal

import grpc
import pytest
import pytest_bazel
from PIL import Image

from agentplane.env.native.codex.testing.responses_sse import (
    CustomToolCall,
    FunctionCall,
    Message,
    Reasoning,
    response_stream,
)
from agentplane.env.native.testing.model_endpoint import SseEvent
from agentplane.harness_host import harness_host_pb2
from agentplane.proto import event_pb2
from agentplane.sampler import config_pb2
from agentplane.sampler.api import sampler_admin_pb2, sampler_pb2
from agentplane.sampler.testing import (
    SESSION_ID,
    Endpoint,
    create_request,
    follow_until,
    service,
    submit_input,
    turn_completed,
    with_fields,
)
from agentplane.sampler.testing_store import Store
from agentplane.testing.codex_fixtures import ExecutorServer
from agentplane.testing.retry import exception_attempts

# gazelle:include_dep //agentplane/sampler:testing_fixtures
pytest_plugins = ("agentplane.sampler.testing_fixtures",)


_API_DIALECTS = {"lite": config_pb2.RESPONSES_DIALECT_LITE, "standard": config_pb2.RESPONSES_DIALECT_STANDARD}


def with_json_exec(config: config_pb2.Settings, dialect: Literal["lite", "standard"]) -> config_pb2.Settings:
    """`config` routing only `test-model`, over the Responses `dialect` with JSON exec."""
    model = with_fields(
        config.models["test-model"],
        responses=config_pb2.Responses(api_dialect=_API_DIALECTS[dialect]),
        exec_tool_encoding=config_pb2.EXEC_ENCODING_JSON,
    )
    return with_fields(config, models={"test-model": model})


async def test_session_store_survives_idle_turns_and_is_separate_between_sessions(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    async with service(config, database_url) as stub:
        first = create_request(tmp_path)
        second = create_request(tmp_path)
        second.session_id = "ad901ef2-5cf6-443a-b456-f15fa74c9b07"
        for request in (first, second):
            await stub.harness_host.CreateSession(request, timeout=10)

        async def run_cell(session_id: str, command_id: str, source: str, expected: str) -> int:
            await submit_input(stub, session_id=session_id, command_id=command_id, text="Run the next cell.")
            async with await endpoint.next() as exchange:
                await exchange.send(
                    *response_stream([CustomToolCall(command_id, "exec", source)], model="test-model").events
                )
            async with await endpoint.next() as exchange:
                outputs = [item for item in exchange.request.body["input"] if item["type"] == "custom_tool_call_output"]
                assert expected in json.dumps(outputs[-1])
                await exchange.send(*response_stream([Message("cell complete")], model="test-model").events)
            assert (await turn_completed(stub, session_id, command_id)).status == event_pb2.TURN_STATUS_COMPLETED
            async for attempt in exception_attempts(timeout=10, interval=0.01):
                with attempt:
                    generation = await store.resident_generation(session_id)
                    assert generation is not None
                    return generation
            raise AssertionError("resident lease retry loop ended")

        generation = await run_cell(
            first.session_id, "store-first", 'store("key", "first-value"); text("saved");', "saved"
        )
        await run_cell(second.session_id, "store-second", 'store("key", "second-value"); text("saved");', "saved")
        successor = await run_cell(first.session_id, "load-first", 'text(load("key"));', "first-value")
        assert successor == generation
        await run_cell(second.session_id, "load-second", 'text(load("key"));', "second-value")


async def test_api_wait_stdin_queue_compaction_and_restart(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    sampled_inputs: list[list[dict[str, Any]]] = []

    def record_input(body: dict[str, Any]) -> None:
        items = body["input"]
        if sampled_inputs:
            previous = sampled_inputs[-1]
            assert items[: len(previous)] == previous
        sampled_inputs.append(items)

    async with service(config, database_url) as stub:
        opened = await stub.harness_host.CreateSession(create_request(tmp_path), timeout=10)
        assert opened.attached.session_id == SESSION_ID
        request = harness_host_pb2.SubmitInputRequest(
            session_id=SESSION_ID, command_id="first", text="Exercise execution. " * 100
        )
        first = await stub.harness_host.SubmitInput(request, timeout=10)
        assert await stub.harness_host.SubmitInput(request, timeout=10) == first
        async with await endpoint.next() as exchange:
            record_input(exchange.request.body)
            await exchange.send(
                *response_stream(
                    [
                        Reasoning("Start the terminal.", encrypted_content="wait-stdin-opaque-reasoning"),
                        CustomToolCall(
                            "start",
                            "exec",
                            # Only a TTY process keeps stdin open.
                            'text(await tools.exec_command({cmd: "read line; printf received:%s \\"$line\\"", '
                            "tty: true, yield_time_ms: 1}));",
                        ),
                    ],
                    model="test-model",
                ).events
            )
        async with await endpoint.next() as exchange:
            record_input(exchange.request.body)
            reasoning = [item for item in sampled_inputs[-1] if item["type"] == "reasoning"]
            assert [item["encrypted_content"] for item in reasoning] == ["wait-stdin-opaque-reasoning"]
            ((start_call, start_parts),) = tool_outputs(exchange.request.body)
            assert start_call == "start"
            assert start_parts[0].startswith("Script completed")
            process = json.loads(start_parts[1])["session_id"]
            assert isinstance(process, int)
            arguments = json.dumps({"session_id": process, "chars": "hello\n", "yield_time_ms": 1000})
            # An exit code can arrive before the PTY closes. Empty writes drain
            # the remaining output and release the model-facing handle.
            drain = textwrap.dedent(f"""
                yield_control();
                let result = await tools.write_stdin({arguments});
                for (let polls = 0; polls < 3 && result.session_id !== undefined; polls++) {{
                    const next = await tools.write_stdin({{session_id: result.session_id, chars: "", yield_time_ms: 5000}});
                    result = {{...next, output: result.output + next.output}};
                }}
                text(result);
                """)
            await exchange.send(*response_stream([CustomToolCall("stdin", "exec", drain)], model="test-model").events)
        expected_call = "stdin"
        async with asyncio.timeout(20):
            while True:
                async with await endpoint.next() as exchange:
                    record_input(exchange.request.body)
                    call, parts = tool_outputs(exchange.request.body)[-1]
                    assert call == expected_call
                    if expected_call != "stdin" and parts[0].startswith("Script completed"):
                        completed = json.loads(parts[1])
                        assert "received:hello" in completed["output"]
                        assert completed["exit_code"] == 0
                        assert "session_id" not in completed, completed
                        # Input admitted while the provider is held steers the running turn.
                        queued = await submit_input(
                            stub, session_id=SESSION_ID, command_id="queued", text="Also mention the steering input."
                        )
                        assert queued.admission.cursor > first.admission.cursor
                        await exchange.send(*response_stream([Message("first answer")], model="test-model").events)
                        break
                    match = re.match(r"Script running with cell ID (\S+)\n", parts[0])
                    assert match is not None, parts
                    expected_call = f"wait-{len(sampled_inputs)}"
                    await exchange.send(
                        *response_stream(
                            [FunctionCall(expected_call, "wait", {"cell_id": match[1], "yield_time_ms": 1000})],
                            model="test-model",
                        ).events
                    )
        async with await endpoint.next() as exchange:
            record_input(exchange.request.body)
            # Pending input keeps a turn whose model already answered; it follows that answer once.
            body_input = exchange.request.body["input"]
            steering = [
                index
                for index, item in enumerate(body_input)
                if item.get("content") == "Also mention the steering input."
            ]
            assert len(steering) == 1
            answer = next(
                index
                for index, item in enumerate(body_input)
                if item.get("role") == "assistant" and "first answer" in json.dumps(item.get("content"))
            )
            assert answer < steering[0]
            await exchange.send(*response_stream([Message("first complete")], model="test-model").events)
        assert (await turn_completed(stub, SESSION_ID, "first")).status == event_pb2.TURN_STATUS_COMPLETED
        # Cumulative counts in the actual requests, including the first and post-wait samples.
        snapshot_counts = [json.dumps(items).count("Active execution handles: ") for items in sampled_inputs]
        assert len(snapshot_counts) >= 5
        assert snapshot_counts == [0] * len(sampled_inputs)
        steered = await store.get_command(SESSION_ID, "queued")
        assert steered.outcome == sampler_pb2.COMMAND_OUTCOME_APPLIED
        await stub.admin.Compact(
            sampler_admin_pb2.CompactRequest(session_id=SESSION_ID, command_id="compact"), timeout=10
        )
        async with await endpoint.next() as exchange:
            assert exchange.request.body["input"][-1] == {"type": "compaction_trigger"}
            payloads: tuple[dict[str, Any], ...] = (
                {
                    "type": "response.output_item.done",
                    "item": {"type": "compaction", "id": "compact-id", "encrypted_content": "test-opaque"},
                },
                {"type": "response.completed", "response": {"id": "compacted"}},
            )
            for payload in payloads:
                await exchange.send(SseEvent(payload["type"], ("data: " + json.dumps(payload) + "\n\n").encode()))
        await follow_until(
            stub,
            SESSION_ID,
            lambda event: (
                event.HasField("execution_progress")
                and event.execution_progress.operation_id == "compact"
                and event.execution_progress.phase == event_pb2.ExecutionProgress.PHASE_COMPLETED
            ),
            timeout_s=10,
        )
    # Independent runtime instance resumes canonical context and idempotent receipts.
    async with service(config, database_url) as stub:
        assert await stub.harness_host.SubmitInput(request, timeout=10) == first
        await submit_input(stub, session_id=SESSION_ID, command_id="after", text="After compaction")
        async with await endpoint.next() as exchange:
            items = exchange.request.body["input"]
            assert any(item.get("encrypted_content") == "test-opaque" for item in items)
            inventories = [item for item in items if "Active execution handles: " in str(item.get("content"))]
            assert len(inventories) == 1
            assert inventories[0]["role"] == "developer"
            assert 'Active execution handles: {"cells":[],"processes":[]}' in str(inventories[0]["content"])
            await exchange.send(*response_stream([Message("resumed")], model="test-model").events)
        await turn_completed(stub, SESSION_ID, "after")
    events = await store.events(SESSION_ID, 0, limit=10000)
    assert [entry.cursor for entry in events] == list(range(1, len(events) + 1))
    assert len({entry.origin.source_id for entry in events}) == 1
    assert not any(entry.event.boundary_record.boundary == "provider_wire" for entry in events)
    assert any(
        entry.event.HasField("boundary_record") and entry.event.boundary_record.boundary == "provider"
        for entry in events
    )
    intents = await store.intents()
    assert any(intent.kind == "sampling" for intent in intents)
    assert sum(intent.kind == "compaction" for intent in intents) == 1
    assert all(intent.result is not None for intent in intents)


async def test_interrupt_streaming_evidence_and_service_svid_admission(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, tmp_path: Path
) -> None:
    async with service(config, database_url) as stub:
        await stub.harness_host.CreateSession(create_request(tmp_path), timeout=10)
        with pytest.raises(grpc.aio.AioRpcError) as error:
            await stub.admin.Compact(
                sampler_admin_pb2.CompactRequest(session_id=SESSION_ID, command_id="unauthenticated-compact"),
                metadata=(("authorization", "Bearer recreated-account-token"),),
                timeout=10,
            )
        assert error.value.code() == grpc.StatusCode.UNAUTHENTICATED
        await submit_input(stub, session_id=SESSION_ID, command_id="active", text="Wait for interrupt")
        async with await endpoint.next() as exchange:
            payload = {"type": "response.output_text.delta", "item_id": "partial", "delta": "partial output"}
            await exchange.send(SseEvent(payload["type"], ("data: " + json.dumps(payload) + "\n\n").encode()))
            events = await follow_until(stub, SESSION_ID, lambda event: event.HasField("text_delta"), timeout_s=10)
            assert events[-1].source_sequences
            interrupt = harness_host_pb2.InterruptTurnRequest(
                session_id=SESSION_ID, command_id="interrupt", turn_id="active"
            )
            receipt = await stub.harness_host.InterruptTurn(interrupt, timeout=10)
            assert (await turn_completed(stub, SESSION_ID, "active")).status == event_pb2.TURN_STATUS_INTERRUPTED
        assert await stub.harness_host.InterruptTurn(interrupt, timeout=10) == receipt
        with pytest.raises(grpc.aio.AioRpcError) as error:
            await submit_input(stub, session_id=SESSION_ID, command_id="interrupt", text="different payload")
        assert error.value.code() == grpc.StatusCode.ALREADY_EXISTS
        await submit_input(stub, session_id=SESSION_ID, command_id="continued", text="Continue")
        async with await endpoint.next() as exchange:
            await exchange.send(*response_stream([Message("continued")], model="test-model").events)
        await turn_completed(stub, SESSION_ID, "continued")


async def test_nested_command_inherits_executor_environment(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, tmp_path: Path
) -> None:
    async with service(config, database_url) as stub:
        request = create_request(tmp_path)
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=request.session_id, command_id="env", text="Show the environment.")
        async with await endpoint.next() as exchange:
            await exchange.send(
                *response_stream(
                    [CustomToolCall("env", "exec", 'text((await tools.exec_command({cmd: "env"})).output);')],
                    model="test-model",
                ).events
            )
        async with await endpoint.next() as exchange:
            outputs = [item for item in exchange.request.body["input"] if item["type"] == "custom_tool_call_output"]
            text = "\n".join(part["text"] for part in outputs[-1]["output"] if part["type"] == "input_text")
            variables = dict(line.split("=", 1) for line in text.splitlines() if "=" in line)
            await exchange.send(*response_stream([Message("done")], model="test-model").events)
        assert (await turn_completed(stub, request.session_id, "env")).status == event_pb2.TURN_STATUS_COMPLETED
    # Inherited from the exec-server's own environment; the Session's variables are set over it.
    assert variables.get("PATH")
    assert variables.get("HOME")
    assert variables.get("AGENTPLANE_SESSION_ID") == request.session_id


async def test_interrupt_admission_survives_unavailable_executor(
    database_url: str,
    endpoint: Endpoint,
    config: config_pb2.Settings,
    store: Store,
    executor_server: ExecutorServer,
    tmp_path: Path,
) -> None:
    async with service(config, database_url) as stub:
        request = create_request(tmp_path)
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=request.session_id, command_id="remote", text="Start a supervised process")
        async with await endpoint.next() as exchange:
            await exchange.send(
                *response_stream(
                    [
                        CustomToolCall(
                            "remote-process",
                            "exec",
                            'text(await tools.exec_command({cmd: "printf x >> interrupt-effect; read line", tty: true, yield_time_ms: 1}));',
                        )
                    ],
                    model="test-model",
                ).events
            )
        async with await endpoint.next():
            executor_server.process.kill()
            await executor_server.process.wait()
            interrupt = harness_host_pb2.InterruptTurnRequest(
                session_id=request.session_id, command_id="remote-interrupt", turn_id="remote"
            )
            receipt = await stub.harness_host.InterruptTurn(interrupt, timeout=10)
            assert receipt.admission.event.command_admitted.command.interrupt_turn.turn_id == "remote"
            assert (await turn_completed(stub, SESSION_ID, "remote")).status == event_pb2.TURN_STATUS_INTERRUPTED
        session = await store.get_session(request.session_id)
        assert not session.blocked
        outcome = await store.get_command(request.session_id, "remote-interrupt")
        assert outcome.outcome == sampler_pb2.COMMAND_OUTCOME_UNKNOWN
        assert (tmp_path / "interrupt-effect").read_text() == "x"

        await submit_input(
            stub,
            session_id=request.session_id,
            command_id="continue-after-interrupt-recovery",
            text="Continue safely without repeating the interrupted operation.",
            timeout_s=None,
        )
        async with await endpoint.next() as exchange:
            prompt = json.dumps(exchange.request.body["input"])
            assert "automatic recovery" in prompt.lower()
            assert "not replayed" in prompt.lower()
            assert "store()/load()" in prompt
            await exchange.send(
                *response_stream([Message("continued after interrupt recovery")], model="test-model").events
            )
        assert (
            await turn_completed(stub, request.session_id, "continue-after-interrupt-recovery")
        ).status == event_pb2.TURN_STATUS_COMPLETED
        assert (tmp_path / "interrupt-effect").read_text() == "x"


async def test_restart_settles_live_javascript_and_continues(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    request = create_request(tmp_path)
    async with service(config, database_url) as stub:
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=request.session_id, command_id="yielded", text="Retain a live JS cell")
        async with await endpoint.next() as exchange:
            await exchange.send(
                *response_stream(
                    [
                        CustomToolCall(
                            "live-cell",
                            "exec",
                            '// @exec: {"yield_time_ms": 1}\n'
                            'await tools.exec_command({cmd: "printf x >> cell-effect"});\n'
                            "await new Promise(() => {});",
                        )
                    ],
                    model="test-model",
                ).events
            )
        async with await endpoint.next() as exchange:
            assert "Script running with cell ID" in json.dumps(exchange.request.body)
            # Stop only after the pending cell has made an externally observable change.
            async for attempt in exception_attempts(timeout=10, interval=0.05):
                with attempt:
                    assert (tmp_path / "cell-effect").read_text() == "x"
            await exchange.send(*response_stream([Message("cell remains live")], model="test-model").events)
        assert (await turn_completed(stub, SESSION_ID, "yielded")).status == event_pb2.TURN_STATUS_COMPLETED
        prefix = await store.events(request.session_id, 0, limit=10000)
    async with service(config, database_url) as stub:
        # The new host cannot reconstruct the cell; the resident driver that picks the Session
        # up abandons it with a recorded loss and the Session stays usable.
        await follow_until(
            stub,
            request.session_id,
            lambda event: (
                event.execution_progress.kind == event_pb2.ExecutionProgress.KIND_CODE_HOST_LOSS
                and event.execution_progress.phase == event_pb2.ExecutionProgress.PHASE_COMMITTED
            ),
            timeout_s=10,
        )
        session = await store.get_session(request.session_id)
        assert not session.blocked
        await submit_input(stub, session_id=request.session_id, command_id="lost-cell", text="Continue after host loss")
        async with await endpoint.next() as exchange:
            assert "store()/load() values has been lost" in json.dumps(exchange.request.body)
            await exchange.send(*response_stream([Message("continued without the cell")], model="test-model").events)
        assert (await turn_completed(stub, SESSION_ID, "lost-cell")).status == event_pb2.TURN_STATUS_COMPLETED
        assert len(await store.cell_intents()) == 1
        assert (tmp_path / "cell-effect").read_text() == "x"
        assert await store.events(request.session_id, 0, limit=len(prefix)) == prefix


async def count_process_reads(store: Store) -> int:
    return sum(intent.request.WhichOneof("operation") == "read_process" for intent in await store.executor_intents())


async def test_exited_process_with_open_output_yields_and_preserves_late_output(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    release = tmp_path / "release-late-output"
    request = create_request(tmp_path)
    async with service(config, database_url) as stub:
        try:
            await stub.harness_host.CreateSession(request, timeout=10)
            await submit_input(
                stub, session_id=request.session_id, command_id="start-open-output", text="Run the command."
            )
            async with await endpoint.next() as exchange:
                command = f"(while [ ! -f {shlex.quote(str(release))} ]; do sleep 0.01; done; printf late-output) & printf early-output"
                arguments = {"cmd": command, "yield_time_ms": 1000}
                await exchange.send(
                    *response_stream(
                        [CustomToolCall("start", "exec", f"text(await tools.exec_command({json.dumps(arguments)}));")],
                        model="test-model",
                    ).events
                )
            async with await endpoint.next() as exchange:
                outputs = [item for item in exchange.request.body["input"] if item["type"] == "custom_tool_call_output"]
                result = json.loads(outputs[-1]["output"][1]["text"])
                process_id = result["session_id"]
                assert result["exit_code"] == 0
                assert result["output"] == "early-output"
                await exchange.send(*response_stream([Message("The command exited.")], model="test-model").events)
            assert (
                await turn_completed(stub, request.session_id, "start-open-output")
            ).status == event_pb2.TURN_STATUS_COMPLETED

            # The periodic Session work scan must not become process/read polling.
            await asyncio.sleep(0.3)
            before = await count_process_reads(store)
            await asyncio.sleep(1.3)
            after = await count_process_reads(store)
            assert after == before

            release.write_text("")
            async for attempt in exception_attempts(timeout=5, interval=0.05):
                with attempt:
                    process = await store.process(process_id)
                    assert process is not None
                    assert process.status == "exited_unread"
                    assert process.buffered_output == b"late-output"

            await submit_input(
                stub, session_id=request.session_id, command_id="read-late-output", text="Read the late output."
            )
            async with await endpoint.next() as exchange:
                arguments = {"session_id": process_id, "yield_time_ms": 1}
                await exchange.send(
                    *response_stream(
                        [CustomToolCall("read", "exec", f"text(await tools.write_stdin({json.dumps(arguments)}));")],
                        model="test-model",
                    ).events
                )
            async with await endpoint.next() as exchange:
                outputs = [item for item in exchange.request.body["input"] if item["type"] == "custom_tool_call_output"]
                result = json.loads(outputs[-1]["output"][1]["text"])
                assert result["output"] == "late-output"
                assert result["exit_code"] == 0
                assert "session_id" not in result
                await exchange.send(*response_stream([Message("Late output read.")], model="test-model").events)
            assert (
                await turn_completed(stub, request.session_id, "read-late-output")
            ).status == event_pb2.TURN_STATUS_COMPLETED
        finally:
            release.touch()


async def test_unpolled_process_exit_releases_capacity_and_retains_output(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    config.max_live_sessions = 1
    release = tmp_path / "release-process"
    request = create_request(tmp_path)
    second = create_request(tmp_path)
    second.session_id = "11111111-1111-4111-8111-111111111111"
    async with service(config, database_url) as stub:
        for session in (request, second):
            await stub.harness_host.CreateSession(session, timeout=10)
        await submit_input(
            stub, session_id=request.session_id, command_id="background", text="Start a background process and answer."
        )
        async with await endpoint.next() as exchange:
            arguments = {
                "cmd": f"while [ ! -f {shlex.quote(str(release))} ]; do sleep 0.01; done; printf retained-output",
                "yield_time_ms": 1,
            }
            await exchange.send(
                *response_stream(
                    [CustomToolCall("background", "exec", f"text(await tools.exec_command({json.dumps(arguments)}));")],
                    model="test-model",
                ).events
            )
        async with await endpoint.next() as exchange:
            outputs = [item for item in exchange.request.body["input"] if item["type"] == "custom_tool_call_output"]
            process_id = json.loads(outputs[-1]["output"][1]["text"])["session_id"]
            await exchange.send(*response_stream([Message("Process started.")], model="test-model").events)
        assert (await turn_completed(stub, SESSION_ID, "background")).status == event_pb2.TURN_STATUS_COMPLETED
        process = await store.process(process_id)
        assert process is not None
        assert process.status == "running"
        await submit_input(
            stub, session_id=second.session_id, command_id="queued", text="Run once capacity is released."
        )
        release.write_text("")
        async with await endpoint.next() as exchange:
            assert any(
                item.get("content") == "Run once capacity is released." for item in exchange.request.body["input"]
            )
            await exchange.send(*response_stream([Message("Queued session ran.")], model="test-model").events)
        assert (await turn_completed(stub, second.session_id, "queued")).status == event_pb2.TURN_STATUS_COMPLETED
        process = await store.process(process_id)
        assert process is not None
        assert process.status == "exited_unread"
        assert process.buffered_output == b"retained-output"
        assert process.conversation_owner is not None
        await submit_input(
            stub, session_id=request.session_id, command_id="read-retained", text="Read the retained output."
        )
        async with await endpoint.next() as exchange:
            assert str(process_id) in json.dumps(exchange.request.body)
            await exchange.send(
                *response_stream(
                    [
                        CustomToolCall(
                            "read-retained",
                            "exec",
                            f"text(await tools.write_stdin({json.dumps({'session_id': process_id})}));",
                        )
                    ],
                    model="test-model",
                ).events
            )
        async with await endpoint.next() as exchange:
            outputs = [item for item in exchange.request.body["input"] if item["type"] == "custom_tool_call_output"]
            result = json.loads(outputs[-1]["output"][1]["text"])
            assert (result["output"], result["exit_code"]) == ("retained-output", 0)
            assert "session_id" not in result
            await exchange.send(*response_stream([Message("Retained output read.")], model="test-model").events)
        assert (await turn_completed(stub, SESSION_ID, "read-retained")).status == event_pb2.TURN_STATUS_COMPLETED
        process = await store.process(process_id)
        assert process is not None
        assert process.status == "exited"
        assert process.buffered_output == b""


def tool_outputs(body: dict[str, Any]) -> list[tuple[str, list[str]]]:
    """(call_id, text parts) per tool output; cell results lead with Codex's status header part."""
    return [
        (item["call_id"], [part["text"] for part in item["output"]])
        for item in body["input"]
        if item["type"] in {"custom_tool_call_output", "function_call_output"}
    ]


async def test_unknown_custom_call_returns_failure_and_preserves_live_state(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    request = create_request(tmp_path)
    release = tmp_path / "release-unknown-custom-process"
    process_id: int | None = None
    async with service(config, database_url) as stub:
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(
            stub, session_id=request.session_id, command_id="unknown-custom", text="Continue after an unknown tool."
        )
        try:
            async with await endpoint.next() as exchange:
                command = {
                    "cmd": f"while [ ! -f {shlex.quote(str(release))} ]; do sleep 0.01; done; printf retained-output",
                    "yield_time_ms": 1,
                    # Open stdin lets the sibling reach the process with a short write. An empty
                    # write_stdin poll waits at least 5 s (Codex parity): half of next()'s 10 s.
                    "tty": True,
                }
                source = (
                    'store("unknown-tool-state", "kept"); '
                    f"const started = await tools.exec_command({json.dumps(command)}); "
                    'store("unknown-tool-process", String(started.session_id)); '
                    "text(JSON.stringify(started));"
                )
                await exchange.send(
                    *response_stream([CustomToolCall("start-process", "exec", source)], model="test-model").events
                )

            async with await endpoint.next() as exchange:
                started = dict(tool_outputs(exchange.request.body))["start-process"]
                process_id = json.loads(started[-1])["session_id"]
                process = await store.process(process_id)
                assert process is not None
                assert process.status == "running"
                source = (
                    'if (load("unknown-tool-state") !== "kept") throw new Error("JavaScript state was lost"); '
                    'const process = await tools.write_stdin({session_id: Number(load("unknown-tool-process")), chars: "\\n", yield_time_ms: 1}); '
                    'text(JSON.stringify({state: load("unknown-tool-state"), process}));'
                )
                await exchange.send(
                    *response_stream(
                        [
                            CustomToolCall("missing-custom", "missing_custom_tool", "unused input"),
                            CustomToolCall("known-sibling", "exec", source),
                        ],
                        model="test-model",
                    ).events
                )

            async with await endpoint.next() as exchange:
                items = exchange.request.body["input"]
                unknown_output = next(
                    item
                    for item in items
                    if item.get("call_id") == "missing-custom" and item["type"].endswith("_output")
                )
                assert unknown_output["type"] == "custom_tool_call_output"
                unknown_text = "\n".join(part["text"] for part in unknown_output["output"])
                assert unknown_text == "unsupported custom tool call: missing_custom_tool"
                sibling = dict(tool_outputs(exchange.request.body))["known-sibling"]
                sibling_result = json.loads(sibling[-1])
                assert sibling_result["state"] == "kept"
                assert sibling_result["process"]["session_id"] == process_id
                assert "exit_code" not in sibling_result["process"]
                process = await store.process(process_id)
                assert process is not None
                assert process.status == "running"
                session = await store.get_session(request.session_id)
                assert not session.blocked
                [unknown_intent] = [
                    intent for intent in await store.cell_intents() if intent.request.call.call_id == "missing-custom"
                ]
                assert unknown_intent.result is not None
                output = unknown_intent.result.output
                assert output.HasField("success")
                assert not output.success
                assert output.HasField("dispatched")
                assert not output.dispatched
                await exchange.send(*response_stream([Message("continued")], model="test-model").events)

            assert (
                await turn_completed(stub, request.session_id, "unknown-custom")
            ).status == event_pb2.TURN_STATUS_COMPLETED
        finally:
            release.write_text("")

    events = await store.events(request.session_id, 0, limit=10000)
    failed_results = [
        entry.event.item_completed.tool
        for entry in events
        if entry.event.HasField("item_completed") and entry.event.item_completed.item_id == "missing-custom"
    ]
    assert len(failed_results) == 1
    assert not failed_results[0].succeeded
    assert "unsupported custom tool call: missing_custom_tool" in failed_results[0].output


def chat_completion(reply: str, *, tokens: int = 12, reasoning: str = "") -> tuple[SseEvent, SseEvent, SseEvent]:
    delta = {"content": reply}
    if reasoning:
        delta["reasoning_content"] = reasoning
    chunk = {"id": f"chat-{reply}", "choices": [{"index": 0, "delta": delta, "finish_reason": "stop"}]}
    usage = {"choices": [], "usage": {"total_tokens": tokens}}
    return (
        SseEvent("chunk", b"data: " + json.dumps(chunk).encode() + b"\n\n"),
        SseEvent("usage", b"data: " + json.dumps(usage).encode() + b"\n\n"),
        SseEvent("done", b"data: [DONE]\n\n"),
    )


@pytest.mark.parametrize("dialect", ["lite", "standard"])
async def test_json_exec_runs_shell_resumes_and_recovers(
    database_url: str,
    endpoint: Endpoint,
    config: config_pb2.Settings,
    tmp_path: Path,
    dialect: Literal["lite", "standard"],
) -> None:
    config = with_json_exec(config, dialect)
    Image.new("RGB", (1, 1), (255, 0, 0)).save(tmp_path / "small.png")
    request = create_request(tmp_path)
    request.spec.reasoning_effort = ""
    async with service(config, database_url) as stub:
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=request.session_id, command_id="standard-json", text="Run a shell command.")

        async with await endpoint.next() as exchange:
            body = exchange.request.body
            tools = body["input"][0]["tools"] if dialect == "lite" else body["tools"]
            assert len(tools) == 1
            assert tools[0]["type"] == "function"
            assert tools[0]["name"] == "exec"
            assert tools[0]["strict"] is False
            parameters = tools[0]["parameters"]
            assert parameters["type"] == "object"
            assert parameters["additionalProperties"] is False
            assert not parameters.get("required")
            assert set(parameters["properties"]) == {
                "code",
                "cell_id",
                "yield_time_ms",
                "max_output_tokens",
                "terminate",
            }
            properties = parameters["properties"]
            for name in ("code", "cell_id"):
                assert properties[name]["type"] == "string"
            for name in ("yield_time_ms", "max_output_tokens"):
                assert properties[name]["type"] == "integer"
                assert properties[name]["minimum"] == 0
            assert properties["terminate"]["type"] == "boolean"
            headers = {name.lower(): value for name, value in exchange.headers.items()}
            assert "x-codex-exclude" not in headers
            if dialect == "lite":
                assert body["reasoning"]["context"] == "all_turns"
                assert headers["x-openai-internal-codex-responses-lite"] == "true"
            else:
                assert "reasoning" not in body
                assert "include" not in body
                assert "client_metadata" not in body
                assert not any(item["type"] == "additional_tools" for item in body["input"])
                assert "x-openai-internal-codex-responses-lite" not in headers

            code = textwrap.dedent(
                """\
                text("before shell");
                notify("shell notification");
                const result = await tools.exec_command({
                  cmd: "sleep 0.4; printf json-shell-output",
                  yield_time_ms: 1000
                });
                text("quoted argument: \\"value\\"");
                text(result.output);
                """
            )
            await exchange.send(
                *response_stream(
                    [
                        FunctionCall(
                            "json-exec", "exec", {"code": code, "yield_time_ms": 100, "max_output_tokens": 1000}
                        )
                    ],
                    model="test-model",
                ).events
            )

        async with await endpoint.next() as exchange:
            body = exchange.request.body
            call_outputs = [
                item
                for item in body["input"]
                if item["type"] == "function_call_output" and item["call_id"] == "json-exec"
            ]
            assert len(call_outputs) == 1
            if dialect == "lite":
                assert isinstance(call_outputs[0]["output"], list)
                call_output_text = "\n".join(part["text"] for part in call_outputs[0]["output"])
            else:
                assert isinstance(call_outputs[0]["output"], str)
                call_output_text = call_outputs[0]["output"]
            assert "Script running with cell ID" in call_output_text
            cell_id_match = re.search(r"cell ID ([A-Za-z0-9_:-]+)", call_output_text)
            assert cell_id_match is not None

            # notify() is delivered once as an asynchronous developer message with JSON exec.
            assert not any(
                item["type"] == "custom_tool_call_output" and item.get("call_id") == "json-exec"
                for item in body["input"]
            )
            notification_messages = [
                item
                for item in body["input"]
                if item.get("type") == "message"
                and item.get("role") == "developer"
                and "shell notification" in str(item.get("content"))
            ]
            assert len(notification_messages) == 1
            await exchange.send(
                *response_stream(
                    [
                        FunctionCall(
                            "json-resume",
                            "exec",
                            {"cell_id": cell_id_match[1], "yield_time_ms": 1000, "max_output_tokens": 1000},
                        )
                    ],
                    model="test-model",
                ).events
            )

        async with await endpoint.next() as exchange:
            resumed = [
                item
                for item in exchange.request.body["input"]
                if item["type"] == "function_call_output" and item["call_id"] == "json-resume"
            ]
            assert len(resumed) == 1
            if dialect == "lite":
                assert isinstance(resumed[0]["output"], list)
                resumed_text = "\n".join(part["text"] for part in resumed[0]["output"])
            else:
                assert isinstance(resumed[0]["output"], str)
                resumed_text = resumed[0]["output"]
            assert "Script completed" in resumed_text
            assert 'quoted argument: "value"' in resumed_text
            assert "json-shell-output" in resumed_text
            await exchange.send(
                *response_stream(
                    [FunctionCall("json-error", "exec", {"code": 'throw new Error("recoverable script error");'})],
                    model="test-model",
                ).events
            )

        async with await endpoint.next() as exchange:
            failed = [
                item
                for item in exchange.request.body["input"]
                if item["type"] == "function_call_output" and item["call_id"] == "json-error"
            ]
            assert len(failed) == 1
            if dialect == "lite":
                assert isinstance(failed[0]["output"], list)
                failed_text = "\n".join(part["text"] for part in failed[0]["output"])
            else:
                assert isinstance(failed[0]["output"], str)
                failed_text = failed[0]["output"]
            assert "Script failed" in failed_text
            assert "recoverable script error" in failed_text
            await exchange.send(
                *response_stream(
                    [
                        FunctionCall(
                            "json-image",
                            "exec",
                            {"code": 'const viewed = await tools.view_image({path: "small.png"}); image(viewed);'},
                        )
                    ],
                    model="test-model",
                ).events
            )

        async with await endpoint.next() as exchange:
            image_output = [
                item
                for item in exchange.request.body["input"]
                if item["type"] == "function_call_output" and item["call_id"] == "json-image"
            ]
            assert len(image_output) == 1
            assert isinstance(image_output[0]["output"], list)
            assert any(part["type"] == "input_image" for part in image_output[0]["output"])
            await exchange.send(
                *response_stream(
                    [Message("Recovered after the script error and saw the image.")], model="test-model"
                ).events
            )

        assert (
            await turn_completed(stub, request.session_id, "standard-json")
        ).status == event_pb2.TURN_STATUS_COMPLETED


async def test_notify_outputs_follow_the_step_that_emitted_them(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, tmp_path: Path
) -> None:
    request = create_request(tmp_path)
    async with service(config, database_url) as stub:
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=request.session_id, command_id="notify", text="Notify from cells.")
        async with await endpoint.next() as exchange:
            await exchange.send(
                *response_stream(
                    [CustomToolCall("completed", "exec", 'notify("progress"); text("final");')], model="test-model"
                ).events
            )
        async with await endpoint.next() as exchange:
            (exec_call, exec_parts), notification = tool_outputs(exchange.request.body)
            assert exec_call == "completed"
            assert exec_parts[0].startswith("Script completed")
            assert exec_parts[1:] == ["final"]
            assert notification == ("completed", ["progress"])
            # The cell outlasts its 10 ms yield until the test releases it.
            source = (
                '// @exec: {"yield_time_ms": 10}\n'
                'await tools.exec_command({cmd: "while [ ! -e release-late ]; do sleep 0.05; done", yield_time_ms: 30000});\n'
                'notify("late");\n'
                'text("done");'
            )
            await exchange.send(
                *response_stream([CustomToolCall("yielded", "exec", source)], model="test-model").events
            )
        async with await endpoint.next() as exchange:
            outputs = tool_outputs(exchange.request.body)
            assert "late" not in json.dumps(outputs)
            match = re.search(r"cell ID ([A-Za-z0-9_:-]+)", outputs[-1][1][0])
            assert match is not None
            (tmp_path / "release-late").touch()
            await exchange.send(
                *response_stream(
                    [FunctionCall("wait", "wait", {"cell_id": match[1], "yield_time_ms": 10000})], model="test-model"
                ).events
            )
        async with await endpoint.next() as exchange:
            # The yielded cell's notification belongs to its exec call but follows the wait output.
            (wait_call, wait_parts), notification = tool_outputs(exchange.request.body)[-2:]
            assert wait_call == "wait"
            assert wait_parts[0].startswith("Script completed")
            assert wait_parts[1:] == ["done"]
            assert notification == ("yielded", ["late"])
            assert "Active execution handles: " not in json.dumps(exchange.request.body["input"])
            await exchange.send(*response_stream([Message("notified")], model="test-model").events)
        assert (await turn_completed(stub, request.session_id, "notify")).status == event_pb2.TURN_STATUS_COMPLETED


async def test_interrupt_preserves_another_sessions_live_command(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, tmp_path: Path
) -> None:
    first = create_request(tmp_path)
    second = create_request(tmp_path)
    second.session_id = "ad901ef2-5cf6-443a-b456-f15fa74c9b07"
    async with service(config, database_url) as stub:
        for request in (first, second):
            await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=first.session_id, command_id="first", text="Start a long cell.")
        async with await endpoint.next() as exchange:
            source = '// @exec: {"yield_time_ms": 10}\nawait new Promise(() => {});'
            await exchange.send(
                *response_stream([CustomToolCall("pending", "exec", source)], model="test-model").events
            )

        # Hold the first Session's next sampling step while the second starts a command.
        async with await endpoint.next() as held:
            assert "Script running" in json.dumps(tool_outputs(held.request.body))
            await submit_input(stub, session_id=second.session_id, command_id="second", text="Wait for release.")
            async with await endpoint.next() as exchange:
                source = (
                    '// @exec: {"yield_time_ms": 30000}\n'
                    'const result = await tools.exec_command({cmd: "touch started; '
                    'while [ ! -e release ]; do sleep 0.05; done; echo survived", yield_time_ms: 30000});\n'
                    "text(result.output);"
                )
                await exchange.send(
                    *response_stream([CustomToolCall("live", "exec", source)], model="test-model").events
                )
            try:
                async for attempt in exception_attempts(timeout=10, interval=0.05):
                    with attempt:
                        assert (tmp_path / "started").exists()
                await stub.harness_host.InterruptTurn(
                    harness_host_pb2.InterruptTurnRequest(
                        session_id=first.session_id, command_id="stop", turn_id="first"
                    ),
                    timeout=10,
                )
                assert (
                    await turn_completed(stub, first.session_id, "first")
                ).status == event_pb2.TURN_STATUS_INTERRUPTED
            finally:
                (tmp_path / "release").touch()
        async with await endpoint.next() as exchange:
            assert "survived" in json.dumps(dict(tool_outputs(exchange.request.body))["live"])
            await exchange.send(*response_stream([Message("done")], model="test-model").events)
        assert (await turn_completed(stub, second.session_id, "second")).status == event_pb2.TURN_STATUS_COMPLETED


async def test_interrupt_discards_queued_notify_output(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    request = create_request(tmp_path)
    async with service(config, database_url) as stub:
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(
            stub, session_id=request.session_id, command_id="interrupted", text="Notify, then get interrupted."
        )
        async with await endpoint.next() as exchange:
            # The cell notifies only once the test releases it, after the next step is held.
            source = (
                '// @exec: {"yield_time_ms": 10}\n'
                'await tools.exec_command({cmd: "while [ ! -e release ]; do sleep 0.05; done", yield_time_ms: 30000});\n'
                'notify("discard" + "ed-marker");\n'
                "await new Promise(() => {});"
            )
            await exchange.send(
                *response_stream([CustomToolCall("pending", "exec", source)], model="test-model").events
            )
        async with await endpoint.next() as exchange:
            # Holding this sampling step keeps the notification queued until the interrupt.
            (tmp_path / "release").touch()
            async for attempt in exception_attempts(timeout=10, interval=0.01):
                with attempt:
                    assert await store.queued_notifications(request.session_id) == ["discarded-marker"]
            await stub.harness_host.InterruptTurn(
                harness_host_pb2.InterruptTurnRequest(
                    session_id=request.session_id, command_id="interrupt", turn_id="interrupted"
                ),
                timeout=10,
            )
            assert (
                await turn_completed(stub, request.session_id, "interrupted")
            ).status == event_pb2.TURN_STATUS_INTERRUPTED
        assert await store.queued_notifications(request.session_id) == []

    # Re-open the durable Session on a new sampler. A discarded notification must
    # neither wake it nor become part of the next provider request.
    async with service(config, database_url) as stub:
        await submit_input(stub, session_id=request.session_id, command_id="next", text="Continue after interruption")
        async with await endpoint.next() as exchange:
            prompt = json.dumps(exchange.request.body["input"])
            assert "Continue after interruption" in prompt
            assert "discarded-marker" not in prompt
            await exchange.send(*response_stream([Message("continued")], model="test-model").events)
        assert (await turn_completed(stub, request.session_id, "next")).status == event_pb2.TURN_STATUS_COMPLETED
        assert await store.queued_notifications(request.session_id) == []
    settled = [
        entry.event.boundary_record.direction
        for entry in await store.events(request.session_id, 0, limit=10000)
        if entry.event.boundary_record.boundary == "notification"
    ]
    assert settled == ["discarded"]


async def test_view_image_reads_executor_file_and_prepares_cell_image(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    oversized = io.BytesIO()
    Image.new("RGB", (3000, 1000), (255, 0, 0)).save(oversized, format="PNG")
    (tmp_path / "oversized.png").write_bytes(oversized.getvalue())
    (tmp_path / "notes.txt").write_text("not an image")
    source = textwrap.dedent(
        """\
        const viewed = await tools.view_image({path: "oversized.png"});
        text(viewed.detail);
        image(viewed);
        for (const path of ["missing.png", "notes.txt"]) {
          try {
            await tools.view_image({path});
          } catch {
            text(`rejected ${path}`);
          }
        }
        """
    )
    async with service(config, database_url) as stub:
        request = create_request(tmp_path)
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=request.session_id, command_id="view-image", text="Look at the image.")
        async with await endpoint.next() as exchange:
            await exchange.send(
                *response_stream([CustomToolCall("view-image", "exec", source)], model="test-model").events
            )
        async with await endpoint.next() as exchange:
            (output,) = [item for item in exchange.request.body["input"] if item["type"] == "custom_tool_call_output"]
            # The first part is the cell's status header.
            texts = [part["text"] for part in output["output"][1:] if part["type"] == "input_text"]
            assert texts == ["high", "rejected missing.png", "rejected notes.txt"]
            (shown,) = [part for part in output["output"] if part["type"] == "input_image"]
            header, encoded = shown["image_url"].split(",", 1)
            assert header == "data:image/png;base64"
            # 3000x1000 exceeds high detail's 2048-pixel bound; the aspect ratio is kept.
            assert Image.open(io.BytesIO(base64.b64decode(encoded))).size == (2048, 683)
            await exchange.send(*response_stream([Message("Seen.")], model="test-model").events)
        assert (await turn_completed(stub, SESSION_ID, "view-image")).status == event_pb2.TURN_STATUS_COMPLETED
        # Nested read evidence keeps digests, not the file's bytes.
        file_base64 = base64.b64encode(oversized.getvalue()).decode()
        assert not [
            intent
            for intent in await store.intents()
            if (intent.request is not None and file_base64.encode() in intent.request.SerializeToString())
            or (intent.result is not None and file_base64.encode() in intent.result.SerializeToString())
        ]
        assert not [
            intent
            for intent in await store.tool_intents()
            if intent.result is not None and file_base64.encode() in intent.result.SerializeToString()
        ]
        assert not [
            intent
            for intent in await store.cell_intents()
            if intent.result is not None and file_base64.encode() in intent.result.SerializeToString()
        ]
        file_bytes = oversized.getvalue()
        assert not [
            intent
            for intent in await store.executor_intents()
            if file_bytes in intent.request.SerializeToString()
            or (intent.result is not None and file_bytes in intent.result.SerializeToString())
        ]


async def test_input_yields_a_running_cell_and_joins_the_turn(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    request = create_request(tmp_path)
    async with service(config, database_url) as stub:
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=request.session_id, command_id="steered", text="Run a long cell.")
        async with await endpoint.next() as exchange:
            # The cell never settles and would hold its observation for its whole yield time.
            source = '// @exec: {"yield_time_ms": 300000}\nawait new Promise(() => {});'
            await exchange.send(*response_stream([CustomToolCall("long", "exec", source)], model="test-model").events)
        await submit_input(stub, session_id=request.session_id, command_id="steer", text="Read this instead.")
        async with await endpoint.next() as exchange:
            body_input = exchange.request.body["input"]
            (call_id, parts) = tool_outputs(exchange.request.body)[-1]
            assert call_id == "long"
            match = re.search(r"cell ID ([A-Za-z0-9_:-]+)", parts[0])
            assert match is not None
            steering = [index for index, item in enumerate(body_input) if item.get("content") == "Read this instead."]
            assert len(steering) == 1
            exec_output = next(
                index for index, item in enumerate(body_input) if item.get("call_id") == "long" and "output" in item
            )
            assert exec_output < steering[0]
            await exchange.send(
                *response_stream(
                    [FunctionCall("stop", "wait", {"cell_id": match[1], "terminate": True})], model="test-model"
                ).events
            )
        async with await endpoint.next() as exchange:
            stop_call, stop_parts = tool_outputs(exchange.request.body)[-1]
            assert stop_call == "stop"
            assert stop_parts[0].startswith("Script terminated")
            assert "Active execution handles: " not in json.dumps(exchange.request.body["input"])
            await exchange.send(*response_stream([Message("steered")], model="test-model").events)
        assert (await turn_completed(stub, request.session_id, "steered")).status == event_pb2.TURN_STATUS_COMPLETED
        steer = await store.get_command(request.session_id, "steer")
        assert steer.outcome == sampler_pb2.COMMAND_OUTCOME_APPLIED


if __name__ == "__main__":
    pytest_bazel.main()

# Generated protobuf stubs require their direct typing dependency.
# gazelle:include_dep @pypi//protobuf
