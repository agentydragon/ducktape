"""Gateway recovery evidence survives code-mode wait boundaries."""

import asyncio
import json
from collections.abc import AsyncIterator
from dataclasses import replace
from types import SimpleNamespace
from typing import Any, cast
from unittest.mock import AsyncMock, MagicMock, create_autospec

import pytest
import pytest_bazel

from agentplane.native.codex.testing.requests import ResponsesRequest
from agentplane.native.testing.model_endpoint import ModelExchange
from agentplane.system_tests.scenarios import gateway_recovery
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.scripted_model import ModelRequest, ToolOutput

_NOTICE = (
    "The retained exec-server session was definitively lost. Its live process handles have been abandoned; "
    "their remote state is unknown unless explicitly reported, and no mutation was replayed."
)


def request(call_id: str, status: str) -> ModelRequest[ResponsesRequest]:
    exchange = create_autospec(ModelExchange, instance=True)
    exchange.__aenter__.return_value = exchange
    return ModelRequest(
        _exchange=exchange,
        model="model",
        effort=None,
        system_text="",
        user_texts=[],
        assistant_texts=[],
        reasoning_texts=[],
        tool_outputs=[ToolOutput(call_id, [status])],
        tool_calls=[],
        streaming=True,
    )


@pytest.mark.parametrize("notice_channel", ["earlier tool", "developer", "user", "final tool"])
async def test_follow_cell_preserves_notice_across_wait_call_ids(notice_channel: str) -> None:
    initial = request("probe", "Script running with cell ID retained-cell")
    waiting = request("probe-wait-1", "Script running with cell ID retained-cell")
    failure = 'Script failed\nretained exec-server session "native-session" was definitively lost'
    settled = request("probe-wait-1-wait-2", failure)
    match notice_channel:
        case "earlier tool":
            # A late notice in the final request still names the preceding wait.
            settled.tool_outputs.append(ToolOutput("probe-wait-1", [_NOTICE]))
        case "developer":
            waiting = replace(waiting, system_text=_NOTICE)
        case "user":
            waiting.user_texts.append(_NOTICE)
        case "final tool":
            settled.tool_outputs.append(ToolOutput("probe-wait-1-wait-2", [_NOTICE]))
    model: CodexModel = create_autospec(CodexModel, instance=True)
    cast(AsyncMock, model.request).side_effect = [waiting, settled]

    final_request, output_text, visible, final_output = await gateway_recovery.follow_code_mode_cell(
        model, initial, "probe", timeout_s=1
    )

    assert final_request is settled
    assert final_output is settled.tool_outputs[0]
    assert final_output.blocks == [failure]
    assert failure in output_text
    assert _NOTICE in visible
    assert cast(AsyncMock, model.request).await_count == 2
    for previous, call_id in [(initial, "probe-wait-1"), (waiting, "probe-wait-1-wait-2")]:
        send = cast(AsyncMock, previous._exchange.send)
        send.assert_awaited_once()
        assert send.await_args is not None
        (item,) = [
            json.loads(event.data.removeprefix(b"data: "))["item"]
            for event in send.await_args.args
            if event.kind == "response.output_item.done"
        ]
        assert item["name"] == "wait"
        assert item["call_id"] == call_id
        assert json.loads(item["arguments"])["cell_id"] == "retained-cell"


@pytest.mark.parametrize("replacement", [False, True])
async def test_resume_assertions_wait_for_later_events(replacement: bool) -> None:
    started = asyncio.Event()
    published = asyncio.Event()
    old_session = "original-session"
    completed_session = "replacement-session" if replacement else old_session
    event_stream = MagicMock()

    def follow_events(request: Any, *, timeout: int) -> AsyncIterator[Any]:
        async def stream() -> AsyncIterator[Any]:
            started.set()
            if not request.follow:
                return
            await published.wait()
            for direction, payload in (
                ("dispatch", {"method": "initialize", "resume_session_id": old_session}),
                ("result", {"outcome": "completed", "execution_session_id": completed_session}),
            ):
                boundary = SimpleNamespace(
                    boundary="executor",
                    direction=direction,
                    correlation_id="call",
                    fragment_count=1,
                    payload=json.dumps(payload).encode(),
                )
                event = SimpleNamespace(boundary_record=boundary, HasField=lambda _: True)
                yield SimpleNamespace(entry=SimpleNamespace(event=event))

        event_stream.__aiter__.side_effect = stream
        return event_stream

    deployed = cast(Any, SimpleNamespace(sampler_admin=SimpleNamespace(FollowEvents=follow_events)))
    result: asyncio.Task[str] | asyncio.Task[None]
    if replacement:
        result = asyncio.create_task(
            gateway_recovery._assert_replacement_native_session_started(deployed, "session", 17, old_session)
        )
    else:
        result = asyncio.create_task(
            gateway_recovery._assert_original_native_session_resumed(deployed, "session", 17, old_session)
        )
    await started.wait()
    published.set()
    actual = await result
    if replacement:
        assert actual == completed_session
    else:
        event_stream.cancel.assert_called_once_with()


@pytest.mark.parametrize("success", [False, True])
async def test_gateway_process_start_requires_successful_live_handle(success: bool) -> None:
    call_id = "start-budget-process"
    initial = request("initial", "setup complete")
    if success:
        blocks = ["Script completed\nWall time 1.0 seconds\nOutput:\n", '{"session_id":20308,"output":""}']
    else:
        refusal = {
            "method": "process/start",
            "phase": "connection",
            "execution_session_id": "native-session",
            "request_outcome": "not_dispatched",
            "environment_state": "STATE_NOT_READY",
        }
        blocks = ["Script failed\nWall time 2.3 seconds\nOutput:\n", "Script error:\n" + json.dumps(refusal)]
    response = replace(request(call_id, ""), tool_outputs=[ToolOutput(call_id, blocks)])
    model: CodexModel = create_autospec(CodexModel, instance=True)
    cast(AsyncMock, model.request).return_value = response

    start = gateway_recovery._start_gateway_process(
        model,
        initial,
        call_id=call_id,
        command="printf marker",
        process_handle="original-handle",
        result_expression="started",
    )
    if success:
        assert await start is response
    else:
        with pytest.raises(AssertionError, match="STATE_NOT_READY"):
            await start


if __name__ == "__main__":
    pytest_bazel.main()
