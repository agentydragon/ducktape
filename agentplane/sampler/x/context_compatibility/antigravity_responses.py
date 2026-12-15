"""Probe Antigravity context replay through the staging LiteLLM Responses bridge."""

import argparse
import http.client
import json
import os
import secrets
from typing import Any


def turn(model: str, history: list[dict[str, Any]], cache_key: str) -> tuple[list[dict[str, Any]], str]:
    request = {
        "model": "antigravity/ant-messages/" + model,
        "input": history,
        "instructions": "Answer briefly. When asked to repeat a call sign, reproduce it exactly.",
        "stream": True,
        "store": False,
        "prompt_cache_key": cache_key,
        "parallel_tool_calls": False,
        "reasoning": {"effort": "low"},
        "include": ["reasoning.encrypted_content"],
        "max_output_tokens": 512,
    }
    headers = {"Authorization": "Bearer " + os.environ["LITELLM_MASTER_KEY"], "Content-Type": "application/json"}
    conn = http.client.HTTPConnection("127.0.0.1", 4000, timeout=120)
    items: list[dict[str, Any]] = []
    try:
        conn.request("POST", "/v1/responses", json.dumps(request), headers)
        response = conn.getresponse()
        if response.status != 200:
            raise ValueError(f"HTTP {response.status}: {response.read(4096).decode(errors='replace')[:800]}")
        for line in response:
            if not line.startswith(b"data:") or line[5:].strip() == b"[DONE]":
                continue
            event = json.loads(line[5:])
            match event.get("type"):
                case "response.output_item.done":
                    items.append(event["item"])
                case "response.completed":
                    text = "".join(
                        part["text"]
                        for item in items
                        if item["type"] == "message"
                        for part in item["content"]
                        if part["type"] == "output_text"
                    ).strip()
                    if not text:
                        raise ValueError("completed without assistant output text")
                    return items, text
                case "response.failed" | "response.incomplete" | "error":
                    detail = event.get("response", event)
                    raise ValueError(
                        str(detail.get("error") or detail.get("incomplete_details") or event["type"])[:800]
                    )
        raise ValueError("stream ended before response.completed")
    finally:
        conn.close()


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("models", nargs="+", help="Antigravity model IDs in replay order")
    args = parser.parse_args()
    cache_key = "antigravity-probe-" + secrets.token_hex(4)
    history: list[dict[str, Any]] = []
    expected = ""
    failed = False
    for model in args.models:
        prompt = (
            "Repeat only the exact call sign from the first assistant reply."
            if expected
            else f"Invent a call sign starting with {cache_key[-8:]} followed by two words of your choice. "
            "Reply only with the call sign."
        )
        user = {"type": "message", "role": "user", "content": [{"type": "input_text", "text": prompt}]}
        try:
            items, answer = turn(model, [*history, user], cache_key)
            if expected and answer != expected:
                raise ValueError("replay produced a different call sign")
            if not expected and (cache_key[-8:] not in answer or answer.strip() == cache_key[-8:]):
                raise ValueError("seed did not supply a call sign with the requested nonce")
        except (ValueError, OSError, http.client.HTTPException) as exc:
            print(model, "replay" if expected else "seed", str(exc), flush=True)
            failed = True
            continue
        print(model, "exact replay" if expected else "seed OK", [i["type"] for i in items], flush=True)
        expected = answer
        history.extend([user, *items])
    raise SystemExit(int(failed))


if __name__ == "__main__":
    main()
