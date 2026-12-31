"""The Sampler's Haiku route contract through the pinned LiteLLM proxy."""

import json
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
import pytest
import pytest_bazel
from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse, StreamingResponse
from litellm.proxy import proxy_server

from cluster.cdk8s.litellm.config import main_proxy_config
from model_catalog.catalog import HAIKU_5_5_API
from testing.asgi import serve_app_in_loop

# The Sampler includes both effort tokens on the ingress path from the first request.
_BETAS = (
    "compact-2026-09-04",
    "message-threads-2026-08-12",
    "mid-conversation-output-config-2026-07-01",
    "per-turn-control-2026-07-01",
    "thinking-binding-controls-2026-08-01",
)
_PRIMARY = "fixture-anthropic-primary"
_OTHER = "fixture-anthropic-other"
_MASTER_KEY = "sk-fixture-proxy"
_UPSTREAM_KEY = "sk-fixture-upstream"


async def test_sampler_attempt_has_one_upstream_dispatch(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    config = main_proxy_config()
    [entry] = [item for item in config["model_list"] if item["model_name"] == HAIKU_5_5_API.id]
    params = entry["litellm_params"]
    model = params["model"].removeprefix("anthropic/")
    upstream = FastAPI()
    seen: list[tuple[dict[str, str], dict[str, object]]] = []
    usage = {"input_tokens": 7, "output_tokens": 1}
    start: dict[str, object] = {
        "type": "message_start",
        "message": {
            "id": "msg_fixture",
            "type": "message",
            "role": "assistant",
            "model": model,
            "content": [],
            "usage": usage,
        },
    }
    text_start = {"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}}
    text = {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": "fixture"}}
    error: dict[str, object] = {"type": "error", "error": {"type": "overloaded_error", "message": "fixture overload"}}

    @upstream.post("/v1/messages", response_model=None)
    async def provider_messages(request: Request) -> JSONResponse | StreamingResponse:
        body = await request.json()
        seen.append((dict(request.headers), body))
        case = body["messages"][-1]["content"]
        if case == "rate limited":
            return JSONResponse(
                {"type": "error", "error": {"type": "rate_limit_error", "message": "fixture quota"}}, status_code=429
            )
        if case == "HTTP overload":
            return JSONResponse(error, status_code=529)
        events: list[dict[str, object]] = [start]
        if case != "overload before content":
            events.extend([text_start, text])
        if case in {"overload before content", "overload after content"}:
            events.append(error)
        else:
            events.extend(
                [
                    {"type": "content_block_stop", "index": 0},
                    {"type": "message_delta", "delta": {"stop_reason": "end_turn"}, "usage": usage},
                    {"type": "message_stop"},
                ]
            )

        async def chunks() -> AsyncIterator[str]:
            for event in events:
                yield f"event: {event['type']}\ndata: {json.dumps(event)}\n\n"

        return StreamingResponse(chunks(), media_type="text/event-stream")

    async with serve_app_in_loop(upstream) as origin:
        params.update(api_base=origin, api_key=_UPSTREAM_KEY)
        # Rename the test deployment only. Keep the router defaults and the generated
        # per-model policy so a change to their interaction is visible at the wire.
        config["model_list"] = [
            {**entry, "model_name": _PRIMARY},
            {"model_name": _OTHER, "litellm_params": {**params, "model": "anthropic/fixture-alternate"}},
        ]
        config["litellm_settings"].update(callbacks=[], custom_provider_map=[])
        path = tmp_path / "litellm.yaml"
        path.write_text(json.dumps(config))
        monkeypatch.setenv("CONFIG_FILE_PATH", str(path))
        monkeypatch.setenv("LITELLM_MASTER_KEY", _MASTER_KEY)
        monkeypatch.setenv("DO_NOT_TRACK", "1")
        monkeypatch.delenv("DATABASE_URL", raising=False)
        async with (
            serve_app_in_loop(proxy_server.app) as proxy_origin,
            httpx.AsyncClient(base_url=proxy_origin, timeout=10) as client,
        ):
            beta_headers = []
            for case, status in (
                ("initial", 200),
                ("effort change", 200),
                ("continued", 200),
                ("rate limited", 429),
                ("HTTP overload", 529),
                ("overload before content", 200),
                ("overload after content", 200),
            ):
                messages: list[dict[str, object]] = [{"role": "user", "content": case}]
                body: dict[str, object] = {
                    "model": _PRIMARY,
                    "max_tokens": 512,
                    "stream": True,
                    "thinking": {"type": "adaptive", "block_binding": {"prefix_mismatch_behavior": "error"}},
                    "output_config": {"effort": "low"},
                    "cache_control": {"type": "ephemeral", "ttl": "5m"},
                    "diagnostics": {"previous_message_id": None},
                    "messages": messages,
                }
                if case == "effort change":
                    messages.insert(0, {"role": "system", "content": "", "output_config": {"effort": "high"}})
                elif case == "continued":
                    body["thread"] = {"type": "continue", "previous_message_id": "msg_fixture"}
                before = len(seen)
                response = await client.post(
                    "/v1/messages",
                    headers={
                        "authorization": f"Bearer {_MASTER_KEY}",
                        "anthropic-beta": ",".join(_BETAS),
                        "anthropic-version": "2023-06-01",
                    },
                    json=body,
                )
                assert response.status_code == status, response.text
                [(headers, sent)] = seen[before:]
                assert sent == {**body, "model": model}
                assert headers["x-api-key"] == _UPSTREAM_KEY
                assert "authorization" not in headers
                beta_headers.append(headers["anthropic-beta"])
                if case in {"overload before content", "overload after content"}:
                    events = [
                        json.loads(line.removeprefix("data: "))
                        for line in response.text.splitlines()
                        if line.startswith("data: ")
                    ]
                    assert events[-1] == error
                    assert any(event == text for event in events) == (case == "overload after content")
                    assert sum(event["type"] == "message_start" for event in events) == 1
                elif status == 200:
                    assert "event: message_stop\n" in response.text
            assert beta_headers == [",".join(_BETAS)] * len(seen)


if __name__ == "__main__":
    pytest_bazel.main()
