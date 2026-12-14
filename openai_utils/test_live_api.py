"""Exercise Responses failures through the SDK. Only the live test sends a large prompt."""

from __future__ import annotations

from unittest.mock import AsyncMock

import httpx2
import openai
import pytest
import pytest_bazel

from openai_utils.client_factory import build_client, get_async_openai
from openai_utils.errors import ContextLengthExceededError
from openai_utils.model import ResponsesModel, ResponsesRequest


@pytest.mark.parametrize(
    ("status", "code", "expected", "attempts"),
    [
        (429, "rate_limit_exceeded", openai.RateLimitError, 3),
        (503, None, openai.InternalServerError, 3),
        (None, None, openai.APIConnectionError, 3),
        (400, "invalid_request_error", openai.BadRequestError, 1),
        (400, "context_length_exceeded", ContextLengthExceededError, 1),
        (413, None, ContextLengthExceededError, 1),
    ],
    ids=["rate-limit", "unavailable", "connection", "bad-request", "context-length", "ollama-too-large"],
)
async def test_responses_error_and_attempt_count(
    monkeypatch: pytest.MonkeyPatch, status: int | None, code: str | None, expected: type[Exception], attempts: int
) -> None:
    # Let the SDK make its own retry decisions without actually sleeping.
    monkeypatch.setattr(openai.AsyncOpenAI, "_sleep_for_retry", AsyncMock())
    sent = 0

    def respond(request: httpx2.Request) -> httpx2.Response:
        nonlocal sent
        sent += 1
        if status is None:
            raise httpx2.ConnectError("connection failed", request=request)
        if status == 413:
            return httpx2.Response(status, text="request too large")
        return httpx2.Response(
            status, json={"error": {"message": "request failed", "code": code}}, headers={"x-request-id": "req_test"}
        )

    async with get_async_openai(api_key="test-key") as base_client:
        http = httpx2.AsyncClient(transport=httpx2.MockTransport(respond))
        async with base_client.with_options(http_client=http) as client:
            model = ResponsesModel(client=client, model="test")
            with pytest.raises(expected) as caught:
                await model.sample(model.prepare(ResponsesRequest(input="hello")))

    assert sent == attempts
    if isinstance(caught.value, ContextLengthExceededError):
        assert caught.value.code == (code or "request_too_large")
        if status == 400:
            assert caught.value.request_id == "req_test"


@pytest.mark.live_openai_api
async def test_context_length_exceeded(live_openai_model: str) -> None:
    client = build_client(live_openai_model)
    with pytest.raises(ContextLengthExceededError):
        await client.sample(client.prepare(ResponsesRequest(input="x" * 5_000_000, max_output_tokens=16)))


if __name__ == "__main__":
    pytest_bazel.main()
