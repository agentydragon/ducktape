"""Exercise both players and the call log of the Twenty Questions eval."""

import json
from pathlib import Path

import pytest
import pytest_bazel

from openai_utils.model import UserMessage
from openai_utils.testing.responses import DecoratorMock, PlayGen, raw_tool_roundtrip
from skills.info_gathering.evals.twenty_questions.direct_provider import DirectToolProvider
from skills.info_gathering.evals.twenty_questions.twenty_questions import Correct, Timeout, run_twenty_questions


def _calls(output_dir: Path) -> list[dict]:
    (path,) = output_dir.glob("*_calls.jsonl")
    return [json.loads(line) for line in path.read_text().splitlines()]


@pytest.mark.parametrize("answers", [("no", "yes", "no"), ("no", None)], ids=["turn-limit", "second-answer-missing"])
async def test_timeout(tmp_path, answers: tuple[str | None, ...]):
    """A simulator that skips its tool must not replay its previous answer."""

    @DecoratorMock
    def model(m: DecoratorMock) -> PlayGen:
        yield None
        for i, answer in enumerate(answers, start=1):
            yield m.assistant_text(f"Question {i}?")
            if answer is None:
                yield m.assistant_text("No tool call")
                return
            yield m.tool_call("answer", {"response": answer})

    summary = await run_twenty_questions(
        name="test_timeout",
        model=model,
        agent_system="Guess the object.",
        first_user_message="Play 20 Questions.",
        sim_system="The secret is: wrench",
        turn_limit=3,
        output_dir=tmp_path,
        agent_tool_provider=DirectToolProvider(),
    )

    assert summary.result == Timeout(limit=3)
    assert summary.turns == len(answers)
    assert [row["player"] for row in _calls(tmp_path)] == ["guesser", "simulator"] * summary.turns


async def test_success_on_turn_2(tmp_path):
    @DecoratorMock
    def model(m: DecoratorMock) -> PlayGen:
        guesser = yield None
        assert guesser.tool_choice == "auto"
        simulator = yield m.assistant_text("Is it a US state?")
        assert simulator.tool_choice == "required"
        assert simulator.input[-1] == UserMessage.text("Is it a US state?")
        again = yield m.tool_call("answer", {"response": "yes"})
        assert again.input[-1] == UserMessage.text("yes")
        yield m.assistant_text("My answer is: New Mexico")
        yield m.tool_call("correct_answer", {})

    summary = await run_twenty_questions(
        name="test_success",
        model=model,
        agent_system="Guess the state.",
        first_user_message="Play 20 Questions. I'm thinking of a US state.",
        sim_system="The secret is: New Mexico",
        turn_limit=10,
        output_dir=tmp_path,
        agent_tool_provider=DirectToolProvider(),
    )

    assert summary.result == Correct(turns=2)
    assert summary.turns == 2
    calls = _calls(tmp_path)
    assert [call["player"] for call in calls] == ["guesser", "simulator"] * 2
    assert all(call["model"] == model.model for call in calls)
    assert calls[0]["content"] == "Is it a US state?"
    assert calls[1]["tool_calls"][0]["name"] == "answer"
    assert calls[3]["tool_calls"][0]["name"] == "correct_answer"


async def test_scratch_step_is_logged_before_execution_without_spending_a_turn(tmp_path):
    provider = DirectToolProvider()

    @provider.tool
    def scratch() -> str:
        calls = _calls(tmp_path)
        call_id = calls[0]["tool_calls"][0]["call_id"]
        assert isinstance(call_id, str)
        return call_id

    @DecoratorMock
    def model(m: DecoratorMock) -> PlayGen:
        yield None
        logged_id = yield from raw_tool_roundtrip(m.tool_call("scratch", {}, call_id="scratch_1"))
        assert logged_id == "scratch_1"
        question = yield [m.assistant_text("My answer is: "), m.assistant_text("sourdough starter")]
        assert question.input[-1] == UserMessage.text("My answer is: sourdough starter")
        yield m.tool_call("correct_answer", {})

    summary = await run_twenty_questions(
        name="test_lucky",
        model=model,
        agent_system="Guess the thing.",
        first_user_message="Play 20 Questions.",
        sim_system="The secret is: sourdough starter",
        turn_limit=1,
        output_dir=tmp_path,
        agent_tool_provider=provider,
    )

    assert summary.result == Correct(turns=1)
    assert summary.turns == 1
    scratch_call, guess, verdict = _calls(tmp_path)
    assert scratch_call["tool_calls"] == [{"name": "scratch", "args": "{}", "call_id": "scratch_1"}]
    assert guess["content"] == "My answer is: sourdough starter"
    assert guess["tool_calls"] == []
    assert verdict["content"] == ""


if __name__ == "__main__":
    pytest_bazel.main()
