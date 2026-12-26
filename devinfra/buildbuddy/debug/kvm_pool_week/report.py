"""Summarize KVM worker capacity and replay shared versus fixed split fleets."""

import argparse
import heapq
import json
from collections import Counter, defaultdict
from collections.abc import Iterable
from dataclasses import dataclass
from datetime import UTC, datetime
from itertools import groupby
from math import ceil
from pathlib import Path

from collect import SUITES


@dataclass(frozen=True)
class Action:
    execution_id: str
    suite: str
    queued: float
    started: float
    completed: float
    process_seconds: float | None

    @property
    def duration(self) -> float:
        return self.completed - self.started


def stamp(value: str) -> float:
    return datetime.fromisoformat(value).timestamp()


def actions(rows: list[dict], start: float, end: float) -> list[Action]:
    by_id = {}
    for row in rows:
        execution = row["execution"]
        metadata = execution.get("executedActionMetadata", {})
        keys = "queuedTimestamp", "workerStartTimestamp", "workerCompletedTimestamp"
        if any(not metadata.get(key) for key in keys):
            continue
        queued, started, completed = (stamp(metadata[key]) for key in keys)
        if not (start <= queued < end and queued <= started < completed):
            continue
        process_start = metadata.get("executionStartTimestamp")
        process_end = metadata.get("executionCompletedTimestamp")
        process_seconds = None
        if process_start and process_end:
            a, b = stamp(process_start), stamp(process_end)
            if started <= a < b <= completed:
                process_seconds = b - a
        execution_id = execution["executionId"]
        action = Action(
            execution_id, SUITES.get(execution.get("targetLabel"), "other"), queued, started, completed, process_seconds
        )
        if execution_id in by_id and by_id[execution_id] != action:
            raise ValueError(f"conflicting SearchExecution rows for {execution_id}")
        by_id[execution_id] = action
    return sorted(by_id.values(), key=lambda action: (action.queued, action.execution_id))


def distribution(values: Iterable[float]) -> dict:
    ordered = sorted(values)
    if not ordered:
        return {"n": 0}
    return {
        "n": len(ordered),
        **{f"p{p}": round(ordered[ceil(len(ordered) * p / 100) - 1], 2) for p in (50, 90, 95, 99)},
        "hours": round(sum(ordered) / 3600, 2),
    }


def runner_observation(execution_id: str, runners: dict, fixtures: dict) -> tuple[str, str]:
    number = int((runners.get(execution_id) or {}).get("taskNumber", 0))
    receipt = (fixtures.get(execution_id) or {}).get("runner_reused")
    if number > 0:
        return ("reused" if number > 1 else "first", "executor")
    if receipt is not None:
        return ("reused" if receipt else "first", "receipt")
    return "unknown", "missing"


def reuse_report(work: list[Action], runners: dict, fixtures: dict) -> dict:
    result = {}
    for suite in (*SUITES.values(), "other"):
        selected = [action for action in work if action.suite == suite]
        groups: dict[str, list[Action]] = {"first": [], "reused": [], "unknown": []}
        provenance = Counter()
        daily: dict[str, Counter] = defaultdict(Counter)
        for action in selected:
            execution_id = action.execution_id
            runner, source = runner_observation(execution_id, runners, fixtures)
            groups[runner].append(action)
            provenance[f"{source}_{runner}"] += 1
            daily[datetime.fromtimestamp(action.queued, UTC).date().isoformat()][runner] += 1
            receipt = (fixtures.get(execution_id) or {}).get("runner_reused")
            if source == "executor" and receipt is not None:
                provenance["receipt_agrees" if receipt == (runner == "reused") else "receipt_disagrees"] += 1
        result[suite] = {
            "runner_provenance": provenance,
            "daily_runner_counts_utc": daily,
            "observed_queue_s": distribution(action.started - action.queued for action in selected),
            "observed_worker_s": distribution(action.duration for action in selected),
            "by_runner": {
                group: {
                    "queue_s": distribution(action.started - action.queued for action in items),
                    "worker_s": distribution(action.duration for action in items),
                    "test_process_s": distribution(
                        action.process_seconds for action in items if action.process_seconds is not None
                    ),
                    "fixture_counts": Counter(
                        (fixtures.get(action.execution_id) or {}).get("outcome") or "unknown" for action in items
                    ),
                    "fixture_reasons": Counter(
                        fixtures[action.execution_id]["reason"]
                        for action in items
                        if (fixtures.get(action.execution_id) or {}).get("reason") is not None
                    ),
                }
                for group, items in groups.items()
            },
        }
    return result


def capacity_report(raw: dict, start: float, end: float, step: int) -> dict:
    samples = {key: {tick: int(float(count)) for tick, count in values} for key, values in raw.items()}
    totals = Counter()
    tick = start
    while tick < end:
        width = min(step, end - tick)
        desired = samples["desired"].get(tick)
        registered = samples["registered"].get(tick)
        busy = samples["busy"].get(tick)
        if desired is not None:
            totals["desired_sample_seconds"] += width
            totals["desired_vm_seconds"] += width * desired
        if registered is not None:
            totals["registered_sample_seconds"] += width
            totals["registered_vm_seconds"] += width * registered
        if desired is not None and registered is not None:
            totals["aligned_sample_seconds"] += width
            totals["aligned_desired_vm_seconds"] += width * desired
            totals["aligned_registered_vm_seconds"] += width * registered
        if registered is not None and busy is not None and samples["busy_coverage"].get(tick) == registered:
            if not 0 <= busy <= registered:
                raise ValueError(f"busy workers outside registration coverage at {tick}: {busy}/{registered}")
            totals["fully_covered_busy_sample_seconds"] += width
            totals["covered_registered_vm_seconds"] += width * registered
            totals["busy_vm_seconds"] += width * busy
            totals["idle_registered_vm_seconds"] += width * (registered - busy)
        tick += step
    return {key.replace("_seconds", "_hours"): round(seconds / 3600, 2) for key, seconds in totals.items()}


type Placement = tuple[Action, float, float]


def place_fifo(work: list[Action], slots: int, service_credit: dict[str, float]) -> list[Placement]:
    available = [-float("inf")] * slots
    placements = []
    for action in work:
        started = max(action.queued, heapq.heappop(available))
        duration = action.duration
        credit = min(service_credit.get(action.execution_id, 0), max(0, duration - 1))
        completed = started + duration - credit
        heapq.heappush(available, completed)
        placements.append((action, started, completed))
    return placements


def stranded_idle(lanes: list[tuple[int, list[Placement]]], start: float, end: float) -> float:
    """Count idle slots in a lane only while the other lane has pending work."""
    events = []
    for lane, (_, placements) in enumerate(lanes):
        for action, started, completed in placements:
            events.extend([(action.queued, lane, 1, 0), (started, lane, -1, 1), (completed, lane, 0, -1)])
    waiting = [0, 0]
    busy = [0, 0]
    last = start
    idle_seconds = 0.0
    for time, changes in groupby(sorted(events), key=lambda event: event[0]):
        elapsed = max(0.0, min(time, end) - last)
        idle_seconds += elapsed * sum(slots - busy[i] for i, (slots, _) in enumerate(lanes) if waiting[1 - i] > 0)
        if time >= end:
            break
        for _, lane, wait_delta, busy_delta in changes:
            waiting[lane] += wait_delta
            busy[lane] += busy_delta
        last = time
    return round(idle_seconds / 3600, 2)


def compare(
    work: list[Action], start: float, end: float, slots: int, firecracker_slots: int, service_credit: dict[str, float]
) -> dict:
    if firecracker_slots:
        fc = [action for action in work if action.suite == "firecracker"]
        rest = [action for action in work if action.suite != "firecracker"]
        lanes = [
            (firecracker_slots, place_fifo(fc, firecracker_slots, service_credit)),
            (slots - firecracker_slots, place_fifo(rest, slots - firecracker_slots, service_credit)),
        ]
        stranded = stranded_idle(lanes, start, end)
        placements = [placement for _, lane in lanes for placement in lane]
    else:
        placements = place_fifo(work, slots, {})
        stranded = 0

    summaries = {}
    for suite in ("all", *SUITES.values()):
        selected = [item for item in placements if suite == "all" or item[0].suite == suite]
        summaries[suite] = {
            "queue_s": distribution(started - action.queued for action, started, _ in selected),
            "queued_over_60s": sum(started - action.queued > 60 for action, started, _ in selected),
            "queue_and_worker_s": distribution(completed - action.queued for action, _, completed in selected),
        }
    return {"requested_vm_hours": slots * (end - start) / 3600, "stranded_idle_vm_hours": stranded, "suites": summaries}


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("capture", type=Path, help="output directory from collect.py")
    parser.add_argument(
        "--cold-firecracker-credit",
        type=float,
        default=0,
        help="seconds removed per classified cold action only in split scenarios",
    )
    args = parser.parse_args()
    if args.cold_firecracker_credit < 0:
        parser.error("--cold-firecracker-credit must be nonnegative")

    def read(name: str):
        return json.loads((args.capture / f"{name}.json").read_text())

    window = read("window")
    start, end = stamp(window["start"]), stamp(window["end"])
    rows = read("executions")
    work = actions(rows, start, end)
    runners = read("runners")
    fixtures = read("fixtures") if (args.capture / "fixtures.json").exists() else {}
    credits = {
        action.execution_id: args.cold_firecracker_credit
        for action in work
        if action.suite == "firecracker" and runner_observation(action.execution_id, runners, fixtures)[0] == "first"
    }
    print(
        json.dumps(
            {
                "window": window,
                "search_rows": len(rows),
                "search_ids": len({row["execution"]["executionId"] for row in rows}),
                "valid_arrivals": len(work),
                "capacity": capacity_report(read("capacity"), start, end, window["step"]),
                "reuse": reuse_report(work, runners, fixtures),
                "split_credit_seconds": args.cold_firecracker_credit,
                "replay": {
                    f"{slots}/{firecracker}": compare(work, start, end, slots, firecracker, credits)
                    for slots, firecracker in ((2, 0), (2, 1), (4, 0), (4, 2), (8, 0), *((8, n) for n in range(1, 8)))
                },
            },
            indent=2,
        )
    )


if __name__ == "__main__":
    main()
