"""Tana provider behavior as seen through LiteLLM: handler results, routing, Anthropic Messages streams, error mapping."""

from __future__ import annotations

import json
from collections.abc import AsyncIterator, Iterator, Mapping, Sequence
from typing import Any, Protocol, cast

import httpx
import litellm
import pytest
import pytest_bazel
from litellm.types.utils import ChatCompletionMessageToolCall, Choices, GenericStreamingChunk, Usage

from tana.litellm_proxy.provider import _CredentialAwareChatClient, register_litellm_provider
from tana.litellm_proxy.response import TanaChatResult
from tana.litellm_proxy.testing.client import StubTanaClient
from tana.litellm_proxy.testing.transport import (
    TanaLiteLLMWithTestClient,
    mock_tana_transport,
    tana_client,
    upstream_error_handler,
)


class _ModelResponseWithUsage(Protocol):
    usage: Usage


_ECHO_TOOL_INPUT_SSE = (
    b'data: {"type":"tool-input-available","toolCallId":"call-1",'
    b'"toolName":"echo_tool","input":{}}\n'
    b'data: {"type":"tool-input-available","toolCallId":"call-1",'
    b'"toolName":"echo_tool","input":{"value":"hi"}}\n'
)
_FINISH_SSE = (
    b'data: {"type":"finish","messageMetadata":{"finishReason":"stop","usage":{"inputTokens":4,"outputTokens":5}}}\n'
)


async def _anthropic_echo_tool_stream_events(client: _CredentialAwareChatClient) -> list[dict[str, Any]]:
    register_litellm_provider(TanaLiteLLMWithTestClient(client))
    stream = await litellm.anthropic.messages.acreate(
        model="tana/claude-test",
        api_key="refresh-1",
        max_tokens=64,
        stream=True,
        messages=[{"role": "user", "content": "call echo_tool"}],
        tools=[
            {
                "name": "echo_tool",
                "description": "Echo a value.",
                "input_schema": {"type": "object", "properties": {"value": {"type": "string"}}, "required": ["value"]},
            }
        ],
    )
    raw_events = [event async for event in cast(AsyncIterator[Any], stream)]
    return [_decode_anthropic_sse_event(event) for event in raw_events]


def _assert_single_merged_echo_tool_block(events: list[dict[str, Any]]) -> None:
    started_blocks: set[int] = set()
    stopped_blocks: set[int] = set()
    for event in events:
        event_type = event.get("type")
        index = event.get("index")
        if event_type == "content_block_start":
            assert isinstance(index, int)
            started_blocks.add(index)
        if event_type == "content_block_delta":
            assert isinstance(index, int)
            assert index in started_blocks
            assert index not in stopped_blocks
        if event_type == "content_block_stop":
            assert isinstance(index, int)
            stopped_blocks.add(index)

    tool_starts = [
        event
        for event in events
        if event.get("type") == "content_block_start" and event.get("content_block", {}).get("type") == "tool_use"
    ]
    tool_deltas = [
        event
        for event in events
        if event.get("type") == "content_block_delta" and event.get("delta", {}).get("type") == "input_json_delta"
    ]
    message_deltas = [event for event in events if event.get("type") == "message_delta"]
    assert len(tool_starts) == 1
    assert tool_starts[0]["content_block"] == {"type": "tool_use", "id": "call-1", "name": "echo_tool", "input": {}}
    assert len(tool_deltas) == 1
    assert json.loads(tool_deltas[0]["delta"]["partial_json"]) == {"value": "hi"}
    assert message_deltas[-1]["delta"]["stop_reason"] == "tool_use"


@pytest.mark.parametrize(
    "sse_body",
    [
        pytest.param(_ECHO_TOOL_INPUT_SSE + _FINISH_SSE, id="finish_event"),
        pytest.param(_ECHO_TOOL_INPUT_SSE, id="eof_flush_without_finish_event"),
    ],
)
async def test_anthropic_messages_stream_has_single_merged_tool_block(
    isolated_litellm_provider, sse_body: bytes
) -> None:
    transport, _, _ = mock_tana_transport(
        expected_url="https://app.tana.inc/functions/llmProxyNext",
        response=httpx.Response(200, headers={"content-type": "text/event-stream"}, content=sse_body),
    )

    async with tana_client(transport) as client:
        events = await _anthropic_echo_tool_stream_events(client)

    _assert_single_merged_echo_tool_block(events)


async def test_anthropic_messages_stream_ignores_empty_chunk_after_tool_finish(isolated_litellm_provider) -> None:
    class FakeClient(StubTanaClient):
        async def astream_completion(
            self,
            model: str,
            messages: Sequence[Mapping[str, Any]],
            optional_params: Mapping[str, Any] | None = None,
            *,
            refresh_token: str | None = None,
        ) -> AsyncIterator[GenericStreamingChunk]:
            assert model == "claude-test"
            assert messages == [{"role": "user", "content": "call echo_tool"}]
            assert optional_params is not None
            assert "tools" in optional_params
            yield GenericStreamingChunk(
                text="",
                tool_use={
                    "id": "call-1",
                    "type": "function",
                    "function": {"name": "echo_tool", "arguments": '{"value": "hi"}'},
                    "index": 0,
                },
                is_finished=False,
                finish_reason="",
                usage=None,
                index=0,
            )
            yield GenericStreamingChunk(
                text="",
                tool_use=None,
                is_finished=True,
                finish_reason="tool_calls",
                usage={"prompt_tokens": 4, "completion_tokens": 5, "total_tokens": 9},
                index=0,
            )
            yield GenericStreamingChunk(
                text="", tool_use=None, is_finished=False, finish_reason="", usage=None, index=0
            )

    events = await _anthropic_echo_tool_stream_events(FakeClient())

    _assert_single_merged_echo_tool_block(events)
    assert [
        event
        for event in events
        if event.get("type") == "content_block_delta" and event.get("delta", {}).get("type") == "text_delta"
    ] == []


def _decode_anthropic_sse_event(event: Any) -> dict[str, Any]:
    if isinstance(event, dict):
        return event
    event_text = event.decode("utf-8") if isinstance(event, (bytes, bytearray)) else str(event)
    for line in event_text.splitlines():
        if line.startswith("data:"):
            return cast(dict[str, Any], json.loads(line.removeprefix("data:").strip()))
    raise AssertionError(f"Anthropic stream event is missing data line: {event_text!r}")


async def test_litellm_handler_returns_model_response() -> None:
    class FakeClient(StubTanaClient):
        async def chat_completion(
            self,
            model: str,
            messages: Sequence[Mapping[str, Any]],
            optional_params: Mapping[str, Any] | None = None,
            *,
            refresh_token: str | None = None,
        ) -> TanaChatResult:
            assert model == "claude-test"
            assert messages == [{"role": "user", "content": "hi"}]
            assert optional_params == {"temperature": 0.0}
            return TanaChatResult(text="pong", usage={"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2})

    handler = TanaLiteLLMWithTestClient(FakeClient())
    response = await handler.acompletion(
        model="claude-test",
        messages=[{"role": "user", "content": "hi"}],
        optional_params={"temperature": 0.0},
        api_key="refresh-1",
    )

    choice = response.choices[0]
    assert isinstance(choice, Choices)
    assert response.model == "tana/claude-test"
    assert choice.message.content == "pong"

    response_with_usage = cast(_ModelResponseWithUsage, response)
    assert isinstance(response_with_usage.usage, Usage)
    assert response_with_usage.usage.prompt_tokens == 1


async def test_litellm_handler_returns_tool_calls() -> None:
    class FakeClient(StubTanaClient):
        async def chat_completion(
            self,
            model: str,
            messages: Sequence[Mapping[str, Any]],
            optional_params: Mapping[str, Any] | None = None,
            *,
            refresh_token: str | None = None,
        ) -> TanaChatResult:
            assert model == "claude-test"
            assert optional_params is not None
            assert "tools" in optional_params
            return TanaChatResult(
                text="",
                tool_calls=[
                    {"toolCallId": "call-1", "toolName": "lookup_demo_fact", "input": {"topic": "tana-litellm-tool"}}
                ],
                usage={"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
            )

    handler = TanaLiteLLMWithTestClient(FakeClient())
    response = await handler.acompletion(
        model="claude-test",
        messages=[{"role": "user", "content": "call the tool"}],
        optional_params={"tools": [{"type": "function", "function": {"name": "lookup_demo_fact"}}]},
        api_key="refresh-1",
    )

    choice = response.choices[0]
    assert isinstance(choice, Choices)
    assert choice.finish_reason == "tool_calls"
    assert choice.message.tool_calls is not None
    tool_call = choice.message.tool_calls[0]
    assert isinstance(tool_call, ChatCompletionMessageToolCall)
    assert tool_call.id == "call-1"
    assert tool_call.type == "function"
    assert tool_call.function.name == "lookup_demo_fact"
    assert json.loads(tool_call.function.arguments) == {"topic": "tana-litellm-tool"}


def test_litellm_routes_streaming_to_custom_provider() -> None:
    class FakeClient(StubTanaClient):
        def stream_completion(
            self,
            model: str,
            messages: Sequence[Mapping[str, Any]],
            optional_params: Mapping[str, Any] | None = None,
            *,
            refresh_token: str | None = None,
        ) -> Iterator[GenericStreamingChunk]:
            assert model == "claude-test"
            assert messages == [{"role": "user", "content": "hi"}]
            assert optional_params == {"stream": True}
            yield GenericStreamingChunk(text="pong", is_finished=False, finish_reason="", usage=None, index=0)
            yield GenericStreamingChunk(text="", is_finished=True, finish_reason="stop", usage=None, index=0)

    register_litellm_provider(TanaLiteLLMWithTestClient(FakeClient()))
    stream = litellm.completion(
        model="tana/claude-test", messages=[{"role": "user", "content": "hi"}], api_key="refresh-1", stream=True
    )

    chunks = list(stream)

    assert chunks[0].choices[0].delta.content == "pong"
    assert chunks[-1].choices[0].finish_reason == "stop"


async def test_litellm_routes_async_streaming_to_custom_provider() -> None:
    class FakeClient(StubTanaClient):
        async def astream_completion(
            self,
            model: str,
            messages: Sequence[Mapping[str, Any]],
            optional_params: Mapping[str, Any] | None = None,
            *,
            refresh_token: str | None = None,
        ) -> AsyncIterator[GenericStreamingChunk]:
            assert model == "claude-test"
            assert messages == [{"role": "user", "content": "hi"}]
            assert optional_params == {"stream": True}
            yield GenericStreamingChunk(
                text="async-route-pong", is_finished=False, finish_reason="", usage=None, index=0
            )
            # Not "stop": LiteLLM reports "stop" on its own when the provider's terminal chunk never arrives.
            yield GenericStreamingChunk(text="", is_finished=True, finish_reason="length", usage=None, index=0)
            # The handler must not forward what the upstream sends after its terminal chunk.
            yield GenericStreamingChunk(text="after-terminal", is_finished=False, finish_reason="", usage=None, index=0)

    async def collect_chunks() -> list[Any]:
        register_litellm_provider(TanaLiteLLMWithTestClient(FakeClient()))
        # An empty api_base must behave as unset, not as a Functions base URL override.
        stream = await litellm.acompletion(
            model="tana/claude-test",
            messages=[{"role": "user", "content": "hi"}],
            api_key="refresh-1",
            api_base="",
            stream=True,
        )
        return [chunk async for chunk in stream]

    chunks = await collect_chunks()

    assert "".join(chunk.choices[0].delta.content or "" for chunk in chunks) == "async-route-pong"
    assert chunks[-1].choices[0].finish_reason == "length"


async def test_registered_tana_provider_handles_async_litellm_completion(unregistered_tana_provider) -> None:
    class FakeClient(StubTanaClient):
        async def chat_completion(
            self,
            model: str,
            messages: Sequence[Mapping[str, Any]],
            optional_params: Mapping[str, Any] | None = None,
            *,
            refresh_token: str | None = None,
        ) -> TanaChatResult:
            assert model == "claude-test"
            assert messages == [{"role": "user", "content": "hi"}]
            assert optional_params == {}
            return TanaChatResult(text="pong")

    register_litellm_provider(TanaLiteLLMWithTestClient(FakeClient()))

    response = await litellm.acompletion(
        model="tana/claude-test", messages=[{"role": "user", "content": "hi"}], api_key="refresh-1"
    )

    assert response.choices[0].message.content == "pong"


async def test_429_surfaces_through_litellm_acompletion_as_rate_limit_error(isolated_litellm_provider) -> None:
    async with tana_client(httpx.MockTransport(upstream_error_handler(429))) as client:
        register_litellm_provider(TanaLiteLLMWithTestClient(client))
        with pytest.raises(litellm.RateLimitError) as exc_info:
            await litellm.acompletion(
                model="tana/claude-test",
                messages=[{"role": "user", "content": "hi"}],
                api_key="refresh-1",
                num_retries=0,
            )
    assert exc_info.value.status_code == 429


if __name__ == "__main__":
    pytest_bazel.main()
