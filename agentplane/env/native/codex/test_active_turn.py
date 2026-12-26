"""Codex joins active-turn input and exposes a separate thread-addressed steer operation.

The tests distinguish input joined during a tool from `turn/steer`, and verify that interrupting
an in-flight model request aborts it and drops joined inputs before the next model request.
"""

from __future__ import annotations

import pytest_bazel

from agentplane.env.native.codex import scenarios, wire
from agentplane.env.native.codex.testing import frames, responses_sse
from agentplane.env.native.codex.testing.harness import CodexHarness
from agentplane.env.native.codex.testing.model import MODEL
from agentplane.env.native.codex.testing.responses import OpenAIResponses

WAIT_COMMAND = 'sh -c \'printf "wait_started\\n"; sleep 3; printf "wait_finished\\n"\''
SECOND_INPUT = "Reply ONLY SECOND_INPUT_OBSERVED after current work."
STEER_INPUT = "Reply ONLY STEERED after the current tool action."
INTERRUPTED_QUEUE_FIRST = "Reply only after seeing CODEX_INTERRUPTED_QUEUE_FIRST."
INTERRUPTED_QUEUE_SECOND = "Reply only after seeing CODEX_INTERRUPTED_QUEUE_SECOND."
INTERRUPT_RECOVERY = "Reply with exactly: CODEX_INTERRUPT_QUEUE_RECOVERY_OK"
INTERRUPTED_INITIAL = "Wait; do not answer early."


def _wait_call() -> responses_sse.FunctionCall:
    return responses_sse.FunctionCall("call_test_1", "exec_command", {"cmd": WAIT_COMMAND})


async def test_second_input_during_a_tool_joins_the_running_turn(
    codex: CodexHarness, openai_responses: OpenAIResponses
) -> None:
    async with codex.start(openai_responses) as run:
        turn = await run.start_turn("Wait with the shell.")

        async with await openai_responses.await_next_request() as exchange:
            stream = responses_sse.response_stream([_wait_call()], model=MODEL)
            events = run.events()
            await exchange.send(*stream.events)
        assert (await events.command_started(turn.id)).params.turn_id == turn.id

        # The second turn/start is accepted as input for the turn already running.
        assert (await run.start_turn(SECOND_INPUT)).id == turn.id

        async with await openai_responses.await_next_request() as exchange:
            request = exchange.request
            assert request.item_kinds == [
                "message:developer",
                "message:user",
                "function_call",
                "function_call_output",
                "message:user",
            ]
            assert [message.text for message in request.messages("developer")] == [scenarios.BASE_INSTRUCTIONS]
            assert request.function_call_outputs[0].call_id == "call_test_1"
            assert "wait_finished" in request.function_call_outputs[0].output
            assert request.messages("user")[-1].text == SECOND_INPUT
            stream = responses_sse.response_stream([responses_sse.Message("SECOND_INPUT_OBSERVED")], model=MODEL)
            await exchange.send(*stream.events)

        assert (await turn.completed()).params.turn.status is wire.TurnStatus.COMPLETED
        assert run.running
    captured = run.native_frames()
    frames.assert_success(captured, "SECOND_INPUT_OBSERVED")
    assert len(frames.assert_item_lifecycles(captured, wire.UserMessageItem)) == 2
    assert len(frames.completed_turns(captured)) == 1


async def test_steer_during_a_tool_joins_the_running_turn(
    codex: CodexHarness, openai_responses: OpenAIResponses
) -> None:
    async with codex.start(openai_responses) as run:
        turn = await run.start_turn("Wait with the shell.")

        async with await openai_responses.await_next_request() as exchange:
            stream = responses_sse.response_stream([_wait_call()], model=MODEL)
            events = run.events()
            await exchange.send(*stream.events)
        await events.command_started(turn.id)

        response = await run.steer(turn, STEER_INPUT)
        assert response.result == {"turnId": turn.id}

        async with await openai_responses.await_next_request() as exchange:
            request = exchange.request
            assert request.item_kinds == [
                "message:developer",
                "message:user",
                "function_call",
                "function_call_output",
                "message:user",
            ]
            assert [message.text for message in request.messages("developer")] == [scenarios.BASE_INSTRUCTIONS]
            assert request.messages("user")[-1].text == STEER_INPUT
            stream = responses_sse.response_stream([responses_sse.Message("STEERED")], model=MODEL)
            await exchange.send(*stream.events)

        assert (await turn.completed()).params.turn.status is wire.TurnStatus.COMPLETED
    captured = run.native_frames()
    frames.assert_success(captured, "STEERED")
    assert len(frames.completed_turns(captured)) == 1


async def test_interrupt_aborts_the_in_flight_model_call(
    codex: CodexHarness, openai_responses: OpenAIResponses
) -> None:
    async with codex.start(openai_responses) as run:
        turn = await run.start_turn("Wait; do not answer early.")
        await turn.started()

        async with await openai_responses.await_next_request() as exchange:
            assert (await run.interrupt(turn)).error is None
            await exchange.wait_client_closed()

        assert (await turn.completed()).params.turn.status is wire.TurnStatus.INTERRUPTED
        assert run.running
    captured = run.native_frames()
    assert not frames.agent_texts(captured)


async def test_interrupt_drops_joined_inputs_before_the_next_model_request(
    codex: CodexHarness, openai_responses: OpenAIResponses
) -> None:
    """Joined active-turn inputs vanish when their turn is interrupted before model consumption."""
    async with codex.start(openai_responses) as run:
        turn = await run.start_turn(INTERRUPTED_INITIAL)
        await turn.started()
        async with await openai_responses.await_next_request() as initial_exchange:
            for text in (INTERRUPTED_QUEUE_FIRST, INTERRUPTED_QUEUE_SECOND):
                assert (await run.start_turn(text)).id == turn.id

            assert (await run.interrupt(turn)).error is None
            await initial_exchange.wait_client_closed()
            assert (await turn.completed()).params.turn.status is wire.TurnStatus.INTERRUPTED

        recovery = await run.start_turn(INTERRUPT_RECOVERY)
        async with await openai_responses.await_next_request() as recovery_exchange:
            assert recovery_exchange.request.item_kinds == [
                "message:developer",
                "message:user",
                "message:user",
                "message:user",
            ]
            assert [message.text for message in recovery_exchange.request.messages("developer")] == [
                scenarios.BASE_INSTRUCTIONS
            ]
            assert [message.text for message in recovery_exchange.request.messages("user")] == [
                INTERRUPTED_INITIAL,
                frames.INTERRUPTED_TURN_MARKER,
                INTERRUPT_RECOVERY,
            ]
            stream = responses_sse.response_stream(
                [responses_sse.Message("CODEX_INTERRUPT_QUEUE_RECOVERY_OK")], model=MODEL
            )
            await recovery_exchange.send(*stream.events)
            assert (await recovery.completed()).params.turn.status is wire.TurnStatus.COMPLETED


if __name__ == "__main__":
    pytest_bazel.main()
