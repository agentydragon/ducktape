"""Codex in Responses WebSocket mode, as `supports_websockets` on the Agentplane provider turns it on.

Over HTTP every request resends the thread's whole input. On a socket, each request after the first
names the response it continues in `previous_response_id` and carries only the items added since.
"""

from __future__ import annotations

import pytest_bazel

from agentplane.env.native.codex import wire
from agentplane.env.native.codex.testing import frames, responses_sse
from agentplane.env.native.codex.testing.harness import CodexHarness
from agentplane.env.native.codex.testing.model import MODEL
from agentplane.env.native.codex.testing.responses import OpenAIResponses

FIRST_INPUT = "Run the probe command."
SECOND_INPUT = "Reply with exactly: CODEX_WEBSOCKET_SECOND_OK"


async def test_websocket_requests_continue_previous_response(
    codex: CodexHarness, openai_responses: OpenAIResponses
) -> None:
    async with codex.start(openai_responses, websockets=True) as run:
        turn = await run.start_turn(FIRST_INPUT)

        # A prewarm prepares the thread's state without sampling; the first sampled call continues it.
        prewarm = await openai_responses.await_next_socket_call()
        assert prewarm.request.generate is False
        assert prewarm.request.previous_response_id is None
        prewarmed = responses_sse.response_stream([], model=MODEL)
        await prewarm.send(prewarmed)

        first = await openai_responses.await_next_socket_call()
        assert first.request.previous_response_id == responses_sse.response_id(prewarmed)
        assert first.request.messages("user")[-1].text == FIRST_INPUT
        assert first.request.client_metadata.thread_id == run.thread_id
        assert first.request.client_metadata.turn_id == turn.id
        called = responses_sse.response_stream(
            [responses_sse.FunctionCall("call_test_1", "exec_command", {"cmd": "printf 'WEBSOCKET_PROBE\\n'"})],
            model=MODEL,
        )
        await first.send(called)

        tool_result = await openai_responses.await_next_socket_call()
        assert tool_result.socket == first.socket
        assert tool_result.request.previous_response_id == responses_sse.response_id(called)
        assert tool_result.request.item_kinds == ["function_call_output"]
        assert "WEBSOCKET_PROBE" in tool_result.request.function_call_outputs[0].output
        answered = responses_sse.response_stream([responses_sse.Message("CODEX_WEBSOCKET_FIRST_OK")], model=MODEL)
        await tool_result.send(answered)
        assert (await turn.completed()).params.turn.status is wire.TurnStatus.COMPLETED

        # The next turn reuses the socket and sends only its new user message.
        second_turn = await run.start_turn(SECOND_INPUT)
        second = await openai_responses.await_next_socket_call()
        assert second.socket == first.socket
        assert second.request.previous_response_id == responses_sse.response_id(answered)
        assert second.request.item_kinds == ["message:user"]
        assert second.request.messages("user")[0].text == SECOND_INPUT
        assert second.request.client_metadata.turn_id == second_turn.id
        await second.send(
            responses_sse.response_stream([responses_sse.Message("CODEX_WEBSOCKET_SECOND_OK")], model=MODEL)
        )
        assert (await second_turn.completed()).params.turn.status is wire.TurnStatus.COMPLETED

    handshake = {name.lower(): value for name, value in openai_responses.socket_handshakes[0].items()}
    assert handshake["authorization"] == "Bearer test-key"
    assert handshake["openai-beta"] == "responses_websockets=2026-02-06"
    assert len(openai_responses.socket_handshakes) == 1
    frames.assert_success(run.native_frames(), "CODEX_WEBSOCKET_SECOND_OK")


if __name__ == "__main__":
    pytest_bazel.main()
