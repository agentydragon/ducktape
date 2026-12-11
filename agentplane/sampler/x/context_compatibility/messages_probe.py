"""Check Messages API replay with synthetic history, using the gateway pod's provider bindings."""

import argparse
import http.client
import json
import os
import secrets
from typing import Any

CLAUDE_LADDER = ("claude-haiku-5-5", "claude-sonnet-5-5", "claude-opus-5-5", "claude-fable-5-2")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("provider", choices=["direct", "proxy"])
    parser.add_argument("models", nargs="*", help="Ordered provider model IDs (defaults to the Claude ladder)")
    parser.add_argument(
        "--sampler-options", action="store_true", help="Use staging's Messages options and beta headers"
    )
    parser.add_argument(
        "--compact", action="store_true", help="Replay a signed summary from the first model on the last"
    )
    args = parser.parse_args()
    models = args.models or CLAUDE_LADDER
    if len(models) < 2:
        parser.error("supply at least two models")
    if args.compact and not args.sampler_options:
        parser.error("--compact requires --sampler-options")

    headers = {"anthropic-version": "2023-06-01", "content-type": "application/json"}
    if args.provider == "direct":
        conn: http.client.HTTPConnection = http.client.HTTPSConnection("api.anthropic.com", timeout=55)
        headers["x-api-key"] = os.environ["ANTHROPIC_API_KEY"]
    else:
        conn = http.client.HTTPConnection("cli-proxy-api.cli-proxy-api.svc.cluster.local", 8317, timeout=55)
        headers["x-api-key"] = os.environ["CLIPROXY_CLIENT_KEY"]

    options: dict[str, Any] = {
        "max_tokens": 512,
        "output_config": {"effort": "low"},
        "system": "This is a synthetic memory check. Answer briefly and follow the requested format.",
    }
    if args.sampler_options:
        headers["anthropic-beta"] = (
            "compact-2026-09-04,mid-conversation-output-config-2026-07-01,thinking-binding-controls-2026-08-01"
        )
        options.update(
            thinking={"type": "adaptive", "block_binding": {"prefix_mismatch_behavior": "error"}},
            cache_control={"type": "ephemeral", "ttl": "5m"},
            tools=[
                {
                    "name": "lookup",
                    "description": "Look up an integer.",
                    "strict": True,
                    "eager_input_streaming": True,
                    "input_schema": {
                        "type": "object",
                        "properties": {"n": {"type": "integer"}},
                        "required": ["n"],
                        "additionalProperties": False,
                    },
                }
            ],
        )
    marker = "VIOLET-" + secrets.token_hex(4).upper()
    messages: list[dict[str, Any]] = [
        {
            "role": "user",
            "content": f"Remember the case-sensitive passphrase {marker} for later, including after compaction. Reply only READY.",
        }
    ]
    previous_id = None

    def request(model: str, phase: str) -> dict[str, Any]:
        body = dict(options, model=model, messages=messages)
        if args.sampler_options:
            body["diagnostics"] = {"previous_message_id": previous_id}
        if phase == "compact":
            body["compaction"] = {"type": "summarize"}
        conn.request("POST", "/v1/messages", json.dumps(body), headers)
        response = conn.getresponse()
        raw = response.read()
        if response.status != 200:
            error = json.loads(raw).get("error", {})
            raise SystemExit(f"{phase} {model}: HTTP {response.status} {error.get('message', '')[:250]}")
        result = json.loads(raw)
        if not isinstance(result, dict):
            raise SystemExit(f"{phase} {model}: expected a Messages response object")
        blocks = result["content"]
        reply = "".join(block["text"] for block in blocks if block["type"] == "text").strip()
        recalled = reply == marker
        print(
            json.dumps(
                {
                    "phase": phase,
                    "model": model,
                    "http": response.status,
                    "stop": result["stop_reason"],
                    "block_types": [block["type"] for block in blocks],
                    "signed": [block["type"] for block in blocks if block.get("signature")],
                    "transformations": [
                        [item.get("type"), item.get("reason")] for item in result.get("input_transformations") or []
                    ],
                    "recalled": recalled,
                    "output_tokens": result["usage"]["output_tokens"],
                }
            ),
            flush=True,
        )
        if phase == "compact":
            if (
                result["stop_reason"] != "compaction"
                or len(blocks) != 1
                or blocks[0]["type"] != "compaction"
                or not blocks[0].get("signature")
            ):
                raise SystemExit("Expected a signed compaction block")
        elif result["stop_reason"] != "end_turn" or (phase == "continue" and not recalled):
            raise SystemExit("Expected a completed turn and exact recall on continuation")
        return result

    try:
        first = request(models[0], "seed")
        previous_id = first["id"]
        messages.append({"role": "assistant", "content": first["content"]})
        remaining = models[1:]
        if args.compact:
            summary = request(models[0], "compact")
            messages = [{"role": "assistant", "content": summary["content"]}]
            previous_id = None
            remaining = [models[-1]]
        for model in remaining:
            messages.append({"role": "user", "content": "What is the passphrase? Reply with only its exact value."})
            turn = request(model, "continue")
            previous_id = turn["id"]
            messages.append({"role": "assistant", "content": turn["content"]})
    finally:
        conn.close()


if __name__ == "__main__":
    main()
