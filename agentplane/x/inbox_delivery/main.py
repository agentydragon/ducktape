"""Print the timing comparison, or emit synthetic worker tasks as JSON lines."""

import argparse
import json
import math
from bisect import bisect_right
from dataclasses import asdict, replace

from agentplane.x.inbox_delivery.simulation import Config, Policy, replay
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


def corrections(arrivals: list[int], config: Config) -> list[int]:
    """Inject one indistinguishable entry per run, measuring until it is first read."""
    delays = []
    for at in range(0, arrivals[-1] + 1, 100):
        index = bisect_right(arrivals, at)
        run = replay([*arrivals[:index], at, *arrivals[index:]], config)
        delays.append(run.reads[index] - at)
    return sorted(delays)


def report() -> None:
    print("scenario policy gap prompts empty first_send_ms correction_read_p95_ms worst_ms")
    for scenario, arrivals, base in [
        ("fast", STORM, Config(Policy.COOLDOWN)),
        ("slow", STORM, Config(Policy.COOLDOWN, turn=8000, read_after=2000, ack_after=3000)),
        ("tool", STORM, Config(Policy.COOLDOWN, busy_until=30000)),
        ("ci", CI, Config(Policy.COOLDOWN)),
    ]:
        for policy, gap in [*((p, 5000) for p in Policy), (Policy.COOLDOWN, 10000)]:
            config = replace(base, policy=policy, gap=gap)
            run = replay(arrivals, config)
            delays = corrections(arrivals, config)
            print(
                scenario,
                policy,
                gap if policy not in (Policy.DEBOUNCE, Policy.ACK) else "-",
                len(run.prompts),
                run.empty_reads,
                run.prompts[0].sent,
                delays[math.ceil(len(delays) * 0.95) - 1],
                delays[-1],
            )


def respond(snapshot: Snapshot) -> Decision:
    print(json.dumps(asdict(snapshot)), flush=True)
    response = json.loads(input())
    return Decision(**response)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--worker", choices=["before", "after"], help="Replay the correction over JSON lines on stdin/stdout"
    )
    parser.add_argument("--busy-ms", type=int, default=0, help="Worker initially unavailable for this long")
    args = parser.parse_args()
    if args.worker:
        score = evaluate(args.busy_ms, -1 if args.worker == "before" else 1, respond)
        print(json.dumps(asdict(score)))
    else:
        report()


if __name__ == "__main__":
    main()
