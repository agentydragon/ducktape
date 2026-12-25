# Sampler stream lag, November 23, 2026

[Current metrics](../sampler/docs/metrics.md#provider-streams) · [Remeasurement](../plans/task_dag.md#central_sampler_stream_lag--let-the-journal-keep-up-with-buffered-provider-events)

Staging, UTC. Three intervals matter for diagnosis.

- **Completion to DONE.** Tabby finished 340 s before the Sampler recorded DONE.
  A wire timestamp starts at the Sampler read and misses earlier buffering.
- **Inside a read.** After two lock fixes, read-to-projection delay still had a median
  of 8.55 s across 156 Qwen deltas. A later controlled replay isolated the cost of renewing
  a lease separately for every chunk.
- **After DONE.** With snapshot reuse and lease coalescing, median DONE-to-result was
  27 ms over three calls. No corresponding end-to-end measurement. History delivery,
  browser paint and interference across Sessions remain unknown.

The samples predate [buffered SSE batching](https://github.com/agentydragon/ducktape/pull/23684)
and [joining ready wire bytes to an earlier batch](https://github.com/agentydragon/ducktape/pull/24215).

## Matching journal events

- **Chat Completions.** Replica tails of 10,000 entries for Qwen `c7c5ab39…`, 2,200 per
  other Session. Skip ≥30,000 stored bytes or >1 MB expanded. Within Session and attempt,
  match complete SSE data lines in wire records to parsed chunks by unique canonical JSON.
  Follow text and tool-argument deltas back by source sequence. Short windows select by
  projection time. Reads may precede the window.
- **Responses.** Within attempt, match complete SSE lines by provider sequence number.
  In two baseline Astra calls bytes already read took a median 1.88 s to reach a parsed
  record (102 matches, max 5.90 s, and 83 matches). Same clock throughout.
- **Adjacent pairs.** Require consecutive journal entries from the same read. Baseline
  below uses the first 1,000 History events of one Session.

| Sampler timestamp interval              | Observations | Median |    p90 |
| --------------------------------------- | -----------: | -----: | -----: |
| Parsed boundary to projected delta      |          228 |  26 ms |  68 ms |
| Projected delta to next parsed boundary |          196 | 221 ms | 374 ms |

These intervals use journal timestamps. Today's `sampler_wire_to_projection_seconds`
ends at commit. A terminal event's journal timestamp also differs from the parse time used
by `sampler_provider_completion_lag_seconds`.

## Staging before and after the lock fixes

`f0f83ce` → `3ce34c7` (both replicas Ready at 20:03). Two 49 s windows on the same
Qwen thread. Sample the primary every 100 ms, retaining empty snapshots in the repeat.
Concurrency and workload changed. The repeat included Qwen, Sol and Astra.
The comparison cannot isolate either fix.

| Staging observation                                   | Before, 18:29:32–18:30:21 UTC | After, 20:08:59.9–20:09:49.4 UTC |
| ----------------------------------------------------- | ----------------------------: | -------------------------------: |
| Sessions with counted journal entries                 |                             4 |                                3 |
| Counted entries, Qwen / all sessions                  |                     102 / 577 |                      602 / 1,582 |
| Parsed Qwen reasoning chunks / all parsed Qwen chunks |                       34 / 34 |                        198 / 198 |
| Qwen wire to projection, median / p95                 |             69.21 s / 87.08 s |                 8.55 s / 17.06 s |
| Matched Qwen deltas                                   |                            26 |                              156 |
| Other matched streams, median / p95                   |              5.88 s / 28.71 s |                  2.04 s / 4.36 s |
| Matched deltas from other streams                     |                            72 |                              203 |
| Snapshots with tuple or transaction-ID waiters        |                     496 / 496 |                          6 / 497 |
| Simultaneous waiters, median (range)                  |                     11 (7–14) |                          0 (0–1) |

Baseline maxima in this window were 91.46 s for Qwen and 30.55 s for other streams.
Longer Qwen tails use median / p95 (max).

- Before, 84 min, 2,311 deltas — 43.35 / 101.86 s (135.23 s).
- After, both endpoints in 20:03–20:10:27, 1,474 deltas — 6.24 / 14.36 s.

### Lock holders

18:29:31.636–18:30:21.041. Follow `pg_blocking_pids` from conversation-header waiters.
920 visible roots in 923 observations. 806 current or last statements fetched
`sampler_content` (686) or traversed recursive `sampler_context` (120).
Multiple waiters can count the same blocker. A last statement can include client waits.

Classify by caller-specific statements on the same backend PID and transaction start.
Most roots unclassified. No join to individual deltas.

- **15 interrupt transactions.** At `f0f83ce`, `internal/residentruntime/session/turn.go`
  polled every 50 ms. `internal/sessionstore/processes.go:PendingInterrupts` loaded the
  conversation under the owner lock. Two distinct blocked pairs later checked a live
  attempt for evidence append. [Wakeups](https://github.com/agentydragon/ducktape/pull/19409)
  subscribe before reading, recheck durable state on notification or reconnect and wake
  on foreground tools.
- **16 export transactions.** Checkpoint advances also loaded under lock.
  [Direct upsert](https://github.com/agentydragon/ducktape/pull/19412) uses the Session
  foreign key to enforce existence and `GREATEST` for monotonic cursors.

### Remaining delay within buffered reads

At `3ce34c7`, the 156 Qwen deltas came from four reads. For each delta, the fraction
of its delay after that read's first matched projection had median 93%.
`providers/chatcompletions/stream.go` waited for evidence and a progress hook that
locked and loaded the conversation and fetched the intent on each reasoning delta.

| Qwen interval within the sampler                                           | Pairs | Median |     p95 |
| -------------------------------------------------------------------------- | ----: | -----: | ------: |
| Wire read to parsed chunk                                                  |   156 | 8.53 s | 16.98 s |
| Parsed chunk to its projected delta                                        |   156 |  18 ms |   77 ms |
| Projected delta to next parsed chunk, consecutive entries in the same read |   127 | 206 ms |  359 ms |

**Primary transaction sample.** Poll `pg_stat_activity` ≥10 ms apart for 35 s.
Classify by live-attempt check or lease UPDATE. For each PID and transaction start,
observe idle after COMMIT. The baseline splits at COMMIT query start and ends at state change.

| Observed transaction | Count | Before COMMIT, median / p90 | Server COMMIT, median / p90 |
| -------------------- | ----: | --------------------------: | --------------------------: |
| Provider evidence    |    27 |             515 ms / 991 ms |           0.47 ms / 0.70 ms |
| Lease renewal        |     9 |             414 ms / 668 ms |           0.47 ms / 0.48 ms |

Repeat 20:11:30–20:12:05. Before COMMIT, median / p90 — renewals 208 / 265 ms (15),
evidence 48 / 88 ms (21). Both server COMMIT medians <0.5 ms. In the 49 s repeat,
25/39 renewal observations showed content fetch or recursive context lookup.

Polling favors long transactions and misses short statements. Pre-COMMIT includes locks,
round trips and client work. Server COMMIT excludes return transit. No per-delta join.
Do not add medians. Mimir primary block-device write time averaged 0.23 ms over 5 min
(48 h median / p95 of five-minute means 0.22 / 2.83 ms). Sampler CPU quota throttling
~9 ms total. Brief stalls remain possible.

## Provider completion versus journal

**Tabby.** Match token count and provider finish time within HTTP head to parsed
`[DONE]`. Tabby decode excludes prompt processing. Sampler effective rate spans head to DONE.
`created` stayed constant within each call. The table covers three matches after the lock fixes.

| Completion tokens | Tabby decode | Sampler head to DONE | Sampler effective rate |
| ----------------: | -----------: | -------------------: | ---------------------: |
|               220 |    177.4 t/s |                9.7 s |              22.57 t/s |
|             2,452 |    116.1 t/s |              186.6 s |              13.14 t/s |
|             4,384 |    108.5 t/s |              380.6 s |              11.52 t/s |

The 4,384-token call finished at 20:07:27, DONE at 20:13:07. Baseline six calls
1.27–2.92 t/s, including 1,632 tokens in 1,285.5 s at 1.27 t/s vs Tabby's 109.5 t/s.
One 2,566-token call between rollouts recorded 3.06 t/s.

**Responses.** Replica tails of 3,000 entries per Session with an attempt lease ending
since the 48 h cutoff. Select complete, unfragmented `provider/received` records for
`response.completed` within the window, <250 KB stored. Generation = `completed_at - created_at`,
lag = `Event.at - completed_at`. Different clocks, 1 s provider resolution. Biased toward
active Sessions, misses long or incomplete responses. Langfuse join empty. Baseline from the journal.

| Model | Sessions | Calls | Provider generation, median | Provider completion to journal, median | Completion to journal, p90 |
| ----- | -------: | ----: | --------------------------: | -------------------------------------: | -------------------------: |
| Astra |        4 |    18 |                        10 s |                                   47 s |                      328 s |
| Sol   |        2 |    10 |                         4 s |                                   82 s |                      230 s |

Calls started after 20:03 — Astra 61 s (one completion), Sol median 36 s (five, 20–78 s).

## Buffered replay on BuildBuddy

Sampler and PostgreSQL. Per revision, three trials × three concurrent Chat Completions
requests with 96 retained messages each (~498 KB prompt text). One verified
read per stream with 24 distinct Qwen-style reasoning deltas and terminal response.
Pooled journal median / p95 over 216 deltas, 207 adjacent pairs. For nine calls p95
is the maximum. Excludes generation, History delivery and browser rendering.

### Lease renewal

≥497,664 prompt bytes per request. Each wire read held 2,394 bytes.

| Revision                                                                                                       | Previous projection to next parsed chunk, same read | Wire read to projection | Parsed chunk to projection |
| -------------------------------------------------------------------------------------------------------------- | --------------------------------------------------: | ----------------------: | -------------------------: |
| [Separate renewal transaction](https://app.buildbuddy.io/invocation/4f4a8840-0f29-4f41-adf0-c1fc0935ec8f)      |                                        313 / 424 ms |         3.925 / 7.991 s |              8.6 / 50.8 ms |
| [Renew in the evidence transaction](https://app.buildbuddy.io/invocation/efd6d153-1c9a-41ad-bc15-6d6d72bbee99) |                                          23 / 94 ms |         0.410 / 1.867 s |             13.1 / 50.8 ms |
| [Also coalesce deadlines to 30 s](https://app.buildbuddy.io/invocation/d6e518ce-28ed-4054-8ae8-3b38f71fca86)   |                                       8.6 / 18.6 ms |         0.184 / 0.480 s |              4.8 / 11.2 ms |

[Renewal during evidence append](https://github.com/agentydragon/ducktape/pull/19438)
removed a load per chunk. Median gap fell 93%, per-trial medians 290–340 → 8–45 ms.
[30 s coalescing](https://github.com/agentydragon/ducktape/pull/19439) also skipped
same-bucket writes (7–13 ms). Overlap and variation limit attribution of the extra gain.

### Prepared conversation reuse

[Reuse decoded contexts](https://github.com/agentydragon/ducktape/pull/19459) through
dispatch and settlement for one fresh attempt. Separate workers. Parsed-to-projected
median also shifted 13 → 8 ms, so timings include run-to-run variation.

| Interval                                                              | [Separate loads](https://app.buildbuddy.io/invocation/499dbfb6-4958-421d-ae51-b03faf711214) | [Reused snapshot](https://app.buildbuddy.io/invocation/774a95ea-addd-4460-a01b-5641e3dc7d60) |
| --------------------------------------------------------------------- | ------------------------------------------------------------------------------------------: | -------------------------------------------------------------------------------------------: |
| Turn started to sampling dispatch                                     |                                                                             7.104 / 7.666 s |                                                                              3.688 / 4.024 s |
| Turn started to HTTP response head                                    |                                                                             7.685 / 7.937 s |                                                                              4.022 / 4.238 s |
| Parsed DONE to sampling result                                        |                                                                                429 / 487 ms |                                                                                   34 / 47 ms |
| Parsed DONE to completed turn                                         |                                                                             4.921 / 5.298 s |                                                                              2.933 / 3.451 s |
| Previous projection to next parsed chunk in the same read (207 pairs) |                                                                                  22 / 63 ms |                                                                                   15 / 46 ms |
| Wire read to projection (216 deltas)                                  |                                                                              583 / 1,415 ms |                                                                               312 / 1,026 ms |

From admission through runtime shutdown, recursive context reads 323 → 288, content
fetches 314 → 279, including scheduling and completion. The
[snapshot test](../sampler/internal/sessionstore/provider_attempt_snapshot_test.go)
makes a transcript-only blob unreadable after the initial read.

## Staging after snapshot reuse and lease coalescing

Same Qwen thread, first-attempt HTTP 200 calls with linked dispatch, head, parsed DONE
and result. Exclude handoffs. Both images renewed inside evidence writes.

- `7d58197`, 21:19:43–21:27:27. 48,402–52,640 prompt tokens (176–192 request records).
- `c32fe8c`, both replicas Ready 21:28:22, generation 8 claimed 21:29:07. Three calls
  21:29:09–21:31:01, 52,736–54,233 tokens (196–201 records). Snapshot reuse plus
  30 s coalescing. DONE to result 32, 27 and 21 ms. Concurrency varied.

| Journal interval                                                | 7d58197 median / max, n |     c32fe8c median / max, n |
| --------------------------------------------------------------- | ----------------------: | --------------------------: |
| Turn started to sampling dispatch                               |     2,055 / 2,112 ms, 2 |                 1,901 ms, 1 |
| Previous cell result to next sampling dispatch in the same turn |     2,028 / 3,254 ms, 6 |         1,115 / 1,126 ms, 2 |
| Sampling dispatch to recorded HTTP head                         |    1,059 / 13,277 ms, 8 |           872 / 1,030 ms, 3 |
| Parsed DONE to sampling result                                  |         234 / 324 ms, 8 |               27 / 32 ms, 3 |
| Parsed DONE to completed turn                                   |     2,277 / 2,819 ms, 3 | No completed turn in window |
