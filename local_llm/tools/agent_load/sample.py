"""Every 5 s until killed: Basalt expert lookups by tier, live decode rate, free VRAM per card, container memory."""

import argparse
import csv
import subprocess
import time
import urllib.request
from pathlib import Path

FIELDS = [
    "t",
    "vram",
    "ram",
    "ssd",
    "peer",
    "decode_tok_s",
    "running",
    "gpu0_free_mib",
    "gpu1_free_mib",
    "anon_shmem_gib",
]


def basalt_metrics(url: str) -> dict[str, str]:
    row = {}
    text = urllib.request.urlopen(f"{url}/metrics?format=prometheus", timeout=5).read().decode()
    for line in text.splitlines():
        value = line.rsplit(" ", 1)[-1]
        if line.startswith("basalt_expert_lookups_total"):
            row[line.split('tier="')[1].split('"')[0]] = value
        elif line.startswith("basalt_decode_tokens_per_second"):
            row["decode_tok_s"] = value
        elif line.startswith(("basalt_requests_running{", "basalt_requests_running ")):
            row["running"] = value
    return row


def free_vram_mib() -> dict[str, str]:
    out = subprocess.run(
        ["nvidia-smi", "--query-gpu=memory.free", "--format=csv,noheader,nounits"],
        capture_output=True,
        text=True,
        check=True,
    ).stdout.split()
    return dict(zip(("gpu0_free_mib", "gpu1_free_mib"), out, strict=True))


def container_memory_gib(container: str) -> dict[str, float]:
    # Anonymous plus shared memory: what the engine holds, without reclaimable file cache.
    stat = subprocess.run(
        ["docker", "exec", container, "cat", "/sys/fs/cgroup/memory.stat"], capture_output=True, text=True, check=True
    ).stdout
    values = dict(line.split() for line in stat.splitlines() if line)
    return {"anon_shmem_gib": round((int(values["anon"]) + int(values["shmem"])) / 2**30, 2)}


def main() -> None:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("url")
    p.add_argument("container")
    p.add_argument("out", type=Path)
    args = p.parse_args()
    t0 = time.monotonic()
    with args.out.open("w", newline="") as f:
        writer = csv.DictWriter(f, fieldnames=FIELDS)
        writer.writeheader()
        while True:
            row: dict = {"t": round(time.monotonic() - t0, 1)}
            try:
                row |= basalt_metrics(args.url)
            except OSError as e:  # A busy server can miss a scrape; the row keeps the other columns.
                print(f"scrape failed: {e!r}", flush=True)
            row |= free_vram_mib() | container_memory_gib(args.container)
            writer.writerow(row)
            f.flush()
            time.sleep(5)


if __name__ == "__main__":
    main()
