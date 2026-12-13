"""Plot + statistically test the kernel calibration backtest.

Reads results/backtest.json (from backtest.py). Per-series PIT histograms, JSD-to-uniform over time,
and a stats panel with formal calibration tests:
  - KS and chi-square goodness-of-fit of the pooled PIT against Uniform[0,1] (p-values; assume i.i.d.).
  - n_eff from the monthly-PIT lag-1 autocorrelation (the i.i.d. p-values are anti-conservative; the
    block-bootstrap intervals below are the serial-dependence-robust ones).
  - Moving-block bootstrap (block = 4 months, preserving within-month cross-series and adjacent-month
    correlation) 95% CIs for mean PIT (H0 = 0.5, calibrated median) and tail-escape rate
    (H0 = 0.20, calibrated tail mass) — the robust "is it miscalibrated?" verdict.

Run in the uv env:
  uv run --no-project --python 3.12 --with matplotlib --with scipy python finance/augur/x/pm_reifier/plot_backtest.py
"""

from __future__ import annotations

import json
import pathlib
import random

import matplotlib
import matplotlib.pyplot as plt
import numpy as np
from calibration import BINS, TAIL_NULL, jsd_to_uniform
from plot_compare import score
from scipy import stats

matplotlib.use("Agg")

HERE = pathlib.Path(__file__).parent
BT = json.loads((HERE / "results" / "backtest.json").read_text())
WINDOW = 8


def main() -> None:
    random.seed(0)
    steps = sorted(BT["per_step"], key=lambda r: r["month"])
    summary = score(BT)
    by_series = summary["by_series"]
    pooled = summary["pooled"]

    # --- formal tests ---
    ks_d, ks_p = stats.kstest(pooled, "uniform")
    obs = np.histogram(pooled, bins=BINS, range=(0, 1))[0]
    chi2, chi2_p = stats.chisquare(obs, [len(pooled) / BINS] * BINS)
    mean_lo, mean_hi = summary["mean_ci"]
    tail_lo, tail_hi = summary["tail_ci"]
    verdict = summary["verdict"]

    fig, axes = plt.subplots(2, 4, figsize=(18, 8))
    for ax, key in zip(axes.flat, [*by_series, "POOLED"], strict=False):
        vals = pooled if key == "POOLED" else by_series[key]
        ax.hist(vals, bins=BINS, range=(0, 1), color="steelblue", edgecolor="white")
        ax.axhline(len(vals) / BINS, ls="--", color="crimson", lw=1.2, label="uniform (calibrated)")
        j = jsd_to_uniform(vals)
        ax.set_title(f"{key}  n={len(vals)}" + (f"  JSD={j:.3f}" if j is not None else ""), fontsize=10)
        ax.set_xlabel("PIT (weighted model-CDF at realized)")
        ax.legend(fontsize=7)

    ax = axes.flat[6]
    months = [r["month"] for r in steps]
    xs, ys = [], []
    for i in range(len(steps) - WINDOW + 1):
        wvals = [p for r in steps[i : i + WINDOW] for p in r["pits"].values()]
        j = jsd_to_uniform(wvals)
        if j is not None:
            xs.append(i + WINDOW // 2)
            ys.append(j)
    ax.plot(xs, ys, marker="o", color="darkorange")
    ax.set_xticks(range(0, len(months), 4))
    ax.set_xticklabels([months[i] for i in range(0, len(months), 4)], rotation=45, fontsize=7)
    ax.set_title(f"JSD-to-uniform over time ({WINDOW}-mo rolling)", fontsize=10)
    ax.set_ylabel("JSD (bits)")
    ax.grid(alpha=0.3)
    ax.set_ylim(bottom=0)

    sx = axes.flat[7]
    sx.axis("off")
    txt = (
        f"Is it miscalibrated?  →  {verdict}\n\n"
        f"Uniformity (i.i.d. null):\n"
        f"  KS    D={ks_d:.3f}  p={ks_p:.3g}\n"
        f"  chi2  x2={chi2:.1f}  p={chi2_p:.3g}\n"
        f"  (n={len(pooled)};  n_eff≈{summary['n_eff']:.0f} after\n"
        f"   autocorr rho1={summary['rho1']:+.2f} — i.i.d. p's\n"
        f"   are anti-conservative)\n\n"
        f"Block-bootstrap 95% CI (robust):\n"
        f"  mean PIT  {summary['mean_pit']:.2f}  [{mean_lo:.2f}, {mean_hi:.2f}]\n"
        f"    H0=0.50 {'EXCLUDED → under-predicts' if summary['mean_excludes_half'] else 'included'}\n"
        f"  tail-esc  {summary['tail_rate']:.2f}  [{tail_lo:.2f}, {tail_hi:.2f}]\n"
        f"    H0={TAIL_NULL:.2f} {'EXCLUDED → thin-tailed' if summary['tail_excludes_null'] else 'included'}"
    )
    sx.text(0.0, 0.98, txt, va="top", ha="left", family="monospace", fontsize=9.5)

    fig.suptitle(
        f"{BT['model']} kernel calibration backtest (anchor {BT['anchor']}, {BT['steps']} steps) — {verdict}",
        fontsize=13,
    )
    fig.tight_layout(rect=(0, 0, 1, 0.96))
    out = HERE / "results" / "backtest.png"
    fig.savefig(out, dpi=110)
    stats_out = {
        "ks_d": ks_d,
        "ks_p": ks_p,
        "chi2": chi2,
        "chi2_p": chi2_p,
        **{k: v for k, v in summary.items() if k not in ("model", "by_series", "pooled", "jsd")},
    }
    (HERE / "results" / "backtest_stats.json").write_text(json.dumps(stats_out, indent=2) + "\n")
    print(f"wrote {out}\n{json.dumps(stats_out, indent=2)}")


if __name__ == "__main__":
    main()
