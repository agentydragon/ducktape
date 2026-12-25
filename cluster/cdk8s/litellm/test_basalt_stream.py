"""A cold Basalt request can spend minutes loading a model or reading a prompt."""

import asyncio
import json
from collections.abc import AsyncIterator
from pathlib import Path

import httpx
import pytest
import pytest_bazel
from fastapi import FastAPI, Request
from fastapi.responses import StreamingResponse
from litellm.proxy import proxy_server

from cluster.cdk8s.litellm.config import main_proxy_config
from testing.asgi import serve_app_in_loop


async def test_basalt_keepalive_before_upstream_headers(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    config = main_proxy_config()
    [entry] = [e for e in config["model_list"] if e["model_name"].startswith("basalt/oai-chat/muse-")]
    params = entry["litellm_params"]
    assert params["keepalive_seconds"] == 30
    params["keepalive_seconds"] = 0.1
    upstream = FastAPI()
    release = asyncio.Event()
    session_headers = {"x-litellm-session-id": "from-ingress", "x-opencode-session-id": "from-client"}
    received: list[dict[str, str]] = []

    @upstream.post("/v1/chat/completions")
    async def completion(request: Request) -> StreamingResponse:
        received.append({key: request.headers[key] for key in session_headers if key in request.headers})
        body = await request.json()
        assert body["model"] == params["model"].removeprefix("openai/")
        assert "keepalive_seconds" not in body
        await asyncio.wait_for(release.wait(), timeout=10)

        async def chunks() -> AsyncIterator[str]:
            choice = {"index": 0, "delta": {"role": "assistant", "content": "ready"}, "finish_reason": "stop"}
            chunk = {
                "id": "chatcmpl-a",
                "model": body["model"],
                "created": 1,
                "object": "chat.completion.chunk",
                "choices": [choice],
            }
            yield f"data: {json.dumps(chunk)}\n\n"
            yield "data: [DONE]\n\n"

        return StreamingResponse(chunks(), media_type="text/event-stream")

    async with serve_app_in_loop(upstream) as origin:
        params["api_base"] = origin + "/v1"
        config["model_list"] = [entry]
        config["litellm_settings"]["callbacks"] = []
        config["litellm_settings"]["custom_provider_map"] = []
        config["router_settings"] = {"num_retries": 0}
        path = tmp_path / "litellm.yaml"
        path.write_text(json.dumps(config))
        monkeypatch.setenv("CONFIG_FILE_PATH", str(path))
        monkeypatch.setenv("LITELLM_MASTER_KEY", "sk-proxy-test")
        monkeypatch.setenv("DO_NOT_TRACK", "1")
        monkeypatch.delenv("DATABASE_URL", raising=False)
        async with (
            serve_app_in_loop(proxy_server.app) as proxy_origin,
            httpx.AsyncClient(base_url=proxy_origin, timeout=10) as client,
            client.stream(
                "POST",
                "/v1/chat/completions",
                headers={"authorization": "Bearer sk-proxy-test", **session_headers},
                json={"model": entry["model_name"], "stream": True, "messages": [{"role": "user", "content": "hello"}]},
            ) as response,
        ):
            assert response.status_code == 200, await response.aread()
            lines = response.aiter_lines()
            try:
                assert (await anext(lines)).startswith(":")
            finally:
                release.set()
            data = [line.removeprefix("data: ") async for line in lines if line.startswith("data: ")]
            # Basalt prioritizes the ingress ID, then falls back to its native OpenCode header.
            assert received == [session_headers]
            assert data[-1] == "[DONE]"
            assert (
                "".join(c["delta"].get("content") or "" for item in data[:-1] for c in json.loads(item)["choices"])
                == "ready"
            )


if __name__ == "__main__":
    pytest_bazel.main()
