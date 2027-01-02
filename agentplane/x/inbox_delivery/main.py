"""Print the timing comparison, or emit synthetic worker tasks as JSON lines."""

import argparse
import json
import math
import sys
from bisect import bisect_right
from collections.abc import Iterable, Iterator
from dataclasses import asdict, replace
from itertools import accumulate

from agentplane.x.inbox_delivery.simulation import Config, Policy, replay
from agentplane.x.inbox_delivery.traffic import PROFILES, generate
from agentplane.x.inbox_delivery.worker import Decision, Snapshot, evaluate

# Rounded relative mailbox arrival times from a single public CI run. No event contents.
CI = [
    0,
    3700,
    6000,
    6500,
    6900,
    6900,
    6900,
    7500,
    15300,
    16900,
    16900,
    17100,
    37700,
    71800,
    71800,
    87400,
    90000,
    97100,
    115300,
    121600,
    129400,
    153700,
    195400,
    196800,
    218900,
]
STORM = [2050 * i for i in range(30)]
FAST = Config(Policy.COOLDOWN)
SLOW = replace(FAST, turn=8000, read_after=2000, ack_after=3000)


def variants(base: Config) -> Iterator[Config]:
    for policy in Policy:
        yield replace(base, policy=policy)
        if policy == Policy.DEBOUNCE:
            yield replace(base, policy=policy, quiet=5000)
    yield replace(base, policy=Policy.COOLDOWN, gap=10000)


def read_traces(lines: Iterable[str]) -> list[list[int]]:
    traces = []
    for line in lines:
        arrivals = json.loads(line)
        if not isinstance(arrivals, list) or any(type(t) is not int for t in arrivals):
            raise ValueError("Expected an array of integer milliseconds per mailbox")
        if arrivals:
            traces.append(arrivals)
    if not traces:
        raise ValueError("No mailbox entries")
    return traces


def read_export(raw: str) -> list[list[int]]:
    """Parse the single unaligned psql row from arrival_gaps.sql."""
    count, entries, data = raw.split("|", 2)
    if int(count) == 0:
        raise ValueError("No mailbox entries")
    gaps = json.loads(data)
    if len(gaps) != int(count) or sum(map(len, gaps)) != int(entries):
        raise ValueError("Incomplete gap export")
    return sorted((list(accumulate(row)) for row in gaps), key=len, reverse=True)


def print_row(scenario: str, config: Config, prompts: int, empty: int, delays: list[int], *extra: int) -> None:
    debounce = config.policy in (Policy.DEBOUNCE, Policy.ACK, Policy.BURST)
    gap = config.gap if config.policy not in (Policy.DEBOUNCE, Policy.ACK) else "-"
    delays.sort()
    print(
        scenario,
        config.policy,
        config.quiet if debounce else "-",
        config.max_wait if debounce else "-",
        gap,
        prompts,
        empty,
        *extra,
        delays[math.ceil(len(delays) * 0.95) - 1],
        delays[-1],
    )


def report_traces(traces: list[list[int]]) -> None:
    print("mailboxes", len(traces), "entries", sum(map(len, traces)))
    print("worker policy quiet_ms cap_ms gap_ms prompts empty fewer tied more entry_read_p95_ms worst_ms")
    for worker, base in [("fast", FAST), ("slow", SLOW)]:
        baseline = [len(replay(t, replace(base, policy=Policy.DEBOUNCE)).prompts) for t in traces]
        for config in variants(base):
            prompts = empty = 0
            delays: list[int] = []
            fewer = more = 0
            for arrivals, original in zip(traces, baseline, strict=True):
                run = replay(arrivals, config)
                fewer += len(run.prompts) < original
                more += len(run.prompts) > original
                prompts += len(run.prompts)
                empty += run.empty_reads
                delays.extend(r - t for r, t in zip(run.reads, arrivals, strict=True))
            print_row(worker, config, prompts, empty, delays, fewer, len(traces) - fewer - more, more)


def corrections(arrivals: list[int], config: Config) -> list[int]:
    """Inject one indistinguishable entry per run, measuring until it is first read."""
    delays = []
    for at in range(0, arrivals[-1] + 1, 100):
        index = bisect_right(arrivals, at)
        run = replay([*arrivals[:index], at, *arrivals[index:]], config)
        delays.append(run.reads[index] - at)
    return delays


def report() -> None:
    print("scenario policy quiet_ms cap_ms gap_ms prompts empty first_send_ms correction_read_p95_ms worst_ms")
    for scenario, arrivals, base in [
        ("fast", STORM, FAST),
        ("slow", STORM, SLOW),
        ("tool", STORM, replace(FAST, busy_until=30000)),
        ("ci", CI, FAST),
    ]:
        for config in variants(base):
            run = replay(arrivals, config)
            delays = corrections(arrivals, config)
            print_row(scenario, config, len(run.prompts), run.empty_reads, delays, run.prompts[0].sent)


def respond(snapshot: Snapshot) -> Decision:
    print(json.dumps(asdict(snapshot)), flush=True)
    response = json.loads(input())
    return Decision(**response)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--gap-export", action="store_true", help="Read arrival_gaps.sql output from stdin")
    mode.add_argument("--generate", choices=PROFILES, help="Emit a synthetic mailbox as one --traces input line")
    parser.add_argument("--entries", type=int, default=2000, help="Entries per generated mailbox")
    parser.add_argument("--seed", type=int, default=0, help="Random seed for --generate")
    mode.add_argument(
        "--traces", action="store_true", help="Replay one JSON array of arrival times (ms) per stdin line"
    )
    mode.add_argument(
        "--worker", choices=["before", "after"], help="Replay the correction over JSON lines on stdin/stdout"
    )
    parser.add_argument("--busy-ms", type=int, default=0, help="Worker initially unavailable for this long")
    args = parser.parse_args()
    if args.generate:
        if args.entries < 1:
            parser.error("--entries must be positive")
        print(json.dumps(generate(PROFILES[args.generate], args.entries, args.seed)))
    elif args.gap_export:
        traces = read_export(sys.stdin.read())
        report_traces(traces)
        if len(traces) > 1:
            print("Without the busiest mailbox:")
            report_traces(traces[1:])
    elif args.traces:
        report_traces(read_traces(sys.stdin))
    elif args.worker:
        score = evaluate(args.busy_ms, -1 if args.worker == "before" else 1, respond)
        print(json.dumps(asdict(score)))
    else:
        report()


if __name__ == "__main__":
    main()
