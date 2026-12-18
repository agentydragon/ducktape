# Thin-pool discard leak: ClickHouse replica `0-3` on `ovh-ns102453`

**Status:** open. Root cause unknown; leak bounded (~80 GiB in a 3.7 TiB pool), no data damage found.

## Stack

ext4 (`discard`, `stripe=16`) → DRBD 9, single replica, internal metadata at device end → LVM thin LV in pool
`piraeus_hdd-data-tpool` (64 KiB blocks, `no_discard_passdown`: HDD `sdb` has no discard) → HDD.
Kernel `6.18.48-talos`. One thin pool per node.

| Replica                                  | PVC / PV         | Node           | DRBD                  | thin dm          | pool dev id |
| ---------------------------------------- | ---------------- | -------------- | --------------------- | ---------------- | ----------- |
| `chi-clickhouse-default-0-3-0`           | `pvc-260d6d8c-…` | `ovh-ns102453` | `drbd1123` (147:1123) | `dm-10` (252:10) | 7           |
| `chi-clickhouse-default-0-1-0` (control) | `pvc-7719da4c-…` | `ovh-ns103656` | `drbd1073`            | `dm-13` (252:13) | —           |

## Symptom

Thin allocated − fs used (`linstor_volume_allocated_size_bytes` − `kubelet_volume_stats_used_bytes`):

- Both replicas ~9 GiB (ext4 metadata) all of Nov–Dec, through ~250 GiB/day merge churn → online discard normally works.
- `0-3` only: gap grows from 2026-12-17 ~00:00 UTC, 9 → ~55 GiB by 22:00 UTC, steps during large merges.
  `0-1` stays at 9. SeaweedFS HDD volume on the same `ovh-ns102453` pool tracks fs usage (fell 2133 → 1682 GiB as the
  archive deleted).
- Same day on `ovh-ns102453`: SeaweedFS vacuum storm + Langfuse archive deletion run; I/O PSI `some` ~80%,
  `full` ~25% (`ovh-ns103656`: ~20% / ~8%). Memory pressure ~0, MemFree ~4 GB.
- Kernel log: nothing (thin/DRBD/ext4 discard errors). Ring buffer only reaches back to 18:50 (audit spam), so the
  ~00:00 onset is not covered.

### The partition drop (2026-12-17, `clickhouse-retention-manual-1797550498`)

ClickHouse removed the 2026-06…08 parts 23:37:02–23:42:53 UTC (`system.part_log` `RemovePart`); fs used fell
384 → 348 GiB on both replicas.

|                      | `0-1`                                 | `0-3`                                                   |
| -------------------- | ------------------------------------- | ------------------------------------------------------- |
| discards at thin dev | ~80 GiB trickling over 10+ min        | ~25 GiB, 16.6 GiB of it within one minute (23:37–23:38) |
| thin mapped          | 393 → 358 GiB, trailing fs by 2–8 min | flat 437.2 GiB (`dmsetup status` confirmed)             |
| writes in window     | —                                     | 6.6 GiB / 26 min — can't mask 36 GiB                    |

Writes can't widen the gap anyway: a write into unmapped space raises both sides; one into mapped-free space shrinks it.

## Ruled out

- **Stale metric:** `dmsetup status` mapped agrees with LINSTOR; sum of all 12 thin devs' mapped = pool used data
  blocks exactly (2332 GiB) → nothing hidden in sharing/snapshots (no snapshot LVs exist).
- **dm-thin silent drops in `break_up_discard_bio`** (`ensure_next_mapping` ENOMEM, physical-cell contention): that path is
  passdown-only. No-passdown uses `process_discard_cell_no_passdown` → one mapping, waits on `all_io_ds`, then
  `dm_thin_remove_range`; the bio completes only after removal. Only quiet no-op: sub-block discards
  (`get_bio_block_range` rounds inward).
- **Read-only pool mode** (`process_discard = process_bio_success`: discards succeed without unmapping): pool always `rw`;
  read-only can't return to `rw` without reload, and writes kept succeeding.
- **Offset shift / misdirected discards:** traced offsets at `drbd1123` = at `dm-10`. ext4 sits at offset 0 of DRBD.
- **Unaligned/sub-block discards at the thin layer:** every discard reaching `dm-10` in the traces was whole-block aligned.
- **Fragmentation:** the largest live part (`202612_0_33002_26`, 37 GiB) has 652 extents on `0-3` vs 715 on `0-1`.
- **Data corruption:** no checksum/read errors in `system.errors`, no broken/detached parts; `CHECK TABLE … PART` passed
  for `202609_460_6799_80_6903` (915 MiB) and `202610_85706_96085_130_108795` (3.1 GiB), both written 2026-11.
  The dropped August parts themselves can't be checked any more.

## Findings

- **Discard volume 10–20× write volume on both replicas** (e.g. 12-17: 6.5 TiB discarded vs 310 GiB written on `0-3`),
  ~1–1.8 M discard ops/day each. In a live 60 s sample both unmap ~7% of discarded bytes (`0-3`: 362 MiB discarded,
  25 MiB unmapped; `0-1`: 8.5 GiB / 637 MiB). Most discards hit never-written space — likely ext4 releasing unused
  preallocations. Normal, not the differentiator.
- **DRBD zero-fills discard fragments.** `drbd_issue_discard_or_zero_out` sends only whole, aligned granularity
  (64 KiB) chunks down as discards; misaligned heads/tails and sub-block discards become zero writes. Traces: 119/119
  (`0-3`) and 26/26 (`0-1`) fragments reappear as `dm-10`/`dm-13` writes at identical offsets. A zero write into an
  unmapped thin block allocates it → a slow leak mechanism, but identical on both replicas and only isolated blocks.
- **Block map vs ext4 bitmap** (`0-3`, metadata snapshot 2026-12-18 ~00:24 UTC, `dumpe2fs` ~00:35):

  | thin blocks                                |      GiB |
  | ------------------------------------------ | -------: |
  | mapped                                     |    437.2 |
  | mapped, all 16 ext4 blocks used            |    358.2 |
  | **mapped, all 16 ext4 blocks free (leak)** | **78.8** |
  | mapped, partly free                        |      0.2 |
  | unmapped but ext4-used                     |     0.18 |

  Leak by run length: ≥64 MiB runs 50.8 GiB, 1–64 MiB 27.6, 2–15 blocks 0.4, single blocks 0.1 → **large frees never
  unmapped**, spread across the volume (per tenth: 15.5, 5.8, 12.8, 6.5, 4.7, 3.2, 11.2, 8.3, 0.9, 10.0 GiB). Not
  DRBD fragment zero-fill.
  Unmapped-but-used: 1088 blocks are reserved-GDT areas (never written, zeros correct); 1930 blocks (~120 MiB) are
  neither reserved GDT nor journal (journal = ext4 blocks 65568768–65830911). Likely allocated between the two
  snapshots (11 min apart, ~0.25 GiB/min writes); owner lookup via `debugfs icheck` did not finish.

## The contradiction

ext4 sent the drop's discards (counters), DRBD passed whole aligned blocks at unchanged offsets (traces, taken later),
dm-thin in `rw` no-passdown can only complete such a discard after removing the range — yet `0-3`'s discards
completed fast, unmapped nothing, and those ranges are now mapped-but-free. One link of that chain is wrong.

## Next steps

1. **`fstrim` slice under trace** (needs privileged debug pod on `ovh-ns102453`; not yet run): `fstrim -o 0 -l 50G`
   on `0-3`'s mount (15.5 GiB of leak in that range) while tracing `block_bio_queue` discards on `drbd1123` and `dm-10`,
   then re-dump the map. Leak unmapped → thin honours discards on these blocks; earlier discards went elsewhere (check
   trace offsets vs leaked runs). Whole-block discards over leaked runs and nothing unmapped → dm-thin ignores discards
   in `rw`: kernel bug, report upstream with this evidence.
2. Finish `debugfs icheck` on the 1930 unmapped-but-used blocks (e.g. thin block 4325903 → ext4 block 69214451) to
   confirm they're post-snapshot allocations, not live data reading as zeros.
3. Keep `kmsg` longer on Talos nodes (audit spam evicts it within hours) so the next onset is visible.
4. If the leak keeps growing: periodic `fstrim` on Piraeus volumes reclaims it regardless of cause (and avoids online
   discard's per-delete cost on busy HDDs).

## Procedures

All read-only unless noted; `kubectl` outside the sandbox.

```bash
# mapped size (sectors) and discard counters
kubectl -n piraeus-datastore exec linstor-satellite.ovh-ns102453-gzlwq -- sh -c \
  'dmsetup status piraeus_hdd-pvc--260d6d8c--b9f9--41bb--9d44--71d79d1449b1_00000; cat /sys/block/dm-10/stat'
```

```promql
max(linstor_volume_allocated_size_bytes{resource="pvc-260d6d8c-b9f9-41bb-9d44-71d79d1449b1"})
  - max(kubelet_volume_stats_used_bytes{namespace="clickhouse",persistentvolumeclaim="data-piraeus-hdd-chi-clickhouse-default-0-3-0"})
increase(node_disk_discarded_sectors_total{device="dm-10"}[2m]) * on(instance) group_left() (0*node_uname_info{nodename="ovh-ns102453"}+1) * 512
```

Discard trace (privileged pod: `kubectl debug node/<node> -n piraeus-datastore --profile=sysadmin --image=busybox:1.37
-- sleep 1800`; dev = `major<<20 | minor`):

```sh
mkdir -p /tmp/t && mount -t tracefs nodev /tmp/t; I=/tmp/t/instances/discardprobe; mkdir $I
echo 65536 > $I/buffer_size_kb
echo '(dev == 264241162 && (rwbs ~ "*D*" || rwbs ~ "*W*")) || (dev == 154141795 && rwbs ~ "*D*")' \
  > $I/events/block/block_bio_queue/filter
echo 1 > $I/events/block/block_bio_queue/enable; echo 1 > $I/tracing_on
# ... wait ...
echo 0 > $I/tracing_on; cat $I/trace > trace.txt
echo 0 > $I/events/block/block_bio_queue/enable; rmdir $I; umount /tmp/t
```

Block map (writes pool metadata: reserves a metadata snapshot; the trap releases it):

```sh
P=piraeus_hdd-data-tpool
dmsetup message $P 0 reserve_metadata_snap
trap "dmsetup message $P 0 release_metadata_snap" EXIT
thin_dump --metadata-snap --dev-id 7 /dev/mapper/piraeus_hdd-data_tmeta > thin7.xml   # ~15 min on the busy HDD
dumpe2fs /dev/drbd1123 > dumpe2fs.txt   # live fs: "Run e2fsck now!" footer is normal (needs_recovery set)
uv run --with numpy python3 -I compare_thin_ext4.py thin7.xml dumpe2fs.txt
```

[`compare_thin_ext4.py`](compare_thin_ext4.py) hard-codes this thin LV's size (`THIN_LV_BLOCKS`).

## Evidence

- [`evidence/trace_0-3_discards_1min.txt.gz`](evidence/trace_0-3_discards_1min.txt.gz) — discards at `drbd1123` + `dm-10`,
  2026-12-18 00:03–00:04 UTC.
- [`evidence/trace_0-3_discards_writes_2min.txt.gz`](evidence/trace_0-3_discards_writes_2min.txt.gz) — plus `dm-10` writes,
  00:04:37–00:06:38.
- [`evidence/trace_0-1_discards_writes_2min.txt.gz`](evidence/trace_0-1_discards_writes_2min.txt.gz) — control on
  `ovh-ns103656` (`drbd1073`, `dm-13`), 00:13:48–00:15:51.
- [`evidence/dumpe2fs_0-3.txt.gz`](evidence/dumpe2fs_0-3.txt.gz) — ext4 group free lists, ~00:35.
- The 11 MB `thin_dump` is not committed; regenerate with the procedure above.

Related: [langfuse raw archive handover](../../../llm_archive/PLAN.md) (vacuum storm, deletion run).
