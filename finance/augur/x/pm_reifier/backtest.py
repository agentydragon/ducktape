"""Calibration backtest of the LLM kernel on resolved history (augur/x, throwaway).

Anchor at a known-cutoff model's cutoff (glm-4.5 self-reports ~2024-06; leakage-probed: it does not
know the 2024-2026 OpenAI rounds or end-2025 BTC). Teacher-force a one-step walk over the resolved
window, feeding the model REAL history each step (so steps are independent and run in parallel), and
score the realized next value as a weighted PIT within the kernel's N options. Outputs per-series PIT
histograms (flat = calibrated; U = overconfident/thin-tailed) and JSD-to-uniform over time.

Run: PYTHONPATH=. python3 finance/augur/x/pm_reifier/backtest.py   (writes results/backtest.json)
Plot: uv run --no-project --python 3.12 --with matplotlib --with scipy python finance/augur/x/pm_reifier/plot_backtest.py
"""

from __future__ import annotations

import json
from concurrent.futures import ThreadPoolExecutor

import kernel
from calibration import jsd_to_uniform
from run_spike import CODING, RESULTS, quota

from finance.augur.x.pm_reifier.evidence_series import T0, monthly_levels_by_wire, one_step_windows

MODEL = "glm-4.5"  # self-reported cutoff ~2024-06 (leakage-probed clean for 2024-2026)
ENDPOINT = CODING
N_OPTIONS = 24  # weighted joint options requested per step
TEMP = 1.0
CONCURRENCY = 4
NORMALIZE = {"inflation", "home_value:sf_ca", "rent:sf_ca"}  # rebased to 100 at T0; sp500/BTC kept as levels


def build_series() -> dict[str, dict[str, float]]:
    """wire -> {YYYY-MM: value}; index series rebased to 100 at T0, sp500/BTC kept as levels."""
    out: dict[str, dict[str, float]] = {}
    for wire, series in monthly_levels_by_wire().items():
        if wire in NORMALIZE:
            base = series[T0]  # must exist; raises otherwise (T0 predates all our series)
            out[wire] = {m: v / base * 100.0 for m, v in series.items()}
        else:
            out[wire] = dict(series)
    return out


def step(args: tuple[str, list[tuple[str, dict[str, float]]], dict[str, float]]) -> dict:
    """One teacher-forced step: history -> kernel options -> realized PITs. args = (next_label, history, realized)."""
    next_label, history, realized = args
    options, usage = kernel.sample_step(ENDPOINT, MODEL, history, next_label, N_OPTIONS, TEMP, f"bt_{next_label}")
    pits = {}
    if len(options) >= 8:
        for s in kernel.SERIES:
            if s in realized:
                p = kernel.pit(options, realized[s], s)
                if p is not None:
                    pits[s] = p
    return {"month": next_label, "n_options": len(options), "pits": pits, "tokens": usage.get("total_tokens", 0)}


def main() -> None:
    RESULTS.mkdir(exist_ok=True)
    q0 = quota()
    print(f"quota before: weekly={q0.get('weekly_7d_pct')}%  model={MODEL} anchor={T0}")
    vals = build_series()
    tasks = []
    for target, months in one_step_windows(vals):
        history = [(m, {s: vals[s][m] for s in kernel.SERIES}) for m in months]
        realized = {s: vals[s][target] for s in kernel.SERIES}
        tasks.append((target, history, realized))
    print(f"window {tasks[0][0]}..{tasks[-1][0]}  ({len(tasks)} steps)")

    with ThreadPoolExecutor(max_workers=CONCURRENCY) as ex:
        steps = list(ex.map(step, tasks))

    by_series: dict[str, list[float]] = {s: [] for s in kernel.SERIES}
    for r in steps:
        for s, p in r["pits"].items():
            by_series[s].append(p)
    pooled = [p for ps in by_series.values() for p in ps]
    summary = {
        "model": MODEL,
        "anchor": T0,
        "steps": len(steps),
        "tokens": sum(r["tokens"] for r in steps),
        "jsd_pooled": jsd_to_uniform(pooled),
        "jsd_by_series": {s: jsd_to_uniform(ps) for s, ps in by_series.items()},
        "n_by_series": {s: len(ps) for s, ps in by_series.items()},
        "per_step": steps,
    }
    (RESULTS / "backtest.json").write_text(json.dumps(summary, indent=2) + "\n")
    q1 = quota()
    print(f"\n=== {MODEL} backtest: {len(steps)} steps, {len(pooled)} scored PITs ===")
    print(f"  JSD-to-uniform pooled: {summary['jsd_pooled']:.3f} bits  (0 = calibrated)")
    for s in kernel.SERIES:
        j = summary["jsd_by_series"][s]
        print(
            f"  {s:18} n={len(by_series[s]):3} JSD={j:.3f}"
            if j is not None
            else f"  {s:18} n={len(by_series[s]):3} JSD=NA"
        )
    print(f"  tokens={summary['tokens']}  weekly quota {q0.get('weekly_7d_pct')}% -> {q1.get('weekly_7d_pct')}%")


if __name__ == "__main__":
    main()
