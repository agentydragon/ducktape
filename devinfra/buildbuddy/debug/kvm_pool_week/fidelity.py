"""Compare worker reservations and candidate targets to observed execution intervals."""

import argparse
import json
import subprocess
from bisect import bisect_right
from collections import Counter
from pathlib import Path

from collect import NAMESPACE, WORKER, fetch_metric, write_json
from report import actions, stamp


def queries() -> dict[str, str]:
    def spec(kind: str) -> dict:
        command = ["kubectl", "-n", NAMESPACE, "get", kind, WORKER, "-o", "json"]
        return json.loads(subprocess.check_output(command, timeout=30))["spec"]

    rules = {
        rule["record"]: rule["expr"]
        for group in spec("prometheusrule")["groups"]
        for rule in group["rules"]
        if "record" in rule
    }
    (trigger,) = (t for t in spec("scaledobject")["triggers"] if t["type"] == "prometheus")
    single = rules["buildbuddy_kvm:shadow_target_workers"]
    pair = rules.get("buildbuddy_kvm:shadow_pair_target_workers")
    if pair is None:
        # Evaluate the same gate before a pair rule has been installed.
        term = " + (sum((buildbuddy_kvm_worker:fits_vm_suite "
        if single.count(term) != 1:
            raise ValueError("check the shadow scale-up expression before modeling the pair rule")
        pair = single.replace(term, term.replace(" + ", " + 2 * "))
    return {"keda": trigger["metadata"]["query"], "single": single, "pair": pair}


def compare(directory: Path, window: dict, targets: dict, lag: int) -> dict:
    work = actions(
        json.loads((directory / "executions.json").read_text()), stamp(window["start"]), stamp(window["end"])
    )
    queued = sorted(a.queued for a in work)
    started = sorted(a.started for a in work)
    completed = sorted(a.completed for a in work)
    data = json.loads((directory / "capacity.json").read_text()) | targets
    series = {name: {t: int(v) for t, v in rows} for name, rows in data.items()}
    ticks = set.intersection(*(set(series[name]) for name in (*targets, "desired")))
    queue = Counter()
    matched = Counter()
    scores = {name: Counter() for name in targets}
    different = Counter()

    def bounded(n: int) -> int:
        return max(2, min(8, n))

    for t in ticks:
        single, pair = series["single"][t], series["pair"][t]
        if pair - single not in (0, 1):
            raise ValueError(
                f"at {t} the paired target {pair} differs from the single target {single} by more than its policy allows. "
                "Collect fresh target samples together before comparing these expressions."
            )
        instant = t - lag
        waiting = bisect_right(queued, instant) - bisect_right(started, instant)
        busy = bisect_right(started, instant) - bisect_right(completed, instant)
        desired = series["desired"][t]
        if t in series["reservations"]:
            local = series["reservations"][t]
            observation = {
                "samples": 1,
                "positive": int(local > 0),
                "waiting": int(waiting > 0),
                "both": int(local > 0 and waiting > 0),
                "local_only_with_60s_margin": int(
                    local > 0 and bisect_right(queued, instant + 60) == bisect_right(started, instant - 60)
                ),
            }
            queue.update(observation)
            if busy == series["busy"].get(t) and series["busy_coverage"].get(t) == desired:
                matched.update(observation)
        reference = bounded(waiting + busy)
        for name, score in scores.items():
            target = bounded(series[name][t])
            score.update(
                {
                    "excess_slots": max(0, target - reference),
                    "missing_slots": max(0, reference - target),
                    "need_growth": int(reference > desired),
                    "detected_growth": int(reference > desired and target > desired),
                }
            )
        if single != pair:
            different.update({"samples": 1, "waiting": int(waiting > 0), "need_growth": int(reference > desired)})
    return {
        "executions": len(work),
        "samples": len(ticks),
        "queue": queue,
        "busy_agrees": matched,
        "targets": scores,
        "shadows_differ": different,
    }


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    args = parser.parse_args()
    window = json.loads((args.directory / "window.json").read_text())
    path = args.directory / "targets.json"
    if not path.exists():
        expressions = queries()
        sampled = {name: fetch_metric(query, **window) for name, query in expressions.items()}
        write_json(path, {"expressions": expressions, "sampled": sampled})
    targets = json.loads(path.read_text())["sampled"]
    print(json.dumps({lag: compare(args.directory, window, targets, lag) for lag in (0, 30, 60)}, indent=2))


if __name__ == "__main__":
    main()
