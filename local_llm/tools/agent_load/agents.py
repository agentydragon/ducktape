"""Drive an OpenAI-compatible server the way several long-running coding agents do.

Phases, one CSV row per streamed request:
  agents   N agents start together with one shared system prompt. Each turn appends a large tool
           result with fresh content, until the context nears --target.
  steady   the same agents at that context, appending small tool results.
  recover  short unrelated requests one at a time: has decode recovered?
  burst    eight short requests at once: aggregate throughput.
"""

import argparse
import csv
import hashlib
import json
import random
import threading
import time
import urllib.request
from pathlib import Path

SAMPLING = {"temperature": 1.0, "top_p": 0.95, "top_k": 20, "min_p": 0.0}
WORDS = [
    "alpha",
    "bravo",
    "cache",
    "delta",
    "engine",
    "flush",
    "gamma",
    "handler",
    "index",
    "journal",
    "kernel",
    "ledger",
    "mutex",
    "node",
    "offset",
    "parser",
    "queue",
    "replica",
    "shard",
    "token",
    "upload",
    "vector",
    "worker",
    "yield",
    "zone",
]
FIELDS = [
    "config",
    "phase",
    "who",
    "turn",
    "start_s",
    "prompt_tokens",
    "cached_tokens",
    "completion_tokens",
    "ttft_s",
    "decode_tok_s",
    "wall_s",
    "error",
]


def system_prompt() -> str:
    rng = random.Random("system")
    rules = [
        f"Rule {i}: when handling {rng.choice(WORDS)} events, prefer {rng.choice(WORDS)} over {rng.choice(WORDS)}."
        for i in range(400)
    ]
    return "You are a careful coding agent working in a large repository.\n" + "\n".join(rules)


def tool_result(agent: int, turn: int, target_tokens: int) -> str:
    # About 34 Qwen tokens a line, measured; every line is unique to the agent and turn.
    rng = random.Random(f"{agent}-{turn}")
    lines = []
    for i in range(target_tokens // 34):
        digest = hashlib.sha256(f"{agent}-{turn}-{i}".encode()).hexdigest()[:14]
        lines.append(
            f"{i:06d} {rng.choice(WORDS)}.{rng.choice(WORDS)} status={rng.randint(200, 504)} "
            f"latency_ms={rng.randint(1, 9000)} id={digest}"
        )
    return "\n".join(lines)


def stream(url: str, model: str, messages: list[dict], max_tokens: int) -> dict:
    body = {
        "model": model,
        "messages": messages,
        "max_tokens": max_tokens,
        "stream": True,
        "stream_options": {"include_usage": True},
        "reasoning_effort": "high",
        **SAMPLING,
    }
    request = urllib.request.Request(
        f"{url}/v1/chat/completions", data=json.dumps(body).encode(), headers={"Content-Type": "application/json"}
    )
    start = time.monotonic()
    first = last = None
    text: list[str] = []
    usage: dict = {}
    with urllib.request.urlopen(request, timeout=3600) as response:
        for raw in response:
            line = raw.decode().strip()
            if not line.startswith("data: ") or line == "data: [DONE]":
                continue
            chunk = json.loads(line.removeprefix("data: "))
            usage = chunk.get("usage") or usage
            for choice in chunk.get("choices", []):
                delta = choice.get("delta", {})
                if delta.get("content") or delta.get("reasoning_content") or delta.get("reasoning"):
                    last = time.monotonic()
                    first = first or last
                    text.append(delta.get("content") or "")
    out = usage.get("completion_tokens") or 0
    decoding = last - first if first and last else 0
    return {
        "prompt_tokens": usage.get("prompt_tokens"),
        "cached_tokens": (usage.get("prompt_tokens_details") or {}).get("cached_tokens"),
        "completion_tokens": out,
        "ttft_s": round(first - start, 3) if first else None,
        # Wall-clock rate after the first delta, so stalls behind other requests count.
        "decode_tok_s": round((out - 1) / decoding, 1) if decoding > 0 and out > 1 else None,
        "wall_s": round(time.monotonic() - start, 3),
        "reply": "".join(text),
    }


class Recorder:
    def __init__(self, path: Path, label: str):
        self.label = label
        self.lock = threading.Lock()
        self.t0 = time.monotonic()
        new = not path.exists() or path.stat().st_size == 0
        self.file = path.open("a", newline="")
        self.writer = csv.DictWriter(self.file, fieldnames=FIELDS)
        if new:
            self.writer.writeheader()

    def row(self, phase: str, who: str, turn: int, start: float, result: dict | None, error: str = "") -> None:
        r = result or {}
        measured = {k: r[k] for k in FIELDS if k in r}
        with self.lock:
            self.writer.writerow(
                {
                    "config": self.label,
                    "phase": phase,
                    "who": who,
                    "turn": turn,
                    "start_s": round(start - self.t0, 1),
                    "error": error,
                    **measured,
                }
            )
            self.file.flush()
            print(
                self.label,
                phase,
                who,
                turn,
                {k: r.get(k) for k in ("prompt_tokens", "ttft_s", "decode_tok_s")},
                error,
                flush=True,
            )


def run_agent(args: argparse.Namespace, rec: Recorder, agent: int) -> None:
    messages = [{"role": "system", "content": system_prompt()}]
    ramp = args.target // args.turn_tokens
    plan = [("agents", args.turn_tokens)] * ramp + [("steady", args.steady_tokens)] * args.steady_turns
    for turn, (phase, size) in enumerate(plan, start=1):
        messages.append(
            {
                "role": "user",
                "content": (
                    f"Tool output from `inspect --batch {agent}-{turn}`:\n{tool_result(agent, turn, size)}\n\n"
                    "Which ids have the highest latency_ms with status 503? Answer briefly, then propose the next command."
                ),
            }
        )
        start = time.monotonic()
        try:
            result = stream(args.url, args.model, messages, args.max_tokens)
        except (OSError, ValueError) as e:  # HTTP and socket errors, malformed stream: this agent stops.
            rec.row(phase, f"agent{agent}", turn, start, None, repr(e)[:200])
            return
        rec.row(phase, f"agent{agent}", turn, start, result)
        messages.append({"role": "assistant", "content": result["reply"] or "(no answer)"})


def short_request(args: argparse.Namespace, rec: Recorder, phase: str, i: int) -> None:
    messages = [
        {
            "role": "user",
            "content": (
                f"Task {i}-{phase}: write a Python function that merges k sorted files named data_{i}_*.txt "
                "line by line with heapq. Keep it short."
            ),
        }
    ]
    start = time.monotonic()
    try:
        rec.row(phase, f"req{i}", 0, start, stream(args.url, args.model, messages, 768))
    except (OSError, ValueError) as e:
        rec.row(phase, f"req{i}", 0, start, None, repr(e)[:200])


def run_together(threads: list[threading.Thread], stagger_s: float = 0.0) -> None:
    for t in threads:
        t.start()
        time.sleep(stagger_s)
    for t in threads:
        t.join()


def main() -> None:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--url", default="http://127.0.0.1:18080")
    p.add_argument("--model", default="qwen4-35b-a3b-nvfp4-1m")
    p.add_argument("--label", required=True)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--agents", type=int, default=2)
    p.add_argument("--target", type=int, default=900_000, help="ramp until about this many context tokens")
    p.add_argument("--turn-tokens", type=int, default=105_000)
    p.add_argument("--max-tokens", type=int, default=1500)
    p.add_argument("--steady-turns", type=int, default=5)
    p.add_argument("--steady-tokens", type=int, default=2000)
    p.add_argument("--phases", default="agents,recover,burst")
    args = p.parse_args()
    rec = Recorder(args.out, args.label)
    phases = set(args.phases.split(","))
    if "agents" in phases:
        run_together([threading.Thread(target=run_agent, args=(args, rec, a)) for a in range(args.agents)], 2)
    if "recover" in phases:
        time.sleep(20)
        for i in range(3):
            short_request(args, rec, "recover", i)
    if "burst" in phases:
        run_together([threading.Thread(target=short_request, args=(args, rec, "burst", i)) for i in range(8)])


if __name__ == "__main__":
    main()
