"""Coverage for the ANTHROPIC branch of the MAF client builder.

The agent e2e tests only exercise the OpenAI shapes, so the Anthropic wiring went unrun
until a cluster anthropic model existed — and shipped a bug: the SDK posts to
`/v1/messages`, but it was handed `OPENAI_BASE_URL` (`.../v1`), so it hit `/v1/v1/messages`
and 404'd. These tests pin the URL handling and drive a real MAF agent turn built by
`build_chat_client` against a local fake `/v1/messages` backend. A request to another path fails.
"""

from __future__ import annotations

import pytest
import pytest_bazel
from agent_framework import Agent
from fastapi import FastAPI, Request

from openai_utils.api_shape import LLMApiShape
from props.agents.af.client import anthropic_base_url, build_chat_client
from testing.asgi import serve_app_in_loop

_PROXY = "http://props-llm-proxy:8000"


def test_anthropic_base_url_strips_v1() -> None:
    # OPENAI_BASE_URL ends in /v1; the anthropic SDK appends /v1/messages itself.
    assert anthropic_base_url(f"{_PROXY}/v1") == _PROXY
    # No-op when already bare (defensive).
    assert anthropic_base_url(_PROXY) == _PROXY


def test_default_options_are_shape_specific(monkeypatch: pytest.MonkeyPatch) -> None:
    # store=False only for the Responses client (stateless); never for Anthropic (the SDK
    # rejects unknown kwargs) and not needed for chat-completions (stateless already).
    monkeypatch.setenv("OPENAI_BASE_URL", f"{_PROXY}/v1")
    monkeypatch.setenv("OPENAI_API_KEY", "creds")
    assert build_chat_client("m", LLMApiShape.RESPONSES).default_options == {"store": False}
    assert build_chat_client("m", LLMApiShape.ANTHROPIC).default_options == {}
    assert build_chat_client("m", LLMApiShape.CHAT_COMPLETIONS).default_options == {}


def _anthropic_message_response(text: str) -> dict:
    return {
        "id": "msg_test",
        "type": "message",
        "role": "assistant",
        "model": "glm-4.6",
        "content": [{"type": "text", "text": text}],
        "stop_reason": "end_turn",
        "stop_sequence": None,
        "usage": {"input_tokens": 11, "output_tokens": 7},
    }


async def test_anthropic_agent_turn_hits_v1_messages(monkeypatch: pytest.MonkeyPatch) -> None:
    """build_chat_client(ANTHROPIC) + a MAF agent turn must reach the proxy's `/v1/messages`
    exactly (not `/v1/v1/messages`). The env mirrors what the orchestrator sets: an
    OPENAI_BASE_URL ending in `/v1`."""
    upstream = FastAPI()

    @upstream.post("/v1/messages")
    async def messages(request: Request) -> dict:
        # The proxy expects Authorization: Bearer (auth_token).
        assert request.headers["authorization"] == "Bearer creds"
        return _anthropic_message_response("hello from glm")

    async with serve_app_in_loop(upstream) as origin:
        monkeypatch.setenv("OPENAI_BASE_URL", f"{origin}/v1")
        monkeypatch.setenv("OPENAI_API_KEY", "creds")
        setup = build_chat_client("glm-4.6", LLMApiShape.ANTHROPIC)
        # The Anthropic SDK rejects a `store` kwarg client-side; it must not be a default option.
        assert "store" not in setup.default_options
        agent = Agent(client=setup.client, instructions="You are a test agent.", default_options=setup.default_options)
        result = await agent.run("hi")

    assert "hello from glm" in result.text


if __name__ == "__main__":
    pytest_bazel.main()
