"""Gateway recovery evidence survives code-mode wait boundaries."""

import asyncio
import json
from collections.abc import AsyncIterator
from contextlib import aclosing
from dataclasses import replace
from typing import Literal, cast
from unittest.mock import AsyncMock, MagicMock, create_autospec

import pytest
import pytest_bazel

from agentplane.history_service.api.history import history_service_pb2
from agentplane.native.codex.testing.requests import ResponsesRequest
from agentplane.native.testing.model_endpoint import ModelExchange
from agentplane.proto import event_pb2
from agentplane.system_tests.scenarios import gateway_recovery
from agentplane.system_tests.scenarios.session import follow_history_entries
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.scripted_model import ModelRequest, ToolOutput

# gazelle:include_dep @pypi//protobuf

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


async def test_history_follower_resumes_after_covered_cursor() -> None:
    deployed = MagicMock()
    starts: list[int] = []
    closed: list[int] = []

    async def follow(session_id: str, *, after_cursor: int) -> AsyncIterator[history_service_pb2.FollowSessionResponse]:
        assert session_id == "session"
        starts.append(after_cursor)
        try:
            if len(starts) == 1:
                page = history_service_pb2.FollowSessionResponse(through_cursor=18)
                page.entries.entries.add(cursor=18)
                yield page
                # The next two cursors were removed and have no entries to yield.
                removed = history_service_pb2.FollowSessionResponse(through_cursor=18)
                removed.removed.first = 19
                removed.removed.last = 20
                yield removed
                caught_up = history_service_pb2.FollowSessionResponse(through_cursor=20)
                caught_up.caught_up.SetInParent()
                yield caught_up
                renew = history_service_pb2.FollowSessionResponse(through_cursor=20)
                renew.reconnect_required.SetInParent()
                yield renew
            else:
                assert after_cursor == 20
                page = history_service_pb2.FollowSessionResponse(through_cursor=21)
                page.entries.entries.add(cursor=21)
                yield page
        finally:
            closed.append(after_cursor)

    deployed.history.follow_session.side_effect = follow
    async with aclosing(follow_history_entries(deployed, "session", after_cursor=17)) as entries:
        assert (await anext(entries)).cursor == 18
        assert (await anext(entries)).cursor == 21
    assert starts == closed == [17, 20]


def _executor_event(correlation_id: str, direction: str, **payload: str) -> history_service_pb2.FollowSessionResponse:
    frame = history_service_pb2.FollowSessionResponse()
    frame.entries.entries.add().event.boundary_record.CopyFrom(
        event_pb2.BoundaryRecord(
            boundary="executor",
            direction=direction,
            correlation_id=correlation_id,
            fragment_count=1,
            payload=json.dumps(payload).encode(),
        )
    )
    return frame


@pytest.mark.parametrize("expect", ["resume", "replacement"])
async def test_recovery_waits_for_a_matching_completed_initialize(expect: Literal["resume", "replacement"]) -> None:
    started = asyncio.Event()
    published = asyncio.Event()
    matching_result = asyncio.Event()
    old_session = "original-session"
    expected_id = "replacement-session" if expect == "replacement" else old_session
    closed = asyncio.Event()
    deployed = MagicMock()

    async def follow(session_id: str, *, after_cursor: int) -> AsyncIterator[history_service_pb2.FollowSessionResponse]:
        started.set()
        assert session_id == "session"
        assert after_cursor == 17
        try:
            await published.wait()
            yield _executor_event("other", "result", outcome="completed", execution_session_id=expected_id)
            yield _executor_event("init", "dispatch", method="initialize", resume_session_id=old_session)
            yield _executor_event("init", "result", outcome="failed", execution_session_id=expected_id)
            if expect == "resume":
                yield _executor_event("fresh", "dispatch", method="initialize")
                yield _executor_event("fresh", "result", outcome="completed", execution_session_id=old_session)
            yield _executor_event("mismatch", "dispatch", method="initialize", resume_session_id=old_session)
            yield _executor_event(
                "mismatch",
                "result",
                outcome="completed",
                execution_session_id=old_session if expect == "replacement" else "other-session",
            )
            yield _executor_event("retry", "dispatch", method="initialize", resume_session_id=old_session)
            matching_result.set()
            yield _executor_event("retry", "result", outcome="completed", execution_session_id=expected_id)

        finally:
            closed.set()

    deployed.history.follow_session.side_effect = follow
    result = asyncio.create_task(
        gateway_recovery._wait_for_native_session(deployed, "session", 17, old_session, expect=expect)
    )
    await started.wait()
    published.set()
    assert await result == expected_id
    assert matching_result.is_set()
    assert closed.is_set()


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
