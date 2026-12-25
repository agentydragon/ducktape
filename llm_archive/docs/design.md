# Langfuse archive design

[Archiver contract](../README.md#contract) · [Read limits and incidents](#operation) · [Restore drill](#restore-drill) · [Open decisions](../PLAN.md)

The raw uploads in `langfuse/events/otel/<project>/YYYY/MM/DD/HH/MM/<uuid>.json` preserve
the exact batches received. ClickHouse `events_full` and `events_core` overlap but cannot
reproduce every byte ([#15022](https://github.com/agentydragon/ducktape/issues/15022)).
Archive before expiring from S3. Manage ClickHouse retention separately.

**Capacity pressure, December 15, 2026.** 1,060 GB stored, 2,117 GB on disk with SeaweedFS
replication `001`. 327 GB older than 90 days. At the previous week's ~27 GB/day, about
three weeks of HDD headroom. See the [bucket metric discrepancy](#december-17).

## Why small chunks work

Agent loops resend conversation prefixes. In 357/357 sampled spans, `gen_ai.input.messages`
also matched `langfuse.observation.input`. Distinct messages occupied 19.5 MB of 976 MB
(~50× potential reduction). A 4 KiB content-defined chunk can fit inside a repeated message.
A 4 MiB chunk usually spans new IDs, timestamps or text, defeating exact deduplication.

## Measurements

[Format comparison](../demo_compression_comparison.sh), December 16, 2026. On-disk size for 142 files,
976,340,178 bytes from `events/otel/langfuse-litellm-project/2026/12/14/00/18`…`00/27`.
Borg 1.4.5, restic 0.20.0, Kopia 0.23.1, zstd 1.6.0.

| Format                                                                  |          Bytes |     Ratio |
| ----------------------------------------------------------------------- | -------------: | --------: |
| zstd `-9`, each file separately                                         |    215,948,865 |      4.5× |
| zstd `-9 --long=24`, files concatenated                                 |    129,851,264 |      7.5× |
| zstd `-9 --long=27`, files concatenated                                 |     27,957,608 |     34.9× |
| zstd `-9 --long=31`, files concatenated                                 |      9,526,117 |    102.5× |
| Borg, ~2 MiB chunks (its default), `zstd,10`                            |    289,271,958 |      3.4× |
| Borg, ~64 KiB chunks, `zstd,10`                                         |     76,761,852 |     12.7× |
| **Borg, ~4 KiB chunks, `zstd,10` (production)**                         | **20,146,148** | **48.5×** |
| Borg, ~4 KiB chunks, `zstd,19`                                          |     19,489,219 |     50.1× |
| restic, `--compression max`                                             |    332,824,760 |      2.9× |
| Kopia, `DYNAMIC-128K-BUZHASH` (its smallest), `zstd-better-compression` |     85,980,110 |     11.4× |
| Kopia, `DYNAMIC-4M-BUZHASH` (default), `zstd-better-compression`        |    369,814,293 |      2.6× |

**Production repository** · [Current PVC](../README.md#deployment)

| Archives                                          |      Raw |   Stored | Ratio | Source                                                                                       |
| ------------------------------------------------- | -------: | -------: | ----: | -------------------------------------------------------------------------------------------- |
| OTel 2026-06-05…06-16                             |  8.58 GB |   754 MB | 11.4× | `borg info`, 2026-12-16: dedup 8.58 → 2.81 GB unique (3.1×), then `zstd,10` → 0.75 GB (3.7×) |
| `langfuse-trace-legacy` (retired `trace/` prefix) | 68.24 GB |  2.32 GB |   29× | `borg info`, 2026-12-17                                                                      |
| OTel 2026-06-17…07-17                             |  15.6 GB | +0.50 GB |  ~31× | archiver log bytes vs repository `du -sb` growth, 2026-12-17                                 |
| Whole repository, 2026-12-17 16:34 UTC            |  92.4 GB |  4.18 GB |  ~22× | `du -sb` (includes index/hints)                                                              |

- In `borg info`, “compressed” counts all compressed chunks and “deduplicated” counts unique compressed chunks. Use filesystem usage for total space including metadata.
- Early June repeats less than later months. The December 17 planning estimate at ~20× was ~85 GB for 1.7 TB. Incremental growth depends on overlap with all earlier days.
- [Retired legacy prefix](https://github.com/agentydragon/ducktape/pull/25491) · `events/langfuse-litellm-project/trace/` deleted after archival. [Job removal](https://github.com/agentydragon/ducktape/pull/25836).

## Decisions

- **[Borg 1.4](../borg.py)** · `buzhash,10,16,12,4095` (~4 KiB), `zstd,10`. Near the sample's unique-message floor. Level 19 saved ~3% at higher CPU cost. One archive per UTC day for catch-up and restore, with single-file extraction and deduplication across days.
- **Long-window zstd** matches repeated bytes at arbitrary offsets. `--long=31` won on size, but needs a 2 GiB window, loses sharing across blobs and requires decoding the stream to reach one file.
- **[Replicated PVC](../README.md#deployment)** · Borg 1.x writes to a filesystem or over SSH. Segment writes fit S3 FUSE poorly. Keep the archive independent of the bucket it shrinks.
- **Plaintext**, like the source bucket. Automatic `borg init --encryption none` avoids provisioning and retaining a new repository-specific key. Preserve the repository and restrict access to its contents.

### Alternatives with S3 repositories

December 18, 2026 survey. Require S3 output, ~4 KiB content-defined chunks, packed storage
and streaming input. One object per chunk would add tens of millions of SeaweedFS objects.
Directory-only tools need up to ~47 GB/day of staging in this sample. Only ratios indicate
measurements.

- **Borg 1.4** · Segments, `import-tar`, 48.5×. No direct S3. **Borg 2** · `borgstore` supports `s3:`, `sftp:`, `rclone:`. Repository v5 packed into 50 MB objects only on master (`2.0.0b26.dev`). The released beta at survey time (`2.0.0b25`) still wrote one object per chunk.
- **rustic 0.11** · OpenDAL, 32 MiB packs. Configurable powers of two (minimum ≥64 B), effective chunk size unresolved below. Stdin takes one file. `rustic_core` exposes `ReadSource`, but the archiver is `pub(crate)` and `backup()` accepts paths or `-`.
- **Plakar / Kloset** · S3 and packfiles. CDC library takes min/avg/max. Repository knob unlocated, streaming unchecked.
- **Kopia 0.23** · S3, packed, minimum ~128 KiB, directory input, 11.4×. **restic 0.20** · S3, packed, ~512 KiB–8 MiB, one stdin file, 2.9×.
- **Duplicacy** and **desync/casync** write one object per chunk. Duplicacy's minimum reportedly rose to 1 MB. Desync supports S3 and small chunks. **Duplicati/Duplicity** use fixed blocks or rsync deltas that miss shifted repeats.

References — [borgstore](https://github.com/borgbackup/borgstore), [Borg packs](https://borgbackup.readthedocs.io/en/master/internals/packs.html), [rustic_core `config.rs`](https://docs.rs/crate/rustic_core/latest/source/src/commands/config.rs), [rustic_core `backup.rs`](https://docs.rs/crate/rustic_core/latest/source/src/commands/backup.rs), [Plakar concepts](https://plakar.io/docs/main/concepts), [Duplicacy chunk size](https://github.com/gilbertchen/duplicacy/wiki/Chunk-Size).

#### Rustic vs Borg

[Three cumulative windows](../demo_rustic_vs_borg.sh), December 18, 2026.
Borg 1.4.5 and rustic 0.11.4 from nixpkgs, one repository each. Requested min 1 / avg 4 /
max 64 KiB, zstd 10, ten-minute windows of `events/otel/langfuse-litellm-project/`.

| After window                        | Raw (cumulative) |          Borg |      rustic |
| ----------------------------------- | ---------------: | ------------: | ----------: |
| A `2026/12/14/00/18…27` (142 files) |      976,340,178 | 20.2 MB 48.4× | 215 MB 4.5× |
| B `2026/12/14/12/00…09` (130 files) |    1,503,808,645 | 27.9 MB 54.0× | 345 MB 4.4× |
| C `2026/12/15/00/18…27` (167 files) |    2,576,703,475 | 43.1 MB 59.8× | 605 MB 4.3× |

Window A repeats the [first sample](#measurements). Later windows deduplicate against earlier ones.
Despite `chunk_size: 4096`, rustic stored 878 data blobs for 2.4 GiB (mean 2.8 MiB).
A 16 MiB random input produced three blobs. Ratios tracked per-file zstd.
Cause unknown. The comparison leaves rustic at 4 KiB unmeasured.

### Operation

[Deployment and recovery](../README.md#deployment) · [Deletion checks](../README.md#contract) · [S3 reads](../object_store.py)

- `LLM_ARCHIVE_MAX_READ_BYTES_PER_SECOND` sets `s3transfer`’s `max_bandwidth` across 16 concurrent GETs per read pass. Listing size and ETag avoid `HeadObject`. Optional `LLM_ARCHIVE_MAX_GETS_PER_SECOND` limits transfer starts when small files make seeks expensive.
- The byte limit slows incoming data. It cannot cap Borg index, hints or chunk-cache commits, which grow with chunk count. Borg 1.x `--upload-ratelimit` applies only to SSH. No Pod `io.max` here.
- After botocore request retries and `s3transfer` body retries, [the reader](../object_store.py) allows up to 10 attempts total for 5xx, connection errors and exhausted body retries. Warning before each retry, 2 s to 5 min, ~13 min total wait. No outer retry for 4xx or ETag mismatch.

#### December 25

2026-12-25 23:06 UTC, after the [namespace move](https://github.com/agentydragon/ducktape/pull/27771).
PVC bound to the retained PV. CronJob suspended, [8 MB/s template](https://github.com/agentydragon/ducktape/pull/27840).
Manual Job `llm-archive/langfuse-archive-manual-20261225` started 16:19 UTC at 4 MB/s,
90-day window, deletion enabled. Still running at inspection. The 21:40 UTC receipt for
`langfuse-otel-2026-12-12` reports 13,430 objects and 56,686,146,398 bytes. No deletion
receipt in the available log. [Legacy identity check](../PLAN.md#finish-the-backlog).

#### December 17

- **Vacuum and lost heartbeats.** [First deletion pass](https://github.com/agentydragon/ducktape/pull/25894), 2026-12-17, `langfuse/langfuse-archive-first-delete` archived and deleted June 5–August 5. At 17:07 UTC the master began compacting `langfuse` volume 252 (16.8 GB, 6.1 GB deleted) on `ovh-ns102453` and `ovh-ns103656`. From 17:12 all three HDD servers re-registered repeatedly. Eight unregisters in 15 min vs zero in the preceding 7 h. `langfuse`, `gitlab-registry` and `pr-visuals` saw `volume N not found` or `No writable volumes`.
- **Failure boundary.** GET `InternalError` after four retries. August 6 stayed in S3. Job suspended at 17:15:46. December 18, before `s3transfer`, a manual run failed on `IncompleteRead` after five days archived, its retry on `InternalError`. Options if repeated — smaller batches, off-peak runs, review the vacuum threshold or isolate ClickHouse/Attic.
- **HDD load.** Node exporter 10-min rates around 16:00 UTC. Both disks per SeaweedFS HDD node ~95–100% busy, 300–600 IOPS. ClickHouse `clickhouse/data-piraeus-hdd-chi-clickhouse-default-0-{1,3}-0` ~140–175 IOPS each, mostly writes. Attic `nix-cache/attic-local-storage` on `ovh-ns102453` ~250 small reads/s. SeaweedFS volumes 10–25 IOPS, Borg PVC ~5.
- **Throughput.** ~0.15 CPU, <600 MiB. Retired `trace/` prefix 240,569 objects, 68.2 GB in 2 h 54 min (~23/s, ~6.5 MB/s). OTel June ~11 small objects/s (<1 MB/s), July–August ~6 MB/s. ~2.5 min/day overhead even for 49 objects (2¾ min). Startup and cache sync suspected, unprofiled.
- **Bucket accounting.** `SeaweedFS_s3_bucket_size_bytes{bucket="langfuse"}` read 1,134 GB vs `fs.du` 1.70 TB for `events/otel/<project>/2026/{07..12}`. Use `fs.du` for capacity. It agreed with archived `trace/` bytes. The metric still showed deletion steps.

## Restore drill

December 16, 2026. `borg check --verify-data` passed. [Restore drill](../demo_restore_drill.py) —
12 archives, 58,463 files, 8.57 GB, zero mismatches against manifest, single-part MD5 ETags
and fresh S3 reads. Requires intact sources. The one-off Job used the CronJob Pod spec,
mounted the script from a ConfigMap and replaced the command.

```bash
env -u LLM_ARCHIVE_BUCKET /llm_archive/cli_bin || true   # builds the venv, then exits at settings validation
B=/llm_archive/cli_bin.runfiles/_main/third_party/borg/borg_bin R=/var/lib/llm-archive/repository
$B check --verify-data $R && python3 /drill/demo_restore_drill.py $B $R
```
