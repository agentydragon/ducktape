"""HTTP contract for the direct OpenAI route through the pinned LiteLLM proxy."""

import copy
import json
from pathlib import Path
from typing import Any

import httpx
import pytest
import pytest_bazel
from fastapi import FastAPI, Request
from litellm.proxy import proxy_server

from cluster.cdk8s.litellm.config import main_proxy_config
from testing.asgi import serve_app_in_loop


async def test_direct_openai_responses_preserves_tool_continuation(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    model_name = "openai/oai-responses/gpt-6-luna"
    entry = copy.deepcopy(next(e for e in main_proxy_config()["model_list"] if e["model_name"] == model_name))
    assert entry["litellm_params"]["model"] == "openai/gpt-6-luna"
    assert entry["model_info"]["mode"] == "responses"
    assert entry["litellm_params"]["api_key"] == "os.environ/OPENAI_API_KEY"

    upstream = FastAPI()
    requests: list[tuple[str, str | None, dict[str, Any]]] = []

    @upstream.post("/v1/responses")
    async def respond(request: Request) -> dict[str, Any]:
        body = await request.json()
        requests.append((request.url.path, request.headers.get("authorization"), body))
        output: list[dict[str, Any]]
        if len(requests) == 1:
            output = [
                {
                    "id": "fc_test",
                    "type": "function_call",
                    "status": "completed",
                    "call_id": "call_test",
                    "name": "lookup_fact",
                    "arguments": '{"topic":"maple"}',
                }
            ]
        else:
            output = [
                {
                    "id": "msg_test",
                    "type": "message",
                    "status": "completed",
                    "role": "assistant",
                    "content": [{"type": "output_text", "text": "The fact is maple.", "annotations": []}],
                }
            ]
        return {
            "id": f"resp_{len(requests)}",
            "object": "response",
            "created_at": 1,
            "status": "completed",
            "model": "gpt-6-luna",
            "output": output,
            "usage": {"input_tokens": 5, "output_tokens": 4, "total_tokens": 9},
        }

    async with serve_app_in_loop(upstream) as upstream_origin:
        entry["litellm_params"]["api_base"] = upstream_origin + "/v1"
        entry["litellm_params"]["api_key"] = "sk-upstream-test"
        config_path = tmp_path / "litellm.yaml"
        config_path.write_text(
            json.dumps(
                {
                    "model_list": [entry],
                    "litellm_settings": {"drop_params": True},
                    "router_settings": {"num_retries": 0},
                }
            )
        )
        monkeypatch.setenv("CONFIG_FILE_PATH", str(config_path))
        monkeypatch.setenv("LITELLM_MASTER_KEY", "sk-proxy-test")
        monkeypatch.setenv("DO_NOT_TRACK", "1")
        monkeypatch.delenv("DATABASE_URL", raising=False)
        async with (
            serve_app_in_loop(proxy_server.app) as proxy_origin,
            httpx.AsyncClient(base_url=proxy_origin, timeout=10) as client,
        ):
            headers = {"authorization": "Bearer sk-proxy-test"}
            models = await client.get("/v1/models", headers=headers)
            assert models.status_code == 200, models.text
            assert model_name in {item["id"] for item in models.json()["data"]}, models.text
            first = await client.post(
                "/v1/responses",
                headers=headers,
                json={
                    "model": model_name,
                    "input": "Find the maple fact",
                    "store": False,
                    "prompt_cache_key": "session-test",
                    "reasoning": {"effort": "low", "summary": "auto"},
                    "include": ["reasoning.encrypted_content"],
                    "tools": [
                        {
                            "type": "function",
                            "name": "lookup_fact",
                            "description": "Lookup a fact",
                            "parameters": {"type": "object", "properties": {"topic": {"type": "string"}}},
                        }
                    ],
                },
            )
            assert first.status_code == 200, first.text
            assert first.json()["output"][0]["call_id"] == "call_test"
            second = await client.post(
                "/v1/responses",
                headers=headers,
                json={
                    "model": model_name,
                    "input": [
                        first.json()["output"][0],
                        {"type": "function_call_output", "call_id": "call_test", "output": "Maple is a tree."},
                    ],
                    "store": False,
                    "prompt_cache_key": "session-test",
                },
            )
            assert second.status_code == 200, second.text
            assert second.json()["output"][0]["content"][0]["text"] == "The fact is maple."

    assert len(requests) == 2
    assert [path for path, _, _ in requests] == ["/v1/responses", "/v1/responses"]
    assert all(auth == "Bearer sk-upstream-test" for _, auth, _ in requests)
    first_body = requests[0][2]
    assert first_body["model"] == "gpt-6-luna"
    assert first_body["store"] is False
    assert first_body["prompt_cache_key"] == "session-test"
    assert first_body["reasoning"] == {"effort": "low", "summary": "auto"}
    assert first_body["include"] == ["reasoning.encrypted_content"]
    assert first_body["tools"][0]["name"] == "lookup_fact"
    second_input = requests[1][2]["input"]
    assert second_input[0]["type"] == "function_call"
    assert second_input[1] == {"type": "function_call_output", "call_id": "call_test", "output": "Maple is a tree."}


if __name__ == "__main__":
    pytest_bazel.main()
