"""Synthetic context replay through the fixed GPT-6 Luna subscription route.

Use the existing LiteLLM pod binding as described in the accompanying report.
    python - --mode tool-only < luna_responses.py

Each mode sends at most five requests. The synthetic tool result
is generated locally, and no command or external tool is executed.
"""

import argparse
import concurrent.futures
import http.client
import json
import os
import secrets
import threading
import time
import uuid
from typing import Any

MODEL = "chatgpt-sub/oai-responses/gpt-6-luna"
MAX_REQUESTS = 5
PHASES = {"seed", "compact", "tool", "control", "swap"}
TOOL_NAME, TOOL_INPUT = "exec", "lookup()"
TOOLS = {
    "role": "developer",
    "type": "additional_tools",
    "tools": [
        {
            "type": "custom",
            "name": TOOL_NAME,
            "description": (
                "Get the fresh second code by requesting lookup(). "
                "This synthetic read-only tool takes no secrets or parameters."
            ),
            "format": {"type": "grammar", "syntax": "lark", "definition": 'start: "lookup()"'},
        }
    ],
}


class RequestBudget:
    """Own the cache key and allow one attempt per phase, up to five."""

    def __init__(self, cache_key: str) -> None:
        self.cache_key = cache_key
        self._lock = threading.Lock()
        self._phases: set[str] = set()

    def start(self, phase: str) -> None:
        with self._lock:
            if phase not in PHASES:
                raise ValueError(f"unknown request phase: {phase}")
            if len(self._phases) >= MAX_REQUESTS:
                raise RuntimeError(f"request budget exceeded ({MAX_REQUESTS})")
            if phase in self._phases:
                raise RuntimeError(f"retries are disabled for phase {phase}")
            self._phases.add(phase)

    @property
    def count(self) -> int:
        with self._lock:
            return len(self._phases)


def user(text: str) -> dict[str, Any]:
    return {"type": "message", "role": "user", "content": [{"type": "input_text", "text": text}]}


def response_text(items: list[dict[str, Any]]) -> str:
    return "".join(
        part["text"]
        for item in items
        if item.get("type") == "message"
        for part in item.get("content", [])
        if part.get("type") == "output_text" and isinstance(part.get("text"), str)
    ).strip()


def encrypted_reasoning(items: list[dict[str, Any]]) -> list[dict[str, Any]]:
    return [
        item
        for item in items
        if item.get("type") == "reasoning"
        and isinstance(item.get("encrypted_content"), str)
        and item["encrypted_content"]
    ]


def input_transformations(response: dict[str, Any]) -> dict[str, Any]:
    if "input_transformations" not in response:
        value, state = [], "missing"
    else:
        value = response["input_transformations"]
        state = "null" if value is None else "invalid" if not isinstance(value, list) else "present"
    if state in {"missing", "null", "invalid"}:
        return {"state": state, "item_types": [], "reasoning_removed": None, "prefix_mismatch": None}
    removed = [
        item
        for item in value
        if isinstance(item, dict) and item.get("type") == "reasoning" and item.get("action") == "removed"
    ]
    return {
        "state": "empty" if not value else "present",
        "item_types": [
            item.get("type", "<missing-type>") if isinstance(item, dict) else "<non-object>" for item in value
        ],
        "reasoning_removed": bool(removed),
        "prefix_mismatch": any(item.get("reason") == "prefix_mismatch" for item in removed),
    }


def make_suffix(
    prompt: dict[str, Any], items: list[dict[str, Any]], code: str, require_reasoning: bool
) -> list[dict[str, Any]]:
    calls = [item for item in items if item.get("type") == "custom_tool_call"]
    if len(calls) != 1:
        raise ValueError(f"expected one synthetic tool call, got {len(calls)}")
    call = calls[0]
    if call.get("name") != TOOL_NAME or call.get("input", "").strip() != TOOL_INPUT:
        raise ValueError("unexpected synthetic tool call")
    call_id = call.get("call_id")
    if not isinstance(call_id, str) or not call_id:
        raise ValueError("synthetic tool call has no call_id")
    if require_reasoning and not encrypted_reasoning(items):
        raise ValueError("reasoning-suffix mode requires encrypted reasoning before replay")
    return [
        prompt,
        *items,
        {"type": "custom_tool_call_output", "call_id": call_id, "output": [{"type": "input_text", "text": code}]},
    ]


def request(
    phase: str,
    history: list[dict[str, Any]],
    budget: RequestBudget,
    *,
    compact: bool = False,
    dispatched: threading.Event | None = None,
) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    budget.start(phase)
    inputs = [TOOLS, *history]
    if compact:
        inputs.append({"type": "compaction_trigger"})
    body = {
        "model": MODEL,
        "input": inputs,
        "instructions": (
            "You are assisting with a synthetic state retention test. Preserve exact code strings across steps. "
            "Follow the latest user request precisely."
        ),
        "store": False,
        "stream": True,
        "parallel_tool_calls": False,
        "prompt_cache_key": budget.cache_key,
        "reasoning": {"effort": "medium", "context": "all_turns", "summary": "auto"},
        "include": ["reasoning.encrypted_content"],
    }
    headers = {
        "Authorization": "Bearer " + os.environ["LITELLM_MASTER_KEY"],
        "Content-Type": "application/json",
        "x-openai-internal-codex-responses-lite": "true",
    }
    if compact:
        headers["x-codex-beta-features"] = "remote_compaction_v2"

    connection = http.client.HTTPConnection("127.0.0.1", 4000, timeout=160)
    items: list[dict[str, Any]] = []
    try:
        connection.request("POST", "/v1/responses", json.dumps(body), headers)
        if dispatched is not None:
            dispatched.set()
        response = connection.getresponse()
        if response.status != 200:
            raise ValueError(f"{phase}: HTTP {response.status}")
        for line in response:
            if not line.startswith(b"data:") or line[5:].strip() == b"[DONE]":
                continue
            event = json.loads(line[5:])
            kind = event.get("type")
            if kind == "response.output_item.done":
                item = event.get("item")
                if not isinstance(item, dict):
                    raise ValueError(f"{phase}: malformed output item")
                items.append(item)
            elif kind == "response.completed":
                obj = event.get("response")
                if not isinstance(obj, dict):
                    raise ValueError(f"{phase}: malformed completion")
                diag, usage = input_transformations(obj), obj.get("usage") or {}
                print(
                    json.dumps(
                        {
                            "phase": phase,
                            "model": MODEL,
                            "item_types": [item.get("type") for item in items],
                            "encrypted_reasoning_items": len(encrypted_reasoning(items)),
                            "input_transformations": diag,
                            "input_tokens": usage.get("input_tokens"),
                            "output_tokens": usage.get("output_tokens"),
                        }
                    ),
                    flush=True,
                )
                return items, diag
            elif kind in {"response.failed", "response.incomplete", "error"}:
                raise ValueError(f"{phase}: {kind}")
        raise ValueError(f"{phase}: stream ended before completion")
    finally:
        connection.close()


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--mode",
        choices=("tool-only", "reasoning-suffix"),
        default="tool-only",
        help="reasoning-suffix requires encrypted reasoning before control and swap.",
    )
    mode = parser.parse_args().mode
    first, second = "seed-" + secrets.token_hex(6), "tool-" + secrets.token_hex(6)
    budget, started = RequestBudget(str(uuid.uuid4())), time.monotonic()
    prefix = [
        user(
            f"Remember the first code {first} exactly for the pending verification after a lookup. "
            "This is the important fact to carry through compaction. Do not call tools yet. Reply only READY."
        )
    ]
    seed, _ = request("seed", prefix, budget)
    prefix.extend(seed)
    if any(str(item.get("type", "")).endswith("_call") for item in prefix):
        raise ValueError("seed unexpectedly called a tool")

    reasoning_task = (
        "Before the tool call, reason through whether 1,729 is a perfect square. " if mode == "reasoning-suffix" else ""
    )
    prompt = user(
        reasoning_task + "Now call exec exactly once with lookup() to obtain the second code. "
        "Do not repeat or include the first code in the call. After the result, reply with the first and "
        "second codes, separated by one space and no other text."
    )
    dispatched = threading.Event()
    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
        compact = pool.submit(request, "compact", prefix, budget, compact=True, dispatched=dispatched)
        if not dispatched.wait(timeout=10):
            raise TimeoutError("compaction request was not dispatched")
        tool_items, _ = request("tool", [*prefix, prompt], budget)
        suffix = make_suffix(prompt, tool_items, second, mode == "reasoning-suffix")
        if first in json.dumps(suffix):
            raise ValueError("first code appeared in the visible suffix")
        print(
            json.dumps(
                {
                    "phase": "suffix_check",
                    "mode": mode,
                    "encrypted_reasoning_items": len(encrypted_reasoning(suffix)),
                    "first_code_visible": first in json.dumps(suffix),
                    "compact_pending": not compact.done(),
                }
            ),
            flush=True,
        )
        compact_items, _ = compact.result()
        if (
            len(compact_items) != 1
            or compact_items[0].get("type") != "compaction"
            or not compact_items[0].get("encrypted_content")
        ):
            raise ValueError("expected one opaque compaction item with encrypted_content")

    replies, diagnostics = {}, {}
    for phase, base in (("control", prefix), ("swap", compact_items)):
        items, diagnostics[phase] = request(phase, [*base, *suffix], budget)
        reply = response_text(items)
        replies[phase] = reply == first + " " + second
        print(
            json.dumps(
                {
                    "phase": phase + "_recall",
                    "exact": replies[phase],
                    "first_code_recalled": first in reply,
                    "second_code_recalled": second in reply,
                }
            ),
            flush=True,
        )

    outcome = {"phase": "overall", "mode": mode, "exact_recall": replies}
    removed = mismatch = unreported = False
    if mode == "reasoning-suffix":
        states = [diagnostics[p]["state"] for p in ("control", "swap")]
        removed = any(diagnostics[p]["reasoning_removed"] for p in ("control", "swap"))
        mismatch = any(diagnostics[p]["prefix_mismatch"] for p in ("control", "swap"))
        unreported = any(state in {"missing", "null", "invalid"} for state in states)
        outcome.update(
            reasoning_input_status="removed" if removed else "unreported" if unreported else "no_removal_reported",
            prefix_mismatch=mismatch,
        )
    print(json.dumps(outcome), flush=True)

    if not all(replies.values()):
        raise ValueError("control and swap must both recall the exact synthetic codes")
    if mode == "reasoning-suffix":
        if removed or mismatch:
            raise ValueError("exact recall succeeded, but the provider reported reasoning removal")
        if unreported:
            raise ValueError("exact recall succeeded, but reasoning transformation status was unreported")
    if budget.count != MAX_REQUESTS:
        raise RuntimeError(f"expected exactly {MAX_REQUESTS} requests, sent {budget.count}")
    print(
        json.dumps(
            {
                "requests": budget.count,
                "model": MODEL,
                "mode": mode,
                "elapsed_seconds": round(time.monotonic() - started, 2),
            }
        ),
        flush=True,
    )


if __name__ == "__main__":
    main()
