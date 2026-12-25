"""Measure an OpenAI Chat Completions server with synthetic, inert requests."""

import argparse
import contextlib
import json
import random
import time
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

type Record = dict[str, Any]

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
TOOL = {
    "type": "function",
    "function": {
        "name": "lookup",
        "description": "Return the item label by numeric ID.",
        "parameters": {
            "type": "object",
            "properties": {"id": {"type": "integer"}},
            "required": ["id"],
            "additionalProperties": False,
        },
    },
}


def user(text: str) -> Record:
    return {"role": "user", "content": text}


def request(
    args: argparse.Namespace,
    case: str,
    messages: list[Record],
    cap: int,
    port: int | None = None,
    tools: bool = False,
    session: int | None = None,
) -> tuple[Record, Record]:
    start = time.monotonic()
    summary: Record = {"case": case, "port": port, "start": round(time.time(), 3)}
    data: Record = {
        "model": args.model,
        "messages": messages,
        "stream": True,
        "stream_options": {"include_usage": True},
        "max_tokens": cap,
        "temperature": 0.6,
    }
    if args.effort:
        data["reasoning_effort"] = args.effort
    if tools:
        data["tools"] = [TOOL]
    headers = {"Content-Type": "application/json"}
    if args.session_ids and session is not None:
        headers["X-Session-Id"] = f"trial-{args.trial}-{session}"
    if args.host:
        headers["Host"] = args.host
    if args.key_file:
        headers["Authorization"] = "Bearer " + args.key_file.read_text().strip()
    url = args.url if port is None else f"http://127.0.0.1:{port}"
    req = urllib.request.Request(url + "/v1/chat/completions", data=json.dumps(data).encode(), headers=headers)
    first = None
    content = reason = finish = ""
    calls: dict[int, Record] = {}
    usage: Record = {}
    try:
        with urllib.request.urlopen(req, timeout=args.timeout) as response:
            for line in response:
                if not line.startswith(b"data:") or line[5:].strip() == b"[DONE]":
                    continue
                obj = json.loads(line[5:])
                if "error" in obj:
                    raise ValueError(str(obj["error"])[:200])
                usage = obj.get("usage") or usage
                for choice in obj.get("choices", []):
                    d = choice.get("delta") or {}
                    finish = choice.get("finish_reason") or finish
                    content += d.get("content") or ""
                    reason += d.get("reasoning_content") or d.get("reasoning") or ""
                    for call in d.get("tool_calls") or []:
                        out = calls.setdefault(
                            call.get("index", 0),
                            {"type": "function", "id": "", "function": {"name": "", "arguments": ""}},
                        )
                        out["id"] += call.get("id") or ""
                        for field in ("name", "arguments"):
                            out["function"][field] += (call.get("function") or {}).get(field) or ""
                    if first is None and (content or reason or calls):
                        first = time.monotonic()
    except urllib.error.HTTPError as e:
        summary["error"] = f"{e.code} " + e.read(250).decode(errors="replace")
    except (OSError, ValueError, TypeError) as e:
        summary["error"] = str(e)[:220]
    end = time.monotonic()
    prompt = usage.get("prompt_tokens")
    cached = (usage.get("prompt_tokens_details") or {}).get("cached_tokens")
    tokens = usage.get("completion_tokens")
    summary.update(
        prompt=prompt,
        cached=cached,
        out=tokens,
        finish=finish,
        seconds=round(end - start, 3),
        ttft=round(first - start, 3) if first else None,
        tps=round((tokens - 1) / (end - first), 1) if first and tokens and end > first else None,
    )
    msg: Record = {"role": "assistant", "content": content}
    if reason:
        msg["reasoning_content"] = reason
    if calls:
        msg["tool_calls"] = list(calls.values())
    return summary, msg


def emit(summary: Record) -> None:
    print(json.dumps(summary), flush=True)


def lookup(args: argparse.Namespace) -> None:
    history = [user("Use lookup to get the label of item 827. Call the tool once, then reply with just the label.")]
    summary, reply = request(args, "call", history, 1024, tools=True)
    calls = reply.get("tool_calls", [])
    ok = False
    if len(calls) == 1 and calls[0]["id"] and summary["finish"] == "tool_calls":
        fn = calls[0]["function"]
        with contextlib.suppress(ValueError, TypeError):
            ok = fn["name"] == "lookup" and json.loads(fn["arguments"]) == {"id": 827}
    summary["ok"] = ok
    if not ok:
        summary["observed"] = str(calls)[:200] or reply["content"][:120]
    emit(summary)
    if ok:
        history.extend([reply, {"role": "tool", "tool_call_id": calls[0]["id"], "content": '{"label":"Jade-936"}'}])
        summary, reply = request(args, "answer", history, 1024, tools=True)
        summary["ok"] = reply["content"].strip() == "Jade-936" and summary["finish"] == "stop"
        if not summary["ok"]:
            summary["observed"] = reply["content"][:120]
        emit(summary)


def speed(args: argparse.Namespace, n: int) -> None:
    def one(i: int) -> Record:
        prompt = f"Task {args.trial}-{n}-{i}. Implement a Python CSV import library with streaming validation, error collection, deduplication and a CLI. Include comprehensive tests. Provide complete source."
        port = args.ports[i % len(args.ports)] if args.ports else None
        return request(args, f"decode{n}.{i}", [user(prompt)], 512, port)[0]

    with ThreadPoolExecutor(n) as pool:
        start = time.monotonic()
        rows = list(pool.map(one, range(n)))
        wall = time.monotonic() - start
    for row in rows:
        emit(row)
    if n > 1:
        emit(
            {
                "case": f"burst{n}",
                "seconds": round(wall, 3),
                "aggregate": round(sum(r.get("out") or 0 for r in rows) / wall, 1),
            }
        )


def retrieve(args: argparse.Namespace, target: int) -> None:
    count = int(target * 0.94)
    for step in range(3):
        rng = random.Random(target + args.trial)
        words = rng.choices(WORDS, k=count)
        for fraction, key, label in [(0.05, "A", "Amber-719"), (0.5, "B", "Silver-362"), (0.95, "C", "Cedar-158")]:
            words[int(count * fraction)] = f"\nRECORD {key} = {label}\n"
        history = [
            user(
                f"Batch {target}-{args.trial}. Find three RECORD labels in this log.\n"
                + " ".join(words)
                + "\nGive the labels of records A, B and C in order, separated by spaces. No other text."
            )
        ]
        r, msg = request(args, f"read{target}", history, args.read_output)
        if (
            r.get("error")
            and any(w in r["error"].lower() for w in ("context", "too long", "exceed", "tokens"))
            and step < 2
        ):
            emit(r)
            count = int(count * 0.85)
            continue
        r["ok"] = " ".join(msg["content"].split()) == "Amber-719 Silver-362 Cedar-158" and r["finish"] == "stop"
        if not r["ok"]:
            r["observed"] = msg["content"][:120]
        emit(r)
        if r["finish"] == "stop":
            history.extend([msg, user("Which label was at record B? Reply with that label only.")])
            r, msg = request(args, f"append{target}", history, args.append_output)
            r["ok"] = msg["content"].strip() == "Silver-362" and r["finish"] == "stop"
            emit(r)
        break


def sessions(args: argparse.Namespace) -> None:
    """Load independent histories, then resume serially or decode concurrently on the same workers."""
    histories: list[list[Record]] = []
    labels = []
    for i in range(args.sessions):
        rng = random.Random(81 + args.trial + i)
        words = rng.choices(WORDS, k=args.session_words)
        label = f"Amber-{rng.randrange(100, 999)}"
        words[len(words) // 2] = f"\nRECORD K = {label}\n"
        text = (
            f"Independent job {i}. Read the label in this text.\n"
            + " ".join(words)
            + "\nReply with just the label of RECORD K."
        )
        histories.append([user(text)])
        labels.append(label)

    def port(i: int) -> int | None:
        return args.ports[i % len(args.ports)] if args.ports else None

    def load(i: int) -> tuple[int, Record]:
        row, answer = request(args, f"load{i}", histories[i], 384, port(i), session=i)
        row["ok"] = answer["content"].strip() == labels[i]
        emit(row)
        if row["finish"] == "stop":
            histories[i].extend([answer, user("Again, which value was at K? Label only.")])
        return i, row

    with ThreadPoolExecutor(args.sessions) as pool:
        rows = list(pool.map(load, range(args.sessions)))
    time.sleep(2)
    if args.concurrent:
        if any(row["finish"] != "stop" for _, row in rows):
            return
        oldest = min(rows, key=lambda entry: entry[1]["start"] + entry[1]["seconds"])[0]

        def decode(i: int, stage: str) -> Record:
            question = user(
                f"Task {args.trial}-{stage}-{i}. Implement a Python CSV import library with streaming validation, error collection, deduplication and a CLI. Include comprehensive tests. Provide complete source."
            )
            return request(args, f"{stage}{i}", [*histories[i][:-1], question], 256, port(i), session=i)[0]

        def burst(stage: str, indices: list[int]) -> bool:
            with ThreadPoolExecutor(len(indices)) as group:
                start = time.monotonic()
                answers = list(group.map(lambda i: decode(i, stage), indices))
                elapsed = time.monotonic() - start
            for answer in answers:
                emit(answer)
            emit(
                {
                    "case": stage,
                    "seconds": round(elapsed, 3),
                    "aggregate": round(sum(r["out"] or 0 for r in answers) / elapsed, 1),
                }
            )
            return all((r["cached"] or 0) > 0.99 * (r["prompt"] or 0) and r["out"] == 256 for r in answers)

        for rep in range(args.concurrent):
            if not burst(f"batch{rep}.", list(range(args.sessions))):
                return
        reply, msg = request(args, f"replay{oldest}", histories[oldest], 256, port(oldest), session=oldest)
        reply["ok"] = msg["content"].strip() == labels[oldest]
        emit(reply)
        if args.mixed and args.sessions > 1:
            # Replace the oldest job with a fresh prefix. Stagger warm requests into its prefill.
            words = random.Random(9021 + args.trial).choices(WORDS, k=args.session_words)
            words[len(words) // 2] = "\nRECORD K = Teal-273\n"
            job = user(
                "Independent replacement job. Read the label in this text.\n"
                + " ".join(words)
                + "\nReply with just the label of RECORD K."
            )
            with ThreadPoolExecutor(1) as background:
                cold = background.submit(request, args, "cold", [job], 384, port(oldest), session=args.sessions)
                time.sleep(1)
                burst("mixed.", [i for i in range(args.sessions) if i != oldest])
                reply, msg = cold.result()
                reply["ok"] = msg["content"].strip() == "Teal-273"
                emit(reply)
        return
    for i, row in sorted(rows, key=lambda entry: -entry[1]["seconds"]):
        if len(histories[i]) == 1:
            continue
        reply, msg = request(args, f"resume{i}", histories[i], 256, port(i), session=i)
        reply["ok"] = msg["content"].strip() == labels[i]
        emit(reply)
        # One miss can evict the next prefix. Stop before triggering a chain of full reads.
        if (reply.get("cached") or 0) < (row.get("prompt") or 0) * 0.99:
            break


def turns(args: argparse.Namespace, n: int) -> None:
    """Append three logs to the same conversation, retaining the server replies."""
    rng = random.Random(n)
    history: list[Record] = []
    count = round(n / 1.04) if args.muse_words else n
    for i, size in enumerate([count, 2048, 8192, 16384]):
        filler = rng.choices(WORDS, k=size)
        label = f"Violet-{rng.randrange(100, 1000)}"
        filler[size // 2] = f"\nFINAL LABEL = {label}\n"
        history.append(
            user(
                f"Log {n}-{i}.\n"
                + " ".join(filler)
                + "\nReturn just the FINAL LABEL value in this latest log. No other text."
            )
        )
        row, msg = request(args, f"{n}.{i}", history, 2048)
        row["words"] = size
        row["ok"] = msg["content"].strip() == label and row.get("finish") == "stop"
        emit(row)
        if row.get("error") or row["finish"] != "stop" or (i and (row["cached"] or 0) < n * 0.95):
            return
        history.append(msg)


def chain(args: argparse.Namespace) -> None:
    """Require a second lookup whose argument comes from the first tool result."""
    history = [
        user(
            "Call lookup with id 827. Use its next field as the id for a second lookup. Reply only with the second label."
        )
    ]
    for idx, expected in enumerate([827, 316, None]):
        row, msg = request(args, f"chain{idx}", history, 2048, tools=True)
        calls = msg.get("tool_calls", [])
        if expected is None:
            row["ok"] = msg["content"].strip() == "Olive-833" and row["finish"] == "stop"
        else:
            try:
                row["ok"] = (
                    row["finish"] == "tool_calls"
                    and len(calls) == 1
                    and bool(calls[0]["id"])
                    and calls[0]["function"]["name"] == "lookup"
                    and json.loads(calls[0]["function"]["arguments"]) == {"id": expected}
                )
            except ValueError, KeyError, TypeError:
                row["ok"] = False
        emit(row)
        if not row["ok"] or expected is None:
            break
        history.extend(
            [
                msg,
                {
                    "role": "tool",
                    "tool_call_id": calls[0]["id"],
                    "content": json.dumps({"label": "Blue-243", "next": 316} if not idx else {"label": "Olive-833"}),
                },
            ]
        )


def main() -> None:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--url", default="http://127.0.0.1:18080")
    p.add_argument("--host")
    p.add_argument("--key-file", type=Path)
    p.add_argument("--model", default="trial")
    p.add_argument("--effort", default="high")
    p.add_argument("--ports", type=int, nargs="+")
    p.add_argument("--trial", type=int, default=1)
    p.add_argument("--timeout", type=int, default=300)
    p.add_argument("--tools", action="store_true")
    p.add_argument("--speed", type=int, nargs="+", default=[])
    p.add_argument("--read", type=int, nargs="+", default=[])
    p.add_argument("--read-output", type=int, default=1024)
    p.add_argument("--append-output", type=int, default=512)
    p.add_argument("--sessions", type=int, default=0, help="Concurrent independent contexts, followed by cache checks")
    p.add_argument("--concurrent", type=int, default=0, help="Number of parallel 256-token bursts on warm histories")
    p.add_argument("--session-ids", action="store_true", help="Send a distinct, stable X-Session-Id per history")
    p.add_argument("--mixed", action="store_true", help="Follow bursts with one cold prefill and N-1 warm requests")
    p.add_argument("--session-words", type=int, default=1_000_000)
    p.add_argument("--chain", action="store_true", help="Check a dependent pair of tool calls")
    p.add_argument("--turns", type=int, nargs="+", default=[], help="Initial log sizes before 2K, 8K and 16K additions")
    p.add_argument("--muse-words", action="store_true", help="Scale the initial word count for Muse tokenization")
    args = p.parse_args()
    if args.key_file and (args.ports or not args.url.startswith("https://")):
        p.error("Send credentials only to a single HTTPS endpoint")
    if args.chain:
        chain(args)
    for size in args.turns:
        turns(args, size)
    if args.tools:
        lookup(args)
    for parallel in args.speed:
        speed(args, parallel)
    if args.sessions:
        sessions(args)
    for depth in args.read:
        retrieve(args, depth)


if __name__ == "__main__":
    main()
