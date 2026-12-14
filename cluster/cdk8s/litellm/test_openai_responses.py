"""HTTP contract for the direct OpenAI and ChatGPT subscription routes through the pinned LiteLLM proxy."""

import copy
import json
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any

import httpx
import pytest
import pytest_bazel
from fastapi import FastAPI, Request
from fastapi.responses import StreamingResponse
from litellm.proxy import proxy_server

from cluster.cdk8s.litellm.config import main_proxy_config
from testing.asgi import serve_app_in_loop


@pytest.mark.parametrize(
    ("model_name", "key"),
    [
        ("openai/oai-responses/gpt-6-luna", "OPENAI_API_KEY"),
        ("chatgpt-sub/oai-responses/gpt-6-luna", "CLIPROXY_CLIENT_KEY"),
    ],
)
async def test_openai_responses_preserves_tool_continuation(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, model_name: str, key: str
) -> None:
    entry = copy.deepcopy(next(e for e in main_proxy_config()["model_list"] if e["model_name"] == model_name))
    assert entry["litellm_params"]["model"] == "openai/gpt-6-luna"
    assert entry["model_info"]["mode"] == "responses"
    assert entry["litellm_params"]["api_key"] == f"os.environ/{key}"

    upstream = FastAPI()
    requests: list[tuple[str, str | None, dict[str, Any]]] = []
    request_headers: list[dict[str, str]] = []

    @upstream.post("/v1/responses")
    async def respond(request: Request) -> Any:
        body = await request.json()
        requests.append((request.url.path, request.headers.get("authorization"), body))
        request_headers.append(dict(request.headers))
        if body.get("stream"):
            compacted = {"type": "compaction", "id": "compact_test", "encrypted_content": "opaque-test"}
            response = {
                "id": "resp_compact",
                "object": "response",
                "created_at": 1,
                "status": "completed",
                "model": "gpt-6-luna",
                "output": [compacted],
                "usage": {"input_tokens": 5, "output_tokens": 4, "total_tokens": 9},
            }

            async def events() -> AsyncIterator[str]:
                for event in (
                    {"type": "response.created", "response": {**response, "status": "in_progress", "output": []}},
                    {"type": "response.output_item.done", "output_index": 0, "item": compacted},
                    {"type": "response.completed", "response": response},
                ):
                    yield f"event: {event['type']}\ndata: {json.dumps(event)}\n\n"
                yield "data: [DONE]\n\n"

            return StreamingResponse(events(), media_type="text/event-stream")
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
        config = main_proxy_config()
        config["model_list"] = [entry]
        # Keep the production header-forwarding setting; unrelated providers and observability
        # have no role in this HTTP contract.
        config["litellm_settings"]["callbacks"] = []
        config["litellm_settings"]["custom_provider_map"] = []
        config["router_settings"] = {"num_retries": 0}
        assert config["general_settings"]["forward_client_headers_to_llm_api"] is True
        config_path.write_text(json.dumps(config))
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

            compaction_input = [
                {
                    "type": "additional_tools",
                    "role": "developer",
                    "tools": [
                        {
                            "type": "custom",
                            "name": "exec",
                            "description": "Run JavaScript",
                            "format": {"type": "grammar", "syntax": "lark", "definition": "start: /[^\\n]+/"},
                        }
                    ],
                },
                {"role": "user", "content": [{"type": "input_text", "text": "Keep the maple fact."}]},
                {"type": "compaction_trigger"},
            ]
            async with client.stream(
                "POST",
                "/v1/responses",
                headers={
                    **headers,
                    "x-openai-internal-codex-responses-lite": "true",
                    "x-codex-beta-features": "remote_compaction_v2",
                    "x-codex-exclude": "tools,usage.attribution",
                },
                json={
                    "model": model_name,
                    "instructions": "Keep context compact.",
                    "input": compaction_input,
                    "stream": True,
                    "store": False,
                    "prompt_cache_key": "session-test",
                    "parallel_tool_calls": False,
                    "reasoning": {"effort": "low", "summary": "auto", "context": "all_turns"},
                    "include": ["reasoning.encrypted_content"],
                    # The pinned proxy currently drops this field. Include it so the
                    # test sends the sampler's full request shape.
                    "client_metadata": {
                        "session_id": "session-test",
                        "thread_id": "thread-test",
                        "turn_id": "turn-test",
                    },
                },
            ) as streamed:
                assert streamed.status_code == 200, await streamed.aread()
                lines = [line async for line in streamed.aiter_lines()]
            stream_events = [json.loads(line.removeprefix("data: ")) for line in lines if line.startswith("data: {")]
            assert [event["type"] for event in stream_events] == [
                "response.created",
                "response.output_item.done",
                "response.completed",
            ], lines
            assert stream_events[1]["item"]["encrypted_content"] == "opaque-test"
            assert stream_events[2]["response"]["output"][0]["encrypted_content"] == "opaque-test"
            assert stream_events[2]["response"]["usage"]["total_tokens"] == 9

    assert len(requests) == 3
    assert [path for path, _, _ in requests] == ["/v1/responses"] * 3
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
    assert request_headers[2]["x-openai-internal-codex-responses-lite"] == "true"
    assert request_headers[2]["x-codex-beta-features"] == "remote_compaction_v2"
    assert "x-codex-exclude" not in request_headers[0]
    assert request_headers[2]["x-codex-exclude"] == "tools,usage.attribution"
    compact_body = requests[2][2]
    assert compact_body["model"] == "gpt-6-luna"
    assert compact_body["input"] == compaction_input
    assert compact_body["prompt_cache_key"] == "session-test"
    assert compact_body["reasoning"] == {"effort": "low", "summary": "auto", "context": "all_turns"}
    assert compact_body["include"] == ["reasoning.encrypted_content"]
    assert compact_body["stream"] is True
    assert compact_body["store"] is False
    assert compact_body["parallel_tool_calls"] is False


if __name__ == "__main__":
    pytest_bazel.main()
