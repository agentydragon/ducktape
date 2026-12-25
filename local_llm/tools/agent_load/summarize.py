"""Summarize run directories written by run.sh: decode by what overlapped it, recovery, burst, memory."""

import argparse
import csv
import statistics
from pathlib import Path


def spread(xs: list[float]) -> str:
    return f"{statistics.median(xs):.0f} ({min(xs):.0f}-{max(xs):.0f}) n={len(xs)}" if xs else "-"


def decode_by_overlap(rows: list[dict]) -> dict[str, list[float]]:
    """Classify each agent request's decode span by what another agent did for more than a quarter of it."""
    out: dict[str, list[float]] = {"alone": [], "other decoding": [], "other reading prompt": []}
    for r in rows:
        if not r["decode_tok_s"]:
            continue
        start = float(r["start_s"])
        d0, d1 = start + float(r["ttft_s"]), start + float(r["wall_s"])
        reading = decoding = 0.0
        for o in rows:
            if o["who"] == r["who"]:
                continue
            o_start = float(o["start_s"])
            o_first, o_end = o_start + float(o["ttft_s"] or o["wall_s"]), o_start + float(o["wall_s"])
            reading += max(0.0, min(d1, o_first) - max(d0, o_start))
            decoding += max(0.0, min(d1, o_end) - max(d0, o_first))
        span = d1 - d0
        key = "other reading prompt" if reading > span / 4 else "other decoding" if decoding > span / 4 else "alone"
        out[key].append(float(r["decode_tok_s"]))
    return out


def summarize(run: Path) -> None:
    rows = list(csv.DictReader((run / "requests.csv").open()))
    agents = [r for r in rows if r["phase"] in ("agents", "steady") and not r["error"]]
    by_phase = {
        phase: [float(r["decode_tok_s"]) for r in rows if r["phase"] == phase and r["decode_tok_s"]]
        for phase in ("steady", "recover", "burst")
    }
    burst = [r for r in rows if r["phase"] == "burst" and not r["error"]]
    aggregate = "-"
    if burst:
        t0 = min(float(r["start_s"]) for r in burst)
        t1 = max(float(r["start_s"]) + float(r["wall_s"]) for r in burst)
        aggregate = f"{sum(int(r['completion_tokens']) for r in burst) / (t1 - t0):.0f}"
    samples = list(csv.DictReader((run / "samples.csv").open()))

    def column(key: str) -> list[float]:
        return [float(s[key]) for s in samples if s.get(key)]

    errors = sum(1 for r in rows if r["error"])
    top = max((int(r["prompt_tokens"]) for r in agents), default=0)
    print(f"{run.name}: largest context {top // 1000}K, {errors} errors")
    print("  decode " + " | ".join(f"{k} {spread(v)}" for k, v in decode_by_overlap(agents).items()))
    print(
        f"  steady {spread(by_phase['steady'])} | recover {spread(by_phase['recover'])} | "
        f"burst {aggregate} tok/s, per stream {spread(by_phase['burst'])}"
    )
    print(
        f"  RAM peak {max(column('anon_shmem_gib'), default=0):.1f} GiB | min free VRAM "
        f"gpu0 {min(column('gpu0_free_mib'), default=0):.0f} gpu1 {min(column('gpu1_free_mib'), default=0):.0f} MiB"
    )


def main() -> None:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("runs", nargs="+", type=Path)
    for run in p.parse_args().runs:
        summarize(run)


if __name__ == "__main__":
    main()
