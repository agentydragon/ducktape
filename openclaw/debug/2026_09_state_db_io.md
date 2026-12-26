# Gateway I/O starvation: what reads the state databases, and what fills them

[Parked Public Coder](../../cluster/parked/public-coder-agent/README.md#paused),
pod `-stx9g`, OpenClaw 2026.8.1, 4 GiB, `local-path-ovh-hdd`.
Five-second health checks missed during severe I/O stalls. PSI avg10:
I/O some 24.60, full **24.58**, memory some 0.05, CPU some 0.20.
For exit 134 see [V8 heap retention](2026_09_session_store_copy_leak.md).

## Two consumers

### 1. Repeated verifier startup

`startOpenClawDatabaseIntegrityVerifier` in `server-start` forks
`dist/state/openclaw-database-verify.worker.js`. It copies agent databases
to overlay `~/.cache/openclaw/openclaw-sqlite-readonly-<pid>-XXXXXX/database.sqlite`
and scans the copies.

- At 17 min, 2.25 GiB read from state PVC (`8:16`), 1.59 GiB written
  to node root (`8:0`), 1.49 GiB in cache. At 35 min, 2.72 GiB read and
  writes flat after 27 min of scanning. Completion before abort unknown.
- Startup scheduled the first pass at five minutes. Aborts every ~2h50m
  and Flux rollouts every 1.5–8 h repeatedly triggered that pass before
  the default daily interval.

### 2. The gateway main thread, synchronously

```text
20,255 pread()/s, mean 4,093 B   (= SQLite page size)
rchar 27.3 GB / 24 min           read_bytes 9.0 GB
tid 7 (main): 258 s CPU, state R
libuv threadpool threads:        ~1 s CPU each
```

83 MB/s of logical page traffic against a 2.1 GB working set. Most is served from
page cache, but each page still costs a syscall and a B-tree step **on the event
loop thread** — so the gateway is blocked, not merely slow. Page cache confirms
scanning rather than a hot set:

```text
workingset_refault_file 2,396,558   (~9.8 GB re-read after eviction)
inactive_file 1312 MiB   active_file 3.2 MiB
```

OpenClaw names the callers itself, 64 times as `slow SQLite transaction hold`
(`sqlite/transaction`, threshold 1000 ms):

```jsonl
{"async":false,"database":".../coder/.../openclaw-agent.sqlite","elapsedMs":1188,"operation":"agent.write"}
{"async":false,"database":".../haku_console_tpm/.../openclaw-agent.sqlite","elapsedMs":5128,"operation":"agent.write"}
{"async":false,"database":".../haku_console_tpm/.../openclaw-agent.sqlite","elapsedMs":2771,"operation":"session transcript fenced read"}
```

plus unattributed holds at 11,266 ms and 31,869 ms, and RPC timings
`system-prompt 34242ms`, `sessions.subscribe 18002ms`, `sessions.diff 7055ms`,
`sessions.list 3588ms`, `system.info 4310ms`.

## What fills the databases

`dbstat`, exact. **`freelist_count` is 0 on both agent databases** — none of this
is unreclaimed deleted space, so `VACUUM` returns nothing.

`agents/coder/agent/openclaw-agent.sqlite`, 1533.2 MiB:

| object                                    |    MiB | share |
| ----------------------------------------- | -----: | ----: |
| `transcript_events`                       |  652.1 | 42.5% |
| `memory_embedding_cache`                  |  343.8 | 22.4% |
| `memory_index_chunks`                     |  297.4 | 19.4% |
| `memory_index_chunks_vec_vector_chunks00` |   90.1 |  5.9% |
| `session_nodes`                           |   24.5 |  1.6% |
| `memory_index_chunks_fts_content`         |   17.5 |  1.1% |
| ~60 further objects                       | <16 ea |   ~7% |

Measured column averages over the most recent 200 rows:

```text
transcript_events        120,201 rows   event_json  avg  5,745 B
memory_embedding_cache    10,551 rows   embedding   avg 32,293 B
memory_index_chunks        9,069 rows   text 1,464 B, embedding avg 32,288 B
session_nodes                386 rows   entry_json  avg 64,209 B
```

**Every embedding is stored three times, twice as JSON text.** 32 KB per vector
against 4.2 KB for the same vector in sqlite-vec's packed
`memory_index_chunks_vec_vector_chunks00` — an array of decimal floats at roughly
8x the binary form, held both in `memory_index_chunks.embedding` and again in
`memory_embedding_cache.embedding`. Together ~624 MiB, **41% of the file**,
duplicating a 90 MiB index.

`transcript_events` is the other 42%: every message, tool call and tool result the
agent has emitted, ~5.7 KB each, with nothing pruning it.

`session_nodes` ties back to the heap leak: 386 rows of 64 KB `entry_json` is
precisely the object the AsyncLocalStorage retention pins, 24 MiB of JSON
inflating to the ~32 MiB live session store that is then duplicated per run.

`state/openclaw.sqlite`, 96.3 MiB: `audit_events` 44.3 MiB plus **nine indexes on
that one table** totalling 38.5 MiB — 86% of the database.
`agents/haku_console_tpm/...`, 458.3 MiB: same shape (`transcript_events` 162.2,
`memory_embedding_cache` 88.9, `memory_index_chunks` 83.6,
`trajectory_runtime_events` 40.2, vec store 40.1).

## Turning the verifier off

`OPENCLAW_AGENT_DB_STARTUP_INTEGRITY_CHECK=none` only gates agent maintenance.
Upstream 2026.8.1 had no production verifier switch. `minimalTestGateway`
requires Vitest and disables unrelated services. Targets come from
`resolveOpenClawStateSqlitePath` and `listOpenClawRegisteredAgentDatabases`.

The [downstream patch](../patches/openclaw-2026.9.5-dist.patch) adds
`OPENCLAW_DATABASE_VERIFY=on|off` (default on) and positive integer
`OPENCLAW_DATABASE_VERIFY_INTERVAL_MS` (default 24 h). Off skips the initial
schedule **and loses automatic corruption quarantine**. Check the actual
image includes the patch. [Public Coder’s template](../../cluster/cdk8s/public_coder/app.py)
opts out. The Haku spike kept the default.

First patched pod (`devel-20260911085124-03daf89`), past the five-minute trigger:

|                                  | before, ~20 min | after, 13.5 min |
| -------------------------------- | --------------: | --------------: |
| `io.pressure full avg10`         |           24.58 |        **2.43** |
| device `8:16` read since start   |         9.79 GB |         375 MiB |
| device `8:0` written since start |         1.91 GB |         194 MiB |
| gateway `read_bytes`             |          9.0 GB |         432 MiB |
| gateway read syscalls/s          |          20,255 |           2,383 |
| `~/.cache/openclaw`              |        1.49 GiB |           empty |
| verify worker process            |         pid 290 |          absent |

Only `tini` and gateway remained. The disable log and empty cache past the
trigger confirmed the gate. Workload and pod ages differed, so the drop in
main-thread traffic cannot be attributed entirely to removing contention.

## Still to watch

On revival, remeasure exit 134 cadence against the heap snapshots. After an
hour compare `io.pressure full avg300`, `sessions.*` and `system-prompt` latency
and synchronous reads. Track `PRAGMA page_count` alongside transcripts and
embedding growth. Check integrity offline before trusting a restore.

## Measuring this again

The measured image had Node’s `node:sqlite` with `dbstat`, no `sqlite3` CLI.

- Full `dbstat` outlasted the ~90 s exec gateway timeout (504). Run detached
  and collect results separately.
- **`pread(2)` does not move the file offset**, so sampling `/proc/<pid>/fdinfo`
  positions cannot localize SQLite reads — every fd sits at `pos=0` no matter how
  hard it is being read. Use `/proc/<pid>/io` (`rchar` vs `read_bytes`, `syscr`)
  and the per-thread CPU split instead.
- **`--report-on-signal` yields an empty `javascriptStack`** when the main thread
  is inside native code, which is exactly when you want it. The report's `libuv`
  handle census is still useful (88 `fs_event` watchers here).
- `MAX(rowid)` is a cheap row-count proxy, but FTS5 shadow `_data` tables use
  structured rowids, so theirs read as absurd values (e.g. 3.16e12).
