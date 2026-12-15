"""Tests for ResponsesResult.from_sdk output-item parsing."""

import json
from typing import Any, cast

import httpx2
import pytest
import pytest_bazel
from openai import AsyncOpenAI
from openai.types.responses import Response, ResponseFunctionToolCall, ResponseOutputMessage, ResponseOutputText
from openai.types.responses.response_reasoning_item import Content, ResponseReasoningItem

from openai_utils.model import (
    AssistantMessage,
    FunctionCallItem,
    InputTokensDetails,
    OutputTokensDetails,
    ReasoningContentItem,
    ReasoningItem,
    ReasoningOutputTextItem,
    ResponsesModel,
    ResponsesRequest,
    ResponsesResult,
    ResponseUsage,
)


@pytest.mark.parametrize(
    ("details", "expected_input", "expected_output"),
    [
        ({}, None, None),
        ({"input_tokens_details": None, "output_tokens_details": None}, None, None),
        ({"input_tokens_details": {}, "output_tokens_details": {}}, InputTokensDetails(), OutputTokensDetails()),
        (
            {"input_tokens_details": {"cache_write_tokens": 2}, "output_tokens_details": {"reasoning_tokens": None}},
            InputTokensDetails(cache_write_tokens=2),
            OutputTokensDetails(),
        ),
        (
            {
                "input_tokens_details": {"cached_tokens": 0, "cache_write_tokens": 0},
                "output_tokens_details": {"reasoning_tokens": 0},
            },
            InputTokensDetails(cached_tokens=0, cache_write_tokens=0),
            OutputTokensDetails(reasoning_tokens=0),
        ),
        (
            {
                "input_tokens_details": {"cached_tokens": 3, "cache_write_tokens": 2, "audio_tokens": 1},
                "output_tokens_details": {"reasoning_tokens": 4},
            },
            InputTokensDetails(cached_tokens=3, cache_write_tokens=2, audio_tokens=1),
            OutputTokensDetails(reasoning_tokens=4),
        ),
    ],
    ids=["omitted", "null", "empty", "partial", "zero", "positive"],
)
async def test_response_usage_preserves_reported_details(
    details: dict[str, Any], expected_input: InputTokensDetails | None, expected_output: OutputTokensDetails | None
) -> None:
    def handler(_: httpx2.Request) -> httpx2.Response:
        return httpx2.Response(
            200,
            json={
                "id": "resp_usage",
                "object": "response",
                "created_at": 1,
                "model": "test-model",
                "output": [],
                "usage": {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15, **details},
            },
        )

    async with AsyncOpenAI(
        base_url="http://test/v1",
        api_key="sk-test",
        http_client=httpx2.AsyncClient(transport=httpx2.MockTransport(handler)),
    ) as client:
        response = await client.responses.create(model="test-model", input="hello")

    assert ResponsesResult.from_sdk(response).usage == ResponseUsage(
        input_tokens=10,
        output_tokens=5,
        total_tokens=15,
        input_tokens_details=expected_input,
        output_tokens_details=expected_output,
    )


def _glm_sdk_response() -> Response:
    """A Response shaped like glm-4.6's real output through the LiteLLM bridge:
    a reasoning item whose content is mislabeled "output_text", followed by the
    actual answer as a `message` and a `function_call`. model_construct mirrors
    what the SDK hands us at runtime."""
    return Response.model_construct(
        id="resp_1",
        created_at=0.0,
        model="glm-4.6",
        object="response",
        parallel_tool_calls=False,
        tool_choice="auto",
        tools=[],
        usage=None,
        output=[
            ResponseReasoningItem.model_construct(
                id="rs_1",
                type="reasoning",
                summary=[],
                # The SDK's reasoning Content.type is Literal["reasoning_text"];
                # GLM sends "output_text". cast injects the real wire value past
                # the SDK literal (model_construct already skips validation).
                content=[
                    Content.model_construct(text="The user wants the total apples.", type=cast(Any, "output_text"))
                ],
            ),
            ResponseOutputMessage.model_construct(
                id="msg_1",
                type="message",
                role="assistant",
                status="completed",
                content=[
                    ResponseOutputText.model_construct(type="output_text", text="The total is 11.", annotations=[])
                ],
            ),
            ResponseFunctionToolCall.model_construct(
                id="fc_1",
                type="function_call",
                call_id="call_1",
                name="multiply",
                arguments='{"a": 2, "b": 4}',
                status="completed",
            ),
        ],
    )


def test_from_sdk_handles_glm_mislabeled_reasoning_with_separate_answer() -> None:
    result = ResponsesResult.from_sdk(_glm_sdk_response())

    reasoning, answer, call = result.output
    assert isinstance(reasoning, ReasoningItem)
    # GLM's "output_text" reasoning content becomes the distinct variant type,
    # leaving ReasoningContentItem untouched.
    assert reasoning.content == [ReasoningOutputTextItem(text="The user wants the total apples.")]

    # The real answer survives as a separate assistant message — not buried in reasoning.
    assert isinstance(answer, AssistantMessage)
    assert answer.content is not None
    assert answer.content[0].text == "The total is 11."

    assert isinstance(call, FunctionCallItem)
    assert call.name == "multiply"


def test_from_sdk_keeps_standard_reasoning_text() -> None:
    resp = Response.model_construct(
        id="resp_2",
        created_at=0.0,
        model="gpt-5",
        object="response",
        parallel_tool_calls=False,
        tool_choice="auto",
        tools=[],
        usage=None,
        output=[
            ResponseReasoningItem.model_construct(
                id="rs_2",
                type="reasoning",
                summary=[],
                content=[Content.model_construct(text="standard cot", type="reasoning_text")],
            )
        ],
    )
    reasoning = ResponsesResult.from_sdk(resp).output[0]
    assert isinstance(reasoning, ReasoningItem)
    assert reasoning.content == [ReasoningContentItem(text="standard cot")]


async def test_response_adapter_sends_prepared_request_and_replays_annotated_answer() -> None:
    captured: list[dict[str, Any]] = []
    citation = {"type": "file_citation", "file_id": "file_1", "filename": "notes", "index": 0}
    cited = {"type": "output_text", "text": "See notes.", "annotations": [citation]}
    empty = {"type": "output_text", "text": "", "annotations": []}
    message = {"type": "message", "role": "assistant", "id": "msg_1"}

    def handler(request: httpx2.Request) -> httpx2.Response:
        captured.append(json.loads(request.content))
        return httpx2.Response(
            200,
            json={
                "id": "resp_prepared",
                "object": "response",
                "created_at": 1,
                "model": "configured-model",
                "output": [{**message, "content": [cited, empty], "status": "completed"}],
            },
        )

    async with AsyncOpenAI(
        base_url="http://test/v1",
        api_key="sk-test",
        http_client=httpx2.AsyncClient(transport=httpx2.MockTransport(handler)),
    ) as client:
        model = ResponsesModel(client=client, model="configured-model")
        source = ResponsesRequest(input="hello", instructions="prepared instructions", max_output_tokens=7)
        prepared = model.prepare(source)
        source.instructions = "changed after preparation"
        response = await model.sample(prepared)
        followup = ResponsesRequest(input=[*response.output])
        await model.sample(model.prepare(followup))

    assert captured[0]["model"] == "configured-model"
    assert captured[0]["instructions"] == "prepared instructions"
    assert captured[0] == prepared.model_dump()
    # Replay retains the ID and every part, omits output-only status and normalizes empty annotations.
    assert captured[1]["input"] == [{**message, "content": [cited, {**empty, "annotations": None}]}]


if __name__ == "__main__":
    pytest_bazel.main()
