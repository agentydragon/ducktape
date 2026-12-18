"""Compare a thin device's block map (thin_dump XML) with ext4's free-block list (dumpe2fs).

usage: uv run --with numpy python3 -I compare_thin_ext4.py thin7.xml dumpe2fs.txt
Thin block = 64 KiB = 16 ext4 blocks of 4 KiB (thin device and ext4 both start at offset 0 under DRBD,
whose metadata is internal at the end).
"""

import re
import sys
from collections import Counter
from pathlib import Path

import numpy as np

PER = 16  # ext4 blocks per thin block

xml, dump = sys.argv[1], sys.argv[2]

text = Path(dump).read_text()
count = re.search(r"^Block count:\s+(\d+)", text, re.MULTILINE)
if count is None:
    raise SystemExit(f"{dump=} has no 'Block count:' line")
nblocks = int(count.group(1))
free = np.zeros(nblocks, dtype=bool)
for line in re.findall(r"^  Free blocks: (.*)$", text, re.MULTILINE):
    for part in filter(None, (p.strip() for p in line.split(","))):
        a, _, b = part.partition("-")
        free[int(a) : int(b or a) + 1] = True

nthin = nblocks // PER
THIN_LV_BLOCKS = 1048805376 // 128  # thin LV size in 64 KiB blocks; the tail past ext4 is DRBD's internal metadata
mapped_all = np.zeros(THIN_LV_BLOCKS, dtype=bool)
mapped = mapped_all
body = Path(xml).read_text()
for m in re.finditer(r'<range_mapping origin_begin="(\d+)" data_begin="\d+" length="(\d+)"', body):
    mapped[int(m.group(1)) : int(m.group(1)) + int(m.group(2))] = True
for m in re.finditer(r'<single_mapping origin_block="(\d+)"', body):
    mapped[int(m.group(1))] = True

print(f"mapped past the end of ext4 (DRBD metadata): {mapped_all[nthin:].sum()} blocks")
mapped = mapped_all[:nthin]
free_per_thin = free[: nthin * PER].reshape(nthin, PER).sum(axis=1)
all_free = free_per_thin == PER
all_used = free_per_thin == 0
gib = 64 / 1024 / 1024

print(
    f"thin blocks mapped: {mapped.sum()} ({mapped.sum() * gib:.1f} GiB); ext4 free: {free.sum() * 4 / 2**20:.1f} GiB of {nblocks * 4 / 2**20:.1f}"
)
leak = mapped & all_free
print(f"mapped, all 16 ext4 blocks free (leak):     {leak.sum() * gib:.1f} GiB")
print(f"mapped, partly free:                         {(mapped & ~all_free & ~all_used).sum() * gib:.1f} GiB")
print(f"mapped, fully used:                          {(mapped & all_used).sum() * gib:.1f} GiB")
lost = ~mapped & (free_per_thin < PER)
print(f"UNMAPPED but ext4 has data (reads as zeros): {lost.sum()} blocks ({lost.sum() * gib:.2f} GiB)")

# run lengths of leaked thin blocks
d = np.diff(np.concatenate(([0], leak.astype(np.int8), [0])))
starts, ends = np.flatnonzero(d == 1), np.flatnonzero(d == -1)
runs = ends - starts
buckets: Counter[str] = Counter()
for r in runs:
    buckets["1" if r == 1 else "2-15" if r < 16 else "16-1023 (1-64 MiB)" if r < 1024 else ">=1024 (>=64 MiB)"] += int(
        r
    )
print("leaked GiB by run length (thin blocks):", {k: round(v * gib, 1) for k, v in sorted(buckets.items())})
# where the leak sits, per 1/10 of the volume
dec = np.array_split(leak, 10)
print("leaked GiB per tenth of the volume:", [round(x.sum() * gib, 1) for x in dec])
if lost.sum():
    ls_ = np.flatnonzero(lost)
    print("first unmapped-but-used thin blocks:", ls_[:10].tolist())
np.save(sys.argv[1] + ".leak.npy", np.flatnonzero(leak))
np.save(sys.argv[1] + ".lost.npy", np.flatnonzero(lost))
