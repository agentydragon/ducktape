"""Offline invariants for the retained Luna probe."""

from typing import Any

import pytest
import pytest_bazel

from agentplane.sampler.x.context_compatibility.luna_responses import (
    MAX_REQUESTS,
    RequestBudget,
    encrypted_reasoning,
    input_transformations,
    make_suffix,
)


def test_transformations_distinguish_missing_null_and_empty() -> None:
    assert input_transformations({})["state"] == "missing"
    assert input_transformations({"input_transformations": None})["state"] == "null"
    assert input_transformations({"input_transformations": []}) == {
        "state": "empty",
        "item_types": [],
        "reasoning_removed": False,
        "prefix_mismatch": False,
    }


def test_transformations_report_reasoning_removal_and_prefix_mismatch() -> None:
    diagnostic = input_transformations(
        {"input_transformations": [{"type": "reasoning", "action": "removed", "reason": "prefix_mismatch"}]}
    )
    assert diagnostic == {
        "state": "present",
        "item_types": ["reasoning"],
        "reasoning_removed": True,
        "prefix_mismatch": True,
    }


def test_tool_output_pairs_with_the_returned_call_and_keeps_reasoning() -> None:
    prompt = {"type": "message", "role": "user"}
    items = [
        {"type": "reasoning", "encrypted_content": "opaque"},
        {"type": "custom_tool_call", "call_id": "call-1", "name": "exec", "input": "lookup()"},
    ]

    suffix = make_suffix(prompt, items, "tool-code", require_reasoning=True)

    assert suffix == [
        prompt,
        *items,
        {
            "type": "custom_tool_call_output",
            "call_id": "call-1",
            "output": [{"type": "input_text", "text": "tool-code"}],
        },
    ]
    assert len(encrypted_reasoning(suffix)) == 1


def test_reasoning_suffix_rejects_missing_encrypted_reasoning() -> None:
    with pytest.raises(ValueError, match="requires encrypted reasoning"):
        make_suffix(
            {"type": "message", "role": "user"},
            [{"type": "custom_tool_call", "call_id": "call-1", "name": "exec", "input": "lookup()"}],
            "tool-code",
            require_reasoning=True,
        )


@pytest.mark.parametrize(
    ("items", "match"),
    [
        ([], "expected one synthetic tool call"),
        (
            [
                {"type": "custom_tool_call", "call_id": "a", "name": "exec", "input": "lookup()"},
                {"type": "custom_tool_call", "call_id": "b", "name": "exec", "input": "lookup()"},
            ],
            "expected one synthetic tool call",
        ),
        (
            [{"type": "custom_tool_call", "call_id": "call-1", "name": "other", "input": "lookup()"}],
            "unexpected synthetic tool call",
        ),
        (
            [{"type": "custom_tool_call", "call_id": "call-1", "name": "exec", "input": "lookup(1)"}],
            "unexpected synthetic tool call",
        ),
    ],
)
def test_suffix_rejects_unpaired_or_unexpected_tool_calls(items: list[dict[str, Any]], match: str) -> None:
    with pytest.raises(ValueError, match=match):
        make_suffix({"type": "message", "role": "user"}, items, "tool-code", require_reasoning=False)


def test_request_budget_rejects_retries_and_caps_at_five() -> None:
    budget = RequestBudget("cache-key")
    budget.start("seed")
    with pytest.raises(RuntimeError, match="retries are disabled"):
        budget.start("seed")
    for phase in ("compact", "tool", "control", "swap"):
        budget.start(phase)
    assert budget.count == MAX_REQUESTS == 5
    with pytest.raises(RuntimeError, match="request budget exceeded"):
        budget.start("seed")


if __name__ == "__main__":
    pytest_bazel.main()
