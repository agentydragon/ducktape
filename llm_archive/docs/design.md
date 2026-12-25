# Design: cold archive of Langfuse's raw events

Decided 2026-12-15/16. What we keep, where, in which format, and the measurements behind each choice.

## What is archived, and why not just deleted

Langfuse writes every ingestion batch twice:

- **Raw OTel upload:** S3 bucket `langfuse`, `events/otel/<project>/YYYY/MM/DD/HH/MM/<uuid>.json`. The folder is the UTC time Langfuse received the batch, so a day folder is complete once its day ends.
- **ClickHouse:** `events_full`/`events_core`, the copy Langfuse queries. It stays live and is not touched here; its retention is a separate decision (#15330).

The raw files are a near-duplicate of ClickHouse (#15022), but not byte-for-byte. They are the only exact record of what was sent, so we archive them before deleting instead of just expiring them.

State on 2026-12-15:

- **Bucket:** 1,060 GB stored, 2,117 GB on disk (SeaweedFS replication `001`, two copies). Growth was ~27 GB/day stored over the last week.
- **Age:** 179 days of data (2026-06-05…2026-12-15); 327 GB stored is older than 90 days.
- **Headroom:** the SeaweedFS HDD tier had ~3 weeks of free space left at that rate.

## Why the data compresses so well

- **Agent loops re-send the whole conversation on every call**, so call N repeats calls 1…N−1 and adds a message.
- **Each span stores its prompt twice:** `gen_ai.input.messages` and `langfuse.observation.input` were identical in 357/357 sampled spans.
- **Unique-message floor:** in the sample below, the distinct messages total 19.5 MB of 976 MB, so 50× is about the most message-level deduplication can reach.

The repetition comes in message-sized pieces (a few KiB each), surrounded by unique bytes (new messages, IDs, timestamps). That determines which tools work.

## Two ways to exploit repetition

- **One compressed stream with a long window** (`zstd --long=N`): zstd can match any earlier byte range within 2^N bytes, at any offset and length. A bigger window is better, because it reaches further back.
- **Content-defined chunks, each distinct chunk stored once** (Borg, restic, Kopia): a chunk is deduplicated only when it is byte-identical to a stored one. A smaller chunk is better here: a 4 KiB chunk usually lies entirely inside a repeated message, while a 4 MiB chunk almost always contains some new bytes and is stored again. Each chunk is still compressed, but only within itself.

Both target the same redundancy. The stream finds it at any offset; the chunk store finds it only when it fits within whole chunks.

## Measurements

**Sample:** the 10 minutes `2026/12/14/00/18`…`00/27` of `events/otel/langfuse-litellm-project/`, 142 files, 976,340,178 bytes.

**How:** [`demo_compression_comparison.sh`](../demo_compression_comparison.sh) ran each format on that directory and recorded its on-disk size (2026-12-16; Borg 1.4.5, restic 0.20.0, Kopia 0.23.1, zstd 1.6.0).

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

**Production** (repository `llm-archive/langfuse-archive`):

| Archives                                          |      Raw |   Stored | Ratio | Source                                                                                       |
| ------------------------------------------------- | -------: | -------: | ----: | -------------------------------------------------------------------------------------------- |
| OTel 2026-06-05…06-16                             |  8.58 GB |   754 MB | 11.4× | `borg info`, 2026-12-16: dedup 8.58 → 2.81 GB unique (3.1×), then `zstd,10` → 0.75 GB (3.7×) |
| `langfuse-trace-legacy` (retired `trace/` prefix) | 68.24 GB |  2.32 GB |   29× | `borg info`, 2026-12-17                                                                      |
| OTel 2026-06-17…07-17                             |  15.6 GB | +0.50 GB |  ~31× | archiver log bytes vs repository `du -sb` growth, 2026-12-17                                 |
| Whole repository, 2026-12-17 16:34 UTC            |  92.4 GB |  4.18 GB |  ~22× | `du -sb` (includes index/hints)                                                              |

- Borg deduplicates first (chunk ID = hash of plaintext), then compresses each new chunk. Its `info` columns: "compressed" = all chunks compressed, no dedup; "deduplicated" = compressed unique chunks = on disk.
- Early June repeats less than later months; each day is also deduplicated against all earlier days. Plan capacity at ~20× (all of `events/otel/`, ~1.7 TB on 2026-12-17, → ~85 GB).

## Decisions

### Format: Borg 1.4, ~4 KiB chunks, `zstd,10`

`CHUNKER_PARAMS = buzhash,10,16,12,4095` and `COMPRESSION = zstd,10` in [`borg.py`](../borg.py).

- **~4 KiB chunks** reach the unique-message floor (48.5× against 50×).
- **`zstd,10`, not `zstd,19`:** 19 saves 3%, at much higher CPU cost.

Rejected:

- **zstd `--long` blobs.** They give the best ratio, but:
  - a single file can't be restored without decompressing the whole blob;
  - decompressing needs the same 2 GiB window;
  - each blob starts from nothing, so there is no deduplication across days.

  Borg deduplicates against the whole repository, restores single files, and verifies every chunk.

- **Other deduplicating tools:** see § Alternatives with S3 repositories.

### Alternatives with S3 repositories

Wanted: S3 objects in, deduplicated compressed objects out, nothing staged on disk. A tool qualifies only if it has all of:

1. **~4 KiB content-defined chunks:** larger chunks lose most of the deduplication (§ Measurements).
2. **Chunks packed into large objects:** one object per ~4 KiB chunk would put tens of millions of tiny objects into SeaweedFS.
3. **Streamed input:** `borg import-tar` takes a tar stream; tools that only read a directory need each day staged on disk (up to ~47 GB/day in December 2026).

Checked 2026-12-18 against docs and source, not run unless a ratio is given:

| Tool                  | S3                                       | ~4 KiB chunks                                                                             | Packed                                                                                                | Streamed input                                                                                                                     | Status                                         |
| --------------------- | ---------------------------------------- | ----------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------- |
| Borg 1.4 (production) | no: local path or `borg serve` over SSH  | yes                                                                                       | segments                                                                                              | `import-tar`                                                                                                                       | 48.5×                                          |
| Borg 2.0              | borgstore `s3:`, also `sftp:`, `rclone:` | yes                                                                                       | 50 MB packs (repository v5), only on master (2.0.0b26.dev); earlier betas stored one object per chunk | `import-tar`                                                                                                                       | pre-release; latest 2.0.0b25                   |
| rustic 0.11           | yes (OpenDAL)                            | configurable (`--set-chunk-size`, power of 2, min ≥ 64 B), but 0.11.4 `backup` ignored it | 32 MiB data packs                                                                                     | one file from stdin only; rustic_core exports `ReadSource` but its archiver is `pub(crate)` and `backup()` takes only paths or `-` | 4.3–4.5× as released (below); 4 KiB unmeasured |
| Plakar (Kloset)       | yes                                      | probably (its CDC library takes min/avg/max); repository knob not found                   | packfiles                                                                                             | not checked                                                                                                                        | candidate                                      |
| Kopia 0.23            | yes                                      | no: smallest splitter ~128 KiB                                                            | yes                                                                                                   | no                                                                                                                                 | 11.4×                                          |
| restic 0.20           | yes                                      | no: fixed ~512 KiB–8 MiB                                                                  | yes                                                                                                   | one file from stdin                                                                                                                | 2.9×                                           |
| Duplicacy             | yes                                      | settable, but small minimums reportedly raised to 1 MB                                    | no: one object per chunk                                                                              | no                                                                                                                                 | out                                            |
| desync / casync       | desync: yes                              | yes                                                                                       | no: one object per chunk                                                                              | —                                                                                                                                  | out                                            |
| Duplicati / Duplicity | yes                                      | fixed-size blocks / rsync deltas: miss shifted repeats                                    | —                                                                                                     | —                                                                                                                                  | out                                            |

Sources: [borgstore](https://github.com/borgbackup/borgstore), [Borg packs](https://borgbackup.readthedocs.io/en/master/internals/packs.html), [rustic_core `config.rs`](https://docs.rs/crate/rustic_core/latest/source/src/commands/config.rs), [rustic_core `backup.rs`](https://docs.rs/crate/rustic_core/latest/source/src/commands/backup.rs), [Plakar concepts](https://plakar.io/docs/main/concepts), [Duplicacy chunk size](https://github.com/gilbertchen/duplicacy/wiki/Chunk-Size).

- **No direct Borg 1.x write cap:** `--upload-ratelimit` exists only in `RemoteRepository` (throttles the SSH pipe), so the archiver caps its S3 reads instead (§ Operation).
- **rustic vs Borg, measured 2026-12-18** with [`demo_rustic_vs_borg.sh`](../demo_rustic_vs_borg.sh) (Borg 1.4.5, rustic 0.11.4 from nixpkgs; both at min 1 / avg 4 / max 64 KiB, zstd 10). Three 10-min windows of `events/otel/langfuse-litellm-project/`, backed up in order into one repository each:

  | After window                        | Raw (cumulative) |          Borg |      rustic |
  | ----------------------------------- | ---------------: | ------------: | ----------: |
  | A `2026/12/14/00/18…27` (142 files) |      976,340,178 | 20.2 MB 48.4× | 215 MB 4.5× |
  | B `2026/12/14/12/00…09` (130 files) |    1,503,808,645 | 27.9 MB 54.0× | 345 MB 4.4× |
  | C `2026/12/15/00/18…27` (167 files) |    2,576,703,475 | 43.1 MB 59.8× | 605 MB 4.3× |
  - Borg's window A repeats § Measurements (48.5×); later windows deduplicate against earlier ones.
  - **rustic did not chunk at 4 KiB:** its repository records `chunk_size: 4096`, yet it stored 878 data blobs for 2.4 GiB (mean 2.8 MiB), and a probe backed up 16 MiB of random bytes as 3 blobs. 4.3–4.5× matches zstd per file (4.5×), i.e. almost no deduplication. No upstream issue found; cause unknown.

- **rustic without staging** needs a `ReadSource` fed from S3 and a public entry point taking it: an upstream change or a fork.

### Layout: one archive per finished UTC day

- **Naming:** a day `D` becomes archive `langfuse-otel-D` once `D` has ended plus 1 h. Each archive holds every object at its S3 key, plus `llm-archive-manifest.jsonl` (key, size, ETag, `LastModified` as listed).
- **Restore unit:** one day is the smallest thing to restore, and the obvious one to ask for.
- **Nothing is pruned:** no `prune`, `delete` or `compact`; the repository only grows.

### Deletion: the archiver deletes only what it verified

There is no S3 lifecycle rule. Deleting a day older than the live window requires all of:

1. The day's archive matches its manifest (`borg list` sizes).
2. A fresh listing of the day folder matches the manifest, key for key, in size and ETag. A late or rewritten object aborts the run with nothing deleted.

**Live window:** 90 days to start (`LLM_ARCHIVE_LIVE_WINDOW_DAYS`), to be tightened later. Note that at 90 days the bucket still grows until the window fills.

### Storage: Piraeus PVC, not S3

- **Where:** PVC `llm-archive/langfuse-archive`, 400 Gi, `piraeus-hdd-2` (two replicas on HDD nodes). It holds the repository and `BORG_BASE_DIR`.
- **Why not S3:** Borg 1.x writes only to a filesystem or over SSH. Mounting S3 with FUSE suits Borg's segment writes badly.
- **Why not the archived bucket:** keeping the archive off the bucket it shrinks also keeps it ~10× smaller than the data it replaces.
- **Later:** atlas, once it joins the cluster.

### Encryption: none

`borg init` always generates a new random key bound to a new repository ID. A key kept in SOPS would therefore need one manual `init`, plus a key to keep safe for as long as the archive exists.

- **Instead:** the archiver runs `borg init --encryption none` itself when the repository path is missing. It refuses when the parent directory is missing, so an unmounted volume doesn't get a fresh throwaway repository.
- **Why that's acceptable:** the source bucket is plaintext too.

### Operation

- **Rollout:** CronJob `llm-archive/langfuse-archive`, suspended. It runs only when triggered by hand until deletion is enabled.
- **Concurrency:** one run at a time. `concurrencyPolicy: Forbid` covers only scheduled runs.
- **Locks:**
  - On SIGTERM the archiver stops Borg with SIGTERM, which releases the repository lock (#25089).
  - An OOM kill or node loss still leaves a stale lock, because each pod has a new hostname.
  - A shared `BORG_HOST_ID` would not help: it would let overlapping pods delete each other's live locks, and reused process IDs make a dead lock look alive.
  - Clear a stale lock with `borg break-lock` once no archiver pod runs.
- **Throughput** (16 GETs in flight, #25088), bound by SeaweedFS HDD reads, not CPU (~0.15 CPU, <600 MiB):
  - `trace/` prefix, 2026-12-17: 240,569 objects / 68.2 GB in 2 h 54 min (~23 objects/s, ~6.5 MB/s).
  - OTel days: ~11 objects/s for small June objects (<1 MB/s); ~6 MB/s for July/August days (fewer, larger objects).
  - ~2.5 min per day regardless of size (a 49-object day took 2¾ min); presumably Borg start-up and cache sync per archive, not profiled.
- **Read cap:** `LLM_ARCHIVE_MAX_READ_BYTES_PER_SECOND` (4 MB/s in the CronJob) is `s3transfer`'s `max_bandwidth`: one `TransferManager` per read pass shares the limit across its concurrent GETs. The listing supplies each object's size and ETag, so `s3transfer` sends no `HeadObject`. It also bounds Borg's writes, which are its input after dedup and compression. It does not bound Borg's per-archive commit (index, hints, chunk cache), whose size grows with the repository's chunk count. Optional `LLM_ARCHIVE_MAX_GETS_PER_SECOND` (unset in the CronJob) also caps GETs started (a small token bucket: `s3transfer` has no request-rate limit), for small objects, where seeks rather than bytes load the HDDs. Neither Borg (`--upload-ratelimit` is SSH-only) nor Kubernetes (no pod `io.max`) can cap a local repository's writes directly.
- **HDD contention** (node-exporter, 10-min rates, 2026-12-17 ~16:00 UTC): both HDDs of each SeaweedFS HDD node run at ~95–100% busy, 300–600 IOPS. Largest consumers: Langfuse ClickHouse replicas (`clickhouse/data-piraeus-hdd-chi-clickhouse-default-0-{1,3}-0`, ~140–175 IOPS each, mostly writes) and Attic (`nix-cache/attic-local-storage` on `ovh-ns102453`, ~250 small reads/s). The SeaweedFS volumes themselves do 10–25 IOPS; the Borg PVC ~5. More GETs in flight would mostly slow ClickHouse.
- **Read retries:** botocore retries a GET error 4 times and s3transfer rereads a body cut off mid-stream 5 times, both within seconds. Past those, `ObjectStore` rereads the object up to 10 times over ~13 min (2 s doubling to 5 min), logging each retry at `warning`; 5xx, connection errors and exhausted body rereads count as transient, 4xx and ETag mismatches fail at once. Manual run of 2026-12-18 (image before s3transfer) died on an `IncompleteRead` after 5 archived days, then its retry pod on an `InternalError`.
- **Deleting triggers SeaweedFS vacuum, which can knock volume servers off the master.** 2026-12-17 17:07 UTC, after the first deletion run had deleted 2026-06-05…08-05: the master began compacting `langfuse` volume 252 (16.8 GB, 6.1 GB deleted) on both replicas (`ovh-ns102453`, `ovh-ns103656`). From 17:12 all three HDD volume servers missed heartbeats and re-registered repeatedly (8 unregisters in 15 min; none in the 7 h before). Meanwhile every bucket got `volume N not found` / `No writable volumes` (`langfuse`, `gitlab-registry`, `pr-visuals`), and the archiver died on a GET `InternalError` after 4 retries (nothing deleted for the failed day). Deletions done before the failure stand. Mitigation candidates: smaller batches per run, run off-peak, raise the vacuum garbage threshold, or move ClickHouse/Attic off these HDDs.
- **Gotcha: the bucket-size metric undercounts.** `SeaweedFS_s3_bucket_size_bytes{bucket="langfuse"}` read 1,134 GB while `fs.du` of `events/otel/<project>/2026/{07..12}` summed to 1.70 TB (2026-12-17). `fs.du` matched the archiver's byte count for `trace/` exactly; trust it. The metric still shows deletions as drops.

## Restore drill

**2026-12-16:**

- `borg check --verify-data` passed.
- [`demo_restore_drill.py`](../demo_restore_drill.py) exported all 12 archives (58,463 files, 8.57 GB) and compared every file with its manifest entry, its S3 ETag (MD5; no multipart ETags) and a fresh S3 read: 0 mismatches.
- It ran in a one-off Job built from the CronJob's pod spec, with the script mounted from a ConfigMap and the command replaced by:

```bash
env -u LLM_ARCHIVE_BUCKET /llm_archive/cli_bin || true   # builds the venv, then exits at settings validation
B=/llm_archive/cli_bin.runfiles/_main/third_party/borg/borg_bin R=/var/lib/llm-archive/repository
$B check --verify-data $R && python3 /drill/demo_restore_drill.py $B $R
```
