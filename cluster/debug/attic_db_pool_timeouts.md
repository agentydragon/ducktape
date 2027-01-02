# Attic database pool timeouts

`attic-next` logs `Failed to acquire connection from pool: Connection pool
timed out` and returns 500s after 30 seconds. Seen 2026-12-19, 2026-12-26 and
2027-01-02. Options and the fix in progress:
[Attic pool timeouts plan](../plans/attic_pool_timeouts.md).

## Pool

Attic exposes no pool settings in its `[database]` config. The server calls
`Database::connect(&url)` with defaults of 10 connections and a 30-second
acquire timeout; upstream `main` still does on 2027-01-02. PostgreSQL allows
100 connections.

## Evidence

- **2026-12-19:** from 07:00 UTC, 10 timeout lines, then 78 from 08:00 and 18
  in the first 25 minutes of 09:00; none from 03:09 to 07:00. A 1 Hz
  `pg_stat_activity` sample at 09:30 showed 10 mostly idle connections, at
  most 2 active, no transaction older than 2 seconds. It missed the bursts.
- **2026-12-26:** `nix-images` run 51893884701 sat in `Finish Attic upload`
  for over 1.5 h; timeouts from 03:45 UTC.
- **2027-01-02:** the only 4 timeout lines in 30 h, at 07:08:30 and 07:10:33
  UTC. Four pushes overlapped: the `Nix images` jobs of PRs #26142 and #26144,
  and devel's `Nix Attic push` runs 53263688501 and 53264099779.
  - #26142's job finished `agentplane-environment-vm.tar.gz` at 07:08:00.2
    (6.55 MiB/s, 90.3% deduplicated; ~1.6 GiB over its ~4 minute upload). The
    first timeouts came at 07:08:30.3, 30 s later.
  - CNPG metrics (30 s scrape): no waiting backends, no long transaction, at
    most 2 active and 2 idle-in-transaction `attic_s3` connections at 07:08,
    about 400 commits/s (peak 895/s at 07:13). Attic used 0.6-0.7 cores with
    no CPU pressure.
  - PostgreSQL logged all 10 Attic connections reset at 07:08:30 and 07:11:03.

## Mechanism

Read from upstream source (`7a19204df10d`). The timing fits; no burst was
observed directly.

Each chunk an upload writes or reuses holds a `ChunkGuard`
(`holders_count + 1`). `upload_path_new_chunked` keeps every guard until it
returns. Each guard's `Drop` then spawns a detached task that runs the
decrement `UPDATE` (`server/src/database/mod.rs`), outside the 10-permit chunk
semaphore. A ~1.6 GiB NAR at the 64 KiB average chunk size is ~25,000 chunks.
At the observed 400-900 statements/s, releasing them takes 30-60 s, longer
than the acquire timeout, so requests queued behind them fail.

The 2026-12-19 hypothesis, one transaction per chunked upload, does not fit:
no long transactions appeared.

## Next evidence

- Attic's Tower tracing logs full URIs, including arbitrary query strings;
  don't enable it without a sanitized route-level alternative.
