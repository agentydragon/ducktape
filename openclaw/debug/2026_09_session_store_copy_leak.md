# Gateway heap exhaustion: per-run session stores retained via AsyncLocalStorage

[Public Coder](../../cluster/parked/public-coder-agent/README.md#paused),
OpenClaw 2026.8.1. The gateway aborted every ~2h50m with exit **134**.
V8 reached its heap limit. The cgroup recorded no OOM kills.
Recheck on revival before attributing a new failure to this path.

```text
[7:0x...] 10200039 ms: Scavenge 2032.0 (2085.5) -> 2031.9 (2086.8) MB,
          (average mu = 0.139, current mu = 0.072) allocation failure;
FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory
```

`mu = 0.139` means ~86% of wall-clock was spent in GC reclaiming almost nothing.

## Duplicate session stores across runs

Two heap snapshots of one pod, at 8 and 63 minutes:

|                                                    | 8 min        | 63 min        | delta          |
| -------------------------------------------------- | ------------ | ------------- | -------------- |
| Heap, live objects                                 | 588.4 MiB    | 790.5 MiB     | +202.1 MiB     |
| Retained objects                                   | 5,284,586    | 7,466,845     | +2,182,259     |
| Distinct session keys, all stores                  | 477          | 479           | +2             |
| `coder` stores, ~32.2 MiB each (386 keys)          | 1            | 4             | +3             |
| `haku_console_tpm` stores, ~5.3 MiB each (91 keys) | 2            | 3             | +1             |
| **Retained by all stores**                         | **42.7 MiB** | **145.0 MiB** | **+102.3 MiB** |

The new stores had near-identical key sets.

```text
12931827 vs 13332873:  |A|=386  |B|=386  shared=386
13332873 vs 13614619:  |A|=386  |B|=386  shared=386
 5303393 vs 12647641:  |A|=91   |B|=91   shared=90
```

Four new stores account for **102.3 MiB of the 202.1 MiB** of heap growth,
roughly 51%, at about one every 14 minutes. Each is pinned by a different async
resource:

| Store                       | 8 min    | 63 min   | pinned by      |
| --------------------------- | -------- | -------- | -------------- |
| `3573141` coder             | 32.1 MiB | 32.2 MiB | `FSEvent`      |
| `12931827` coder            | --       | 32.2 MiB | `Promise`      |
| `13332873` coder            | --       | 32.3 MiB | `Timeout`      |
| `13614619` coder            | --       | 32.2 MiB | `FSReqPromise` |
| `6922245` haku_console_tpm  | 5.4 MiB  | 5.5 MiB  | `Timeout`      |
| `5303393` haku_console_tpm  | 5.2 MiB  | 5.3 MiB  | `FSEvent`      |
| `12647641` haku_console_tpm | --       | 5.3 MiB  | `FSEvent`      |

The remaining ~100 MiB is in `system / Context` blobs (109.8 -> 185.1 MiB) and
two new `closure finish` blobs (60.6 MiB). Plausibly this leak's scaffolding, but
**not established**: they are distinct blobs in the dominator tree, not
containers of the stores.

## The retention path, and the call site

Heap snapshots showed the same retaining path across async resources.

```text
<async resource> --<symbol kResourceStore>--> Object
   --beforeDispatch--> closure beforeDispatch
   --context--> system / Context
   --activeSessionStore--> Object (32.2 MiB)
```

In the measured bundle, inspect these upstream sites:

- `src/agents/prepared-model-runtime-generation-scope.ts` defines
  `preparedModelRuntimePluginGenerationScope`, a singleton `AsyncLocalStorage`.
  `withPreparedModelRuntimePluginGenerationScope` stores a `borrowSnapshot`
  closure, inherited for the same generation. Descendant timers, watchers
  and promises can keep the run context reachable.
- `src/agents/agent-runner-memory.ts` binds `activeSessionStore` to
  `params.sessionStore ?? {}`. Each run can retain its own materialized map.
  Compare `runOutsidePreparedModelRuntimePluginGenerationScope` (queue drains
  exit the scope) against completion and resources already created inside it.

The path establishes retention, leaving the cause open. Total
`kResourceStore` pins fell 96,666 → 85,164 (Promise 90,178 → 82,030).

## Where the container's memory actually goes

Fresh process under a 4 GiB limit:

|                                                | at 7 min                             | at 15 min      |
| ---------------------------------------------- | ------------------------------------ | -------------- |
| `slab_reclaimable` — kernel dentry/inode cache | --                                   | **2277.1 MiB** |
| `anon` — the process                           | 1448 MiB                             | 994.2 MiB      |
| `file` — page cache                            | 1570 MiB                             | 780.7 MiB      |
| node RSS                                       | 1488 MiB                             | 998 MiB        |
| V8 heap                                        | 1000 MiB committed, **415 MiB live** | --             |
| glibc `brk` arena                              | 78.8 MiB                             | 77.4 MiB       |

At 15 minutes reclaimable slab alone exceeded half the limit. Another pod
showed only 19.7 MiB slab, 1543 MiB anonymous and 1315 MiB file memory.
At 4095/4096 MiB, `memory.events` recorded `max 12182`, `oom_kill 0`.
Use `memory.stat` per incident. Investigate missed health probes separately
via [I/O pressure](2026_09_state_db_io.md).

## Why one store costs 32 MiB

It holds **386 sessions**, restored from the SQLite state database at startup,
including every `agent:coder:cron:<uuid>:run:<uuid>` ever executed, each with
`compactionCheckpoints`. `openclaw.json5` exposes no retention or pruning knob.
That sets the floor and multiplies every leaked store.

`session_nodes` is where they come from: 386 rows whose `entry_json` averages
64,209 bytes, 24.5 MiB on disk, inflating to ~32 MiB of live JS objects.

## Not established

- Why the copies outlive their run — whether the scope is never exited, or
  exited but already captured. The fix hinges on this.
- Whether the remaining ~49% of heap growth is the same leak's scaffolding.
- Whether upstream fixed this version’s behavior. The September search
  found [#13758](https://github.com/openclaw/openclaw/issues/13758) for
  2026.2.3-1 without a root cause.

## Measuring this again

Before sending SIGPWR, **verify** `--heapsnapshot-signal=SIGPWR` in the
running gateway’s `NODE_OPTIONS`, `tini` forwarding and writable `/diag` space.
Without the handler SIGPWR terminates the gateway. The [image](../default.nix)
also requests one near-limit snapshot and a fatal report. SIGUSR2 requests
a diagnostic report.

- **Snapshots are not free.** Serialising one added ~390 MiB of native RSS that
  Node did not return; two left a 1523 MiB `brk` arena where a never-snapshotted
  pod under the same load has 78 MiB. Budget for it near a ceiling.
- **Do not parse a snapshot inside the pod.** It needs multiple GiB and would
  OOMKill the gateway under study. Copy it out and analyse elsewhere.
- With exec access but no `tar`, stream the file with `cat`. Keep heap dumps
  private. They contain session data.
- Reading a snapshot into a JS string caps out at V8's ~536M characters. Parse
  from a `Buffer`.
- Constructor/self-size aggregation cannot answer this: every top constructor is
  an anonymous `Object`, `Array` or closure `Context`. It takes a dominator tree
  for retained sizes, and a key-set comparison to tell duplicate stores from
  distinct data.
- The gateway bundle ships unminified at
  `/nix/store/*openclaw-gateway-*/lib/openclaw/dist/`, as thousands of small
  chunks with readable names. `grep -l` over `dist/*.js` finds a symbol in
  seconds; a recursive grep on an HDD-backed node times out.
