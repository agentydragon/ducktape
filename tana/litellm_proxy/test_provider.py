from __future__ import annotations

import base64
import json
import subprocess
from collections.abc import Callable
from typing import Any
from unittest.mock import patch
from urllib.parse import parse_qs

import httpx
import litellm
import pytest
import pytest_bazel

from tana.litellm_proxy.config import TanaProxyConfig
from tana.litellm_proxy.credentials import read_refresh_token_from_config
from tana.litellm_proxy.provider import TanaProxyClient
from tana.litellm_proxy.testing.transport import (
    mock_tana_transport,
    tana_client,
    tana_sync_client,
    upstream_error_handler,
)


async def test_client_maps_basic_chat_request() -> None:
    transport, seen_requests, seen_bodies = mock_tana_transport(
        expected_url="https://app.tana.inc/functions/llmProxy",
        response=httpx.Response(
            200,
            headers={"content-type": "application/json"},
            json={"text": "hello from tana", "usage": {"inputTokens": 2, "outputTokens": 3}},
        ),
        expected_authorization="Bearer id-token-1",
    )

    async with tana_client(transport) as client:
        result = await client.chat_completion(
            "tana/claude-test",
            [{"role": "user", "content": "hi"}],
            {
                "temperature": 0.25,
                "top_p": 0.9,
                "max_tokens": 12,
                "stop": "END",
                "frequency_penalty": 0.1,
                "presence_penalty": 0.2,
            },
        )

    assert result.text == "hello from tana"
    assert result.usage == {"prompt_tokens": 2, "completion_tokens": 3, "total_tokens": 5}
    assert len(seen_requests) == 2
    body = seen_bodies[0]
    assert body == {
        "isStreaming": False,
        "args": {
            "userContext": "Generic AI Query",
            "messages": [{"role": "user", "content": "hi"}],
            "options": {
                "model": "claude-test",
                "ignoreLargeContextWarning": True,
                "ignoreOutOfCreditsWarning": False,
                "temperature": 0.25,
                "topP": 0.9,
                "frequencyPenalty": 0.1,
                "presencePenalty": 0.2,
                "maxOutputTokens": 12,
                "stopStrings": ["END"],
            },
        },
    }


async def test_client_maps_message_envelopes_without_prompt_collapsing() -> None:
    transport, _, seen_bodies = mock_tana_transport(
        expected_url="https://app.tana.inc/functions/llmProxy",
        response=httpx.Response(200, headers={"content-type": "application/json"}, json={"text": "ok"}),
    )

    async with tana_client(transport) as client:
        result = await client.chat_completion(
            "claude-test",
            [
                {"role": "system", "content": "You are concise.", "cache_control": {"type": "ephemeral"}},
                {
                    "role": "user",
                    "content": [
                        {"type": "input_text", "text": "call the tool later", "cache_control": {"type": "ephemeral"}},
                        {"type": "reasoning", "text": "prior scratchpad"},
                    ],
                },
                {
                    "role": "assistant",
                    "content": "",
                    "tool_calls": [
                        {
                            "id": "call-1",
                            "type": "function",
                            "function": {"name": "lookup_demo_fact", "arguments": '{"topic":"tana-litellm-tool"}'},
                        }
                    ],
                },
                {"role": "tool", "tool_call_id": "call-1", "name": "lookup_demo_fact", "content": '{"ok":true}'},
            ],
            {"provider_options": {"openai": {"promptCacheKey": "conversation-1"}}},
        )

    assert result.text == "ok"
    body = seen_bodies[0]
    assert body == {
        "isStreaming": False,
        "args": {
            "userContext": "Generic AI Query",
            "messages": [
                {
                    "role": "system",
                    "content": "You are concise.",
                    "providerOptions": {"anthropic": {"cacheControl": {"type": "ephemeral"}}},
                },
                {
                    "role": "user",
                    "content": [
                        {
                            "type": "text",
                            "text": "call the tool later",
                            "providerOptions": {"anthropic": {"cacheControl": {"type": "ephemeral"}}},
                        },
                        {"type": "reasoning", "text": "prior scratchpad"},
                    ],
                },
                {
                    "role": "assistant",
                    "content": [
                        {
                            "type": "tool-call",
                            "toolCallId": "call-1",
                            "toolName": "lookup_demo_fact",
                            "input": {"topic": "tana-litellm-tool"},
                        }
                    ],
                },
                {
                    "role": "tool",
                    "content": [
                        {
                            "type": "tool-result",
                            "toolCallId": "call-1",
                            "toolName": "lookup_demo_fact",
                            "output": {"type": "text", "value": '{"ok":true}'},
                        }
                    ],
                },
            ],
            "options": {
                "model": "claude-test",
                "ignoreLargeContextWarning": True,
                "ignoreOutOfCreditsWarning": False,
                "providerOptions": {"openai": {"promptCacheKey": "conversation-1"}},
            },
        },
    }


async def test_client_maps_tool_request_to_llm_proxy_next() -> None:
    transport, _, seen_bodies = mock_tana_transport(
        expected_url="https://app.tana.inc/functions/llmProxyNext",
        response=httpx.Response(
            200,
            headers={"content-type": "application/json"},
            json={
                "text": "",
                "toolCalls": [
                    {"toolCallId": "call-1", "toolName": "lookup_demo_fact", "input": {"topic": "tana-litellm-tool"}}
                ],
                "usage": {"promptTokens": 4, "completionTokens": 5},
            },
        ),
        expected_authorization="Bearer id-token-1",
    )

    async with tana_client(transport) as client:
        result = await client.chat_completion(
            "claude-test",
            [{"role": "user", "content": "call the tool"}],
            {
                "tools": [
                    {
                        "type": "function",
                        "function": {
                            "name": "lookup_demo_fact",
                            "description": "Look up a demo fact.",
                            "parameters": {
                                "type": "object",
                                "properties": {"topic": {"type": "string"}},
                                "required": ["topic"],
                            },
                        },
                    }
                ],
                "max_tokens": 32,
            },
        )

    assert result.text == ""
    assert result.tool_calls == [
        {"toolCallId": "call-1", "toolName": "lookup_demo_fact", "input": {"topic": "tana-litellm-tool"}}
    ]
    assert seen_bodies == [
        {
            "isStreaming": False,
            "args": {
                "userContext": "Ask Tana",
                "messages": [{"role": "user", "content": "call the tool"}],
                "options": {
                    "model": "claude-test",
                    "ignoreLargeContextWarning": True,
                    "ignoreOutOfCreditsWarning": False,
                    "maxOutputTokens": 32,
                },
            },
            "dynamicTools": [
                {
                    "name": "lookup_demo_fact",
                    "description": "Look up a demo fact.",
                    "kind": "mcpTool",
                    "runtime": "client",
                    "schema": {"type": "object", "properties": {"topic": {"type": "string"}}, "required": ["topic"]},
                }
            ],
        }
    ]


async def test_client_maps_claude_code_style_tool_request_to_llm_proxy_next() -> None:
    transport, _, seen_bodies = mock_tana_transport(
        expected_url="https://app.tana.inc/functions/llmProxyNext",
        response=httpx.Response(200, headers={"content-type": "application/json"}, json={"text": "ok"}),
    )

    async with tana_client(transport) as client:
        result = await client.chat_completion(
            "claude-sonnet-4-20250514",
            [
                {
                    "role": "system",
                    "content": [
                        {"type": "text", "text": "You are Claude Code.", "cache_control": {"type": "ephemeral"}}
                    ],
                    "cache_control": {"type": "ephemeral"},
                },
                {"role": "user", "content": "Summarize this repository."},
            ],
            {
                "tools": [
                    {
                        "type": "function",
                        "function": {
                            "name": "LSP__getDiagnostics",
                            "description": "Get language-server diagnostics.",
                            "parameters": {"type": "object", "properties": {}},
                        },
                    }
                ],
                "max_tokens": 32000,
            },
        )

    assert result.text == "ok"
    body = seen_bodies[0]
    assert body["isStreaming"] is False
    assert body["args"]["userContext"] == "Ask Tana"
    assert body["args"]["options"]["maxOutputTokens"] == 32000
    assert body["dynamicTools"] == [
        {
            "name": "LSP__getDiagnostics",
            "description": "Get language-server diagnostics.",
            "kind": "mcpTool",
            "runtime": "client",
            "schema": {"type": "object", "properties": {}},
        }
    ]
    assert body["args"]["messages"][0] == {
        "role": "system",
        "content": "You are Claude Code.",
        "providerOptions": {"anthropic": {"cacheControl": {"type": "ephemeral"}}},
    }
    assert "cache_control" not in json.dumps(body)


async def test_client_maps_anthropic_tool_transcript_to_tana_messages() -> None:
    transport, _, seen_bodies = mock_tana_transport(
        expected_url="https://app.tana.inc/functions/llmProxyNext",
        response=httpx.Response(200, headers={"content-type": "application/json"}, json={"text": "ok"}),
    )

    async with tana_client(transport) as client:
        result = await client.chat_completion(
            "claude-sonnet-4-20250514",
            [
                {
                    "role": "assistant",
                    "content": [
                        {"type": "text", "text": "Let me inspect that."},
                        {"type": "tool_use", "id": "toolu_1", "name": "LSP", "input": {}},
                    ],
                },
                {
                    "role": "user",
                    "content": [
                        {
                            "type": "tool_result",
                            "tool_use_id": "toolu_1",
                            "content": "InputValidationError",
                            "is_error": True,
                            "cache_control": {"type": "ephemeral"},
                        }
                    ],
                },
            ],
            {"tools": [{"type": "function", "function": {"name": "LSP"}}]},
        )

    assert result.text == "ok"
    assert seen_bodies[0]["args"]["messages"] == [
        {
            "role": "assistant",
            "content": [
                {"type": "text", "text": "Let me inspect that."},
                {"type": "tool-call", "toolCallId": "toolu_1", "toolName": "LSP", "input": {}},
            ],
        },
        {
            "role": "tool",
            "content": [
                {
                    "type": "tool-result",
                    "toolCallId": "toolu_1",
                    "toolName": "LSP",
                    "output": {"type": "error-text", "value": "InputValidationError"},
                    "providerOptions": {"anthropic": {"cacheControl": {"type": "ephemeral"}}},
                }
            ],
        },
    ]


def test_client_streams_text_chunks_from_llm_proxy() -> None:
    transport, _, seen_bodies = mock_tana_transport(
        expected_url="https://app.tana.inc/functions/llmProxy",
        response=httpx.Response(
            200,
            headers={"content-type": "text/event-stream"},
            content=(
                b'data: {"type":"text-delta","delta":"hello"}\n'
                b'0:" world"\n'
                b'data: {"type":"finish","finishReason":"stop",'
                b'"messageMetadata":{"usage":{"promptTokens":2,"completionTokens":3}}}\n'
            ),
        ),
        expected_authorization="Bearer id-token-1",
    )

    with tana_sync_client(transport) as client:
        chunks = list(
            client.stream_completion(
                "tana/claude-test", [{"role": "user", "content": "hi"}], {"temperature": 0.0, "max_tokens": 16}
            )
        )

    assert [chunk["text"] for chunk in chunks if chunk["text"]] == ["hello", " world"]
    assert chunks[-1]["is_finished"] is True
    assert chunks[-1]["finish_reason"] == "stop"
    assert chunks[-1]["usage"] == {"prompt_tokens": 2, "completion_tokens": 3, "total_tokens": 5}
    assert seen_bodies == [
        {
            "isStreaming": True,
            "args": {
                "userContext": "Generic AI Query",
                "messages": [{"role": "user", "content": "hi"}],
                "options": {
                    "model": "claude-test",
                    "ignoreLargeContextWarning": True,
                    "ignoreOutOfCreditsWarning": False,
                    "temperature": 0.0,
                    "maxOutputTokens": 16,
                },
            },
        }
    ]


def test_client_streams_tool_calls_from_llm_proxy_next() -> None:
    transport, _, seen_bodies = mock_tana_transport(
        expected_url="https://app.tana.inc/functions/llmProxyNext",
        response=httpx.Response(
            200,
            headers={"content-type": "text/event-stream"},
            content=(
                b'data: {"type":"tool-input-available","toolCallId":"call-1",'
                b'"toolName":"lookup_demo_fact","input":"{}"}\n'
                b'data: {"type":"tool-input-available","toolCallId":"call-1",'
                b'"toolName":"lookup_demo_fact","input":{"topic":"tana-litellm-tool"}}\n'
                b'data: {"type":"finish","messageMetadata":{"finishReason":"stop",'
                b'"usage":{"inputTokens":4,"outputTokens":5}}}\n'
            ),
        ),
    )

    with tana_sync_client(transport) as client:
        chunks = list(
            client.stream_completion(
                "claude-test",
                [{"role": "user", "content": "call the tool"}],
                {"tools": [{"type": "function", "function": {"name": "lookup_demo_fact"}}]},
            )
        )

    tool_chunks = [chunk for chunk in chunks if chunk.get("tool_use") is not None]
    assert len(tool_chunks) == 1
    tool_use = tool_chunks[0]["tool_use"]
    assert tool_use is not None
    assert tool_use["id"] == "call-1"
    assert tool_use["type"] == "function"
    assert tool_use["function"]["name"] == "lookup_demo_fact"
    assert json.loads(tool_use["function"]["arguments"]) == {"topic": "tana-litellm-tool"}
    assert chunks[-1]["finish_reason"] == "tool_calls"
    assert chunks[-1]["usage"] == {"prompt_tokens": 4, "completion_tokens": 5, "total_tokens": 9}
    assert seen_bodies[0]["isStreaming"] is True


def test_client_streams_zero_arg_tool_call_from_llm_proxy_next() -> None:
    transport, _, _ = mock_tana_transport(
        expected_url="https://app.tana.inc/functions/llmProxyNext",
        response=httpx.Response(
            200,
            headers={"content-type": "text/event-stream"},
            content=(
                b'data: {"type":"tool-input-available","toolCallId":"call-1",'
                b'"toolName":"list_projects","input":{}}\n'
                b'data: {"type":"finish","messageMetadata":{"finishReason":"stop"}}\n'
            ),
        ),
    )

    with tana_sync_client(transport) as client:
        chunks = list(
            client.stream_completion(
                "claude-test",
                [{"role": "user", "content": "list projects"}],
                {"tools": [{"type": "function", "function": {"name": "list_projects"}}]},
            )
        )

    tool_chunks = [chunk for chunk in chunks if chunk.get("tool_use") is not None]
    assert len(tool_chunks) == 1
    tool_use = tool_chunks[0]["tool_use"]
    assert tool_use is not None
    assert tool_use["function"]["name"] == "list_projects"
    assert json.loads(tool_use["function"]["arguments"]) == {}
    assert chunks[-1]["finish_reason"] == "tool_calls"


def test_reads_refresh_token_from_kubernetes_secret_json() -> None:
    def runner(args: list[str]) -> subprocess.CompletedProcess[str]:
        assert args == ["kubectl", "get", "secret", "-n", "tana-mcp", "tana-firebase-refresh-token", "-o", "json"]
        stdout = json.dumps({"data": {"refresh_token": base64.b64encode(b"refresh-token").decode("ascii")}})
        return subprocess.CompletedProcess(args=args, returncode=0, stdout=stdout, stderr="")

    assert read_refresh_token_from_config(TanaProxyConfig(), runner=runner) == "refresh-token"


@pytest.mark.parametrize(
    ("configured_refresh_token", "external_refresh_tokens", "expected_refresh_tokens"),
    [
        pytest.param(
            None,
            ("refresh-from-secret-1", "refresh-from-secret-2"),
            ["refresh-from-secret-1", "refresh-from-secret-2"],
            id="external-source-is-reread",
        ),
        pytest.param(
            "configured-refresh-token",
            None,
            ["configured-refresh-token", "configured-refresh-token"],
            id="configured-token-is-reused",
        ),
    ],
)
async def test_client_refreshes_id_token_from_original_refresh_token_source(
    configured_refresh_token: str | None,
    external_refresh_tokens: tuple[str, str] | None,
    expected_refresh_tokens: list[str],
) -> None:
    refresh_tokens_seen: list[str] = []
    now = [1000.0]

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.host == "securetoken.googleapis.com":
            form = parse_qs(request.content.decode("utf-8"))
            refresh_token = form["refresh_token"][0]
            refresh_tokens_seen.append(refresh_token)
            token_number = len(refresh_tokens_seen)
            return httpx.Response(
                200,
                json={
                    "id_token": f"id-token-{token_number}",
                    "refresh_token": f"rotated-refresh-{token_number}",
                    "expires_in": "120",
                },
            )
        assert request.url == "https://app.tana.inc/functions/llmProxy"
        return httpx.Response(200, headers={"content-type": "application/json"}, json={"text": "ok"})

    refresh_token_reader: Callable[[TanaProxyConfig], str] = read_refresh_token_from_config
    if external_refresh_tokens is not None:
        reader_tokens = iter(external_refresh_tokens)

        def read_external_refresh_token(_cfg: TanaProxyConfig) -> str:
            return next(reader_tokens)

        refresh_token_reader = read_external_refresh_token

    async with httpx.AsyncClient(transport=httpx.MockTransport(handler)) as http:
        client = TanaProxyClient(
            TanaProxyConfig(refresh_token=configured_refresh_token),
            http_client=http,
            refresh_token_reader=refresh_token_reader,
            now=lambda: now[0],
        )
        await client.chat_completion("claude-test", [{"role": "user", "content": "first"}])
        now[0] = 1061.0
        await client.chat_completion("claude-test", [{"role": "user", "content": "second"}])

    assert refresh_tokens_seen == expected_refresh_tokens


async def test_chat_and_streams_share_tokens_only_for_the_same_caller_until_refresh() -> None:
    now = 1000.0
    exchanged: list[str] = []
    authorizations: list[str] = []

    def handle(request: httpx.Request) -> httpx.Response:
        if request.url.host == "securetoken.googleapis.com":
            exchanged.append(parse_qs(request.content.decode())["refresh_token"][0])
            return httpx.Response(
                200, json={"id_token": f"id-{len(exchanged)}", "refresh_token": "rotated", "expires_in": "120"}
            )
        authorizations.append(request.headers["authorization"])
        if json.loads(request.content)["isStreaming"]:
            assert request.headers["accept"] == "text/event-stream, application/json"
            return httpx.Response(200, text='data: {"type":"finish","finishReason":"stop"}\n')
        assert request.headers["accept"] == "application/json"
        return httpx.Response(200, json={"text": "ok"})

    messages = [{"role": "user", "content": "hello"}]
    with httpx.Client(transport=httpx.MockTransport(handle)) as sync_http:
        async with httpx.AsyncClient(transport=httpx.MockTransport(handle)) as http:
            client = TanaProxyClient(
                TanaProxyConfig(refresh_token="default"), http_client=http, sync_http_client=sync_http, now=lambda: now
            )
            await client.chat_completion("claude-test", messages)
            now += 59
            assert list(client.stream_completion("claude-test", messages))
            # A 120-second token must refresh exactly 60 seconds before expiry.
            now += 1
            assert [chunk async for chunk in client.astream_completion("claude-test", messages)]
            assert list(client.stream_completion("claude-test", messages, refresh_token="other"))
            await client.chat_completion("claude-test", messages, refresh_token="other")
            await client.chat_completion("claude-test", messages)
            assert not http.is_closed
            assert not sync_http.is_closed

    assert exchanged == ["default", "default", "other", "default"]
    assert authorizations == ["Bearer id-1", "Bearer id-1", "Bearer id-2", "Bearer id-3", "Bearer id-3", "Bearer id-4"]


_DEMO_FACT_TOOL = {
    "type": "function",
    "function": {
        "name": "lookup_demo_fact",
        "description": "Look up a demo fact.",
        "parameters": {"type": "object", "properties": {"topic": {"type": "string"}}, "required": ["topic"]},
    },
}


@pytest.mark.parametrize(
    ("status", "error_type", "optional_params"),
    [
        pytest.param(429, litellm.RateLimitError, {"tools": [_DEMO_FACT_TOOL]}, id="rate-limit-llm-proxy-next"),
        pytest.param(401, litellm.AuthenticationError, {}, id="auth-llm-proxy"),
    ],
)
async def test_chat_completion_maps_upstream_status_to_litellm_error(
    status: int,
    error_type: type[litellm.RateLimitError] | type[litellm.AuthenticationError],
    optional_params: dict[str, Any],
) -> None:
    client = TanaProxyClient(TanaProxyConfig(refresh_token="refresh-1"))
    http = httpx.AsyncClient(transport=httpx.MockTransport(upstream_error_handler(status)))
    with patch.object(httpx, "AsyncClient", return_value=http), pytest.raises(error_type) as exc_info:
        await client.chat_completion("tana/claude-test", [{"role": "user", "content": "hi"}], optional_params)
    assert exc_info.value.status_code == status
    assert http.is_closed


def test_stream_completion_raises_rate_limit_error_on_429() -> None:
    client = TanaProxyClient(TanaProxyConfig(refresh_token="refresh-1"))
    http = httpx.Client(transport=httpx.MockTransport(upstream_error_handler(429)))
    with patch.object(httpx, "Client", return_value=http), pytest.raises(litellm.RateLimitError) as exc_info:
        list(client.stream_completion("tana/claude-test", [{"role": "user", "content": "hi"}], {}))
    assert exc_info.value.status_code == 429
    assert http.is_closed


async def test_astream_completion_raises_rate_limit_error_on_429() -> None:
    client = TanaProxyClient(TanaProxyConfig(refresh_token="refresh-1"))
    http = httpx.AsyncClient(transport=httpx.MockTransport(upstream_error_handler(429)))
    with patch.object(httpx, "AsyncClient", return_value=http), pytest.raises(litellm.RateLimitError) as exc_info:
        await anext(client.astream_completion("tana/claude-test", [{"role": "user", "content": "hi"}]))
    assert exc_info.value.status_code == 429
    assert http.is_closed


if __name__ == "__main__":
    pytest_bazel.main()
