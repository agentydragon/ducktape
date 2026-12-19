# Sampler storage after the transcript and request migrations

Staging, December 18 UTC. The early snapshots follow Goose migrations 0055–0057. The original 57 ran on retry.
The [online replacement](https://github.com/agentydragon/ducktape/pull/26190) skipped the
completed version on both replicas. This deployment does not measure its backfill speed.

## Where the bytes are

At 06:26 the read replica reported 66.8 GiB for `central_sampler`. Figures below use
`pg_total_relation_size`, including indexes, TOAST and reusable space. They are
allocations, not estimates of how much disk a delete will return.

| Relation                    |     MiB | What lives there                                                        |
| --------------------------- | ------: | ----------------------------------------------------------------------- |
| Event blocks                |  51,971 | Packed journal, including parsed evidence and derived observations      |
| Intents                     |  12,623 | All effects, their inputs, outcomes and provider control fields         |
| Content                     |   1,905 | Shared immutable native values, profiles and source wrappers            |
| Context                     |     683 | Immutable prefix nodes shared by transcript, active and frozen contexts |
| Request recipes             |     370 | Frozen input and immutable references shared by some retries            |
| Model requests              |     129 | Old position and reference storage, duplicated by attempts and recipes  |
| Transcript records          |     129 | Original occurrence ordinals                                            |
| Provider attempts           |     114 | Retry, settlement and request links                                     |
| Archived calls / tool calls | 37 / 35 | Duplicate provenance indexes during the writer transition               |

A separate 02:15 snapshot checked all 656,657 transcript occurrences, 150,241 archive
links and 218,602 attempts. No missing links, inconsistent heads, input mismatches or
unvalidated constraints surfaced. Of 1,889 retries, 1,293 reused the predecessor's recipe.
The other 596 had different inputs. A model step alone cannot identify the frozen input.

## Provider control cutover

At 22:48 UTC the staging read replica had applied Sampler migration 0065. A repeatable-read
join from 237,012 attempts to their intents, steps and recipes found no missing or duplicate
inputs. The intent's conversation matched the attempt and its effect kind matched the step.
No attempt exceeded its step budget. There were 2,160 retries and 877 host-loss suppressions. All Sampler constraints
were validated. The old request and archived-call tables, recipe work queues, provider intent
columns and temporary writer views were gone.

An attempt had a saved retry budget if and only if it had a successor. For 519 that budget
differed from the current step budget. Reading the step alone would change historical results.
Of 235,508 recipes, 292 had all four typed route fields and the rest had none. This measures
the new writer before the route backfill.

In separate read-only transactions the detached HTTP body tables were empty. Sampler
allocated 2,301,952 bytes and History (migration 0036) allocated 339,574,784 bytes
including indexes and TOAST. These checks say nothing about bodies inside journal entries.

At 23:04 UTC the replica reported 69.18 GiB for the database. Event blocks (52.79 GiB)
and intents (12.66 GiB) accounted for 94.6% of it. Their TOAST relations including indexes
alone accounted for 61.66 GiB. Content occupied 1,993 MiB, contexts 720 MiB, recipes
392 MiB, transcript records 135 MiB, attempts 115 MiB, steps 47 MiB and tool calls 37 MiB.
Use `pg_database_size` for the denominator and `pg_total_relation_size` for each table
and its TOAST breakdown. The totals already include TOAST. The snapshots include new
traffic and space PostgreSQL can reuse. Their difference cannot measure migration savings.

## Evidence by API

Sum `pg_column_size` separately for each datum, grouping provider intents by conversation
API and effect kind. Count a recipe once via its model step. The two snapshots were taken
minutes apart. These totals exclude index and tuple overhead. The request JSON encodes
the recipe input, not a second copy of the rendered HTTP request.

| API                | Attempts incl. compaction | Intent inputs (bytes) | Recipe inputs (bytes) | Intent results (bytes) | Result JSON text (bytes) |
| ------------------ | ------------------------: | --------------------: | --------------------: | ---------------------: | -----------------------: |
| Responses          |                   216,863 |           242,415,115 |           236,240,439 |          6,192,355,272 |           19,659,690,635 |
| Chat Completions   |                     8,767 |             7,363,466 |             7,327,943 |              2,301,896 |                2,901,227 |
| Anthropic Messages |                       976 |               833,933 |               834,213 |              4,164,601 |                4,487,208 |

Responses sampling accounted for 6,094,406,453 stored bytes of settled results without
an explicit status. Compaction accounted for another 97,287,457 in that group. Keep
abandonment, interruption and unknown effects distinct from success. The grouping includes
open attempts in the denominator, with no result bytes. It excludes non-provider effects.

For each API, take the Session with the highest cursor. Read 6,000 entries ending 300
positions behind its head from ordinary rows and APB v1 blocks in both databases. Match
by cursor and SHA-256 of the decompressed EventEntry. All 18,000 sampled entries matched.
These windows cannot establish whole-journal coverage.

| API                | Logical EventEntry bytes | Sampler packed + loose bytes | History packed + loose bytes | Sampler / History PostgreSQL datum bytes |
| ------------------ | -----------------------: | ---------------------------: | ---------------------------: | ---------------------------------------: |
| Responses          |                9,144,162 |                    1,784,887 |                    1,574,660 |                    1,784,903 / 1,575,258 |
| Chat Completions   |                3,252,495 |                      519,093 |                      543,860 |                        519,189 / 542,848 |
| Anthropic Messages |               14,118,549 |                    2,676,850 |                    2,729,866 |                    2,676,854 / 2,730,293 |

Logical bytes include only the exact window. The other columns include the entire
intersecting blocks, including up to 88,592 logical bytes outside a window. They also
include unrelated events. Shared compression makes an exact physical cost per event
undefined without repacking.

Group boundary fragments by Session and correlation ID. Keep attempts with both dispatch
and result, and match to the intent ID. These 32 samples had no retries or explicit
failure statuses. The totals below are payload bytes per group, **in each journal**,
excluding the envelope. The last column is the separate intent datum.

| API                | Complete attempts | Dispatch | Parsed stream | HTTP metadata |  Result | Stored intent result |
| ------------------ | ----------------: | -------: | ------------: | ------------: | ------: | -------------------: |
| Responses          |                 8 |    3,296 |       993,689 |           752 | 224,497 |              138,631 |
| Chat Completions   |                 1 |      333 |       233,162 |            94 |     253 |                  257 |
| Anthropic Messages |                23 |    9,660 |       229,551 |         2,806 |  65,590 |               57,678 |

Responses recorded no wire entries in this window. Historical wire entries in the other
two windows had no body bytes for these complete attempts. A sampled Chat Completions
result is small because it contains ID, finish reason and usage. The parsed chunks and
assembled assistant message carry the output. Anthropic retains an assembled message
and metadata. Responses retains the terminal object, including echoed fields, in
addition to the parsed terminal event and native output items.

## Readers and lifetimes

- [Dispatch and retry](../sampler/internal/sessionstore/content_request.go) need an
  immutable profile, source/context heads, ordered prefix and suffix, projection key and
  actual attempt lineage. Keep the roots through retry, host loss, route checks and
  any promised inspection window. Do not merge inputs across a fresh preparation.
- [Continuation](../sampler/docs/continuation_storage.md) needs native items, call
  encodings, signed blocks, source links and adopted replacements even with History
  offline. Count shared content once. Summing references through every request would
  overstate independent bytes. Compaction alone does not authorize deletion.
- [RecordBatch](../sampler/internal/sessionstore/provider_evidence.go) commits complete
  parsed events and their projections together. Keep their order and source links
  through export and History replay. A broken stream leaves the committed prefix and
  failure evidence. It cannot recover incomplete SSE bytes or prove a missing outcome.
  History must answer inspection and replay without contacting Sampler.
- [Finish readback](../sampler/internal/sessionstore/provider_recovery.go) distinguishes
  unresolved work using result presence under the owner fence. Never clear a completed
  result to SQL NULL. Keep settlement, retry ancestry, usage, status and correlation
  independently of diagnostic expiry. Unknown effects never authorize replay.
- [Trace coverage](../plans/storage_representations.md#restore-archive-headroom) varies by
  route and trace lifetime. A request rejected before the gateway or an expired trace
  cannot back durable evidence. Keep trace links optional and access-controlled.

Prioritize a smaller Responses settlement record. Compare the existing body with
typed outcomes and references to immutable items in the **same** store. Preserve
partial streams, signed native bytes, immutable History reads and crash recovery.
Repack representative blocks to measure savings before changing the evidence contract.
The measurements do not establish a safe expiry for parsed events or completed intents.

## Time and WAL

Two 45-minute Mimir windows on December 18, after bounded transcript reads landed.
The first precedes the schema rollout and the second follows it. Use increases of
`cnpg_sampler_wal_bytes_total` by database and the separate cluster WAL counter.
For p99, sum the rates of the phase histogram buckets by phase and upper bound before
applying `histogram_quantile`.

| Measurement                            | 00:25–01:10 UTC | 05:35–06:20 UTC |
| -------------------------------------- | --------------: | --------------: |
| Sampler / History attributed WAL (MiB) |     842 / 1,393 |   1,407 / 3,316 |
| Cluster WAL (MiB)                      |           3,573 |           7,781 |
| WAL samples / resets for Sampler       |          45 / 0 |          39 / 0 |
| Context fetches, approximate           |              87 |              82 |
| Content fetch p50 / p99 (ms)           |       183 / 858 |     261 / 1,270 |
| Restore p50 / p99 (ms)                 |        43 / 163 |        61 / 445 |
| Conversation lock p50 / p99 (ms)       |         5 / 244 |         8 / 306 |
| Provider evidence transaction p99 (ms) |             261 |             294 |

Both windows include History cleanup. The later window also has scrape gaps and
about 128,000 conversation lock observations versus 73,000 earlier. The WAL
attribution excludes untracked statements and background work. Neither the WAL change
nor the p99 differences isolate the cost of the schema. Use the following window without cleanup traffic as a separate control.

### Between the History scan and its retry

From 22:21 to 22:46 UTC neither cleanup Job was writing. Both serving fleets stayed ready.
Mimir had 25 samples per WAL byte counter from one primary with no observed resets.
Use 25-minute counter increases per series before aggregation. PostgreSQL generated about
195.4 MiB of WAL (469 MiB/h) over five timed checkpoints and no requested checkpoints.
Statements accounted for 187.6 MiB, including 95.3 MiB for Notifications, 41.8 MiB for
History and 36.9 MiB for Sampler. The remaining 7.8 MiB includes work outside tracked
statements. Counter samples alone cannot rule out statement eviction.

History received about 55,732 new Sampler cursors in 680 appends, or 82 per append, and
106 Runner cursors. Across writers, History inserted about 6,396 ordinary rows and later
packing deleted about 5,994 rows. The two sets need not overlap. Of the packing decisions,
41% had too few total or fresh entries. Divide the sum of the `partial_below_half_target`
and `partial_too_few_fresh` increases by all `agentplane_history_pack_cuts_total` increases.
Export backlog peaked at 8,893 entries and ended at 3,177. The mix and backlog matter
when comparing append sizes. This short window does not isolate a batching change.

### Statement deltas

Two primary `pg_stat_statements` snapshots at 06:34:44 and 06:42:15 UTC had the same
reset timestamp. Group top-level statements for `central_sampler` by SQL operation and
target table. Subtract counters before dividing execution time by calls. The groups
below are selected statement shapes. Time excludes network, decoding and transaction
commit. The short interval cannot establish a daily growth rate.

| Operation                     | Calls |    Rows | Mean execution (ms) | Attributed WAL (MiB) |
| ----------------------------- | ----: | ------: | ------------------: | -------------------: |
| Pack journal                  | 1,978 |  36,246 |                0.47 |                48.51 |
| Insert intent                 | 2,400 |   2,400 |                0.48 |                31.78 |
| Append ordinary journal entry | 7,995 |   7,995 |                0.28 |                30.25 |
| Update intent                 | 4,648 |   4,648 |                0.28 |                 9.28 |
| Persist content               |   508 |   1,314 |                0.22 |                 8.34 |
| Attach request                |   234 |     234 |                0.93 |                 3.21 |
| Archive call                  |   441 |     214 |                0.43 |                 1.20 |
| Recursive context reads       |   246 | 197,176 |               17.25 |                 0.00 |
| Batched content reads         | 1,137 | 201,454 |                6.45 |                 1.36 |
| Read recipe                   |   789 |     468 |                0.22 |                 0.10 |
| Read attempt                  | 3,746 |   3,746 |                0.12 |                 0.10 |

The two journal write groups accounted for 78.76 of 161.13 MiB of attributed WAL.
The intent groups added 41.06 MiB. The request cutover alone cannot address most of
this traffic. Preserve the separate batching experiment and result-size comparison.

## Restore and recovery rollout

Both staging replicas ran [#26082](https://github.com/agentydragon/ducktape/pull/26082)
by December 17 at 23:52 UTC (`09512b7`) and ran `ee32fc8` by December 18 at 00:03.
Compare two 90-minute Mimir windows using the phase histograms above. Round counter
increases to whole observations. The baseline ran `3817f6f`. The second window spans
multiple restarts and includes the beginning of the next schema rollout.

| UTC window          | Fetches | Reference p99 |  Fetch p50 / p99 | Restore p99 | Conversation lock p99 |
| ------------------- | ------: | ------------: | ---------------: | ----------: | --------------------: |
| Dec 17, 22:01–23:31 |     143 |        2.45 s | 4.63 s / 19.90 s |      4.83 s |                281 ms |
| Dec 18, 00:04–01:34 |     201 |        0.51 s |  0.16 s / 5.04 s |      1.01 s |                198 ms |

Execution accounted for about 105 then 73 fetches, reads for 23 then 84. The histograms
combine initial restores before the first boundary write and later restores. They cannot
isolate those cohorts or establish causality. The lock phase times acquisition and the
locking query. It does not measure how long the transaction kept the lock.

Five slow `sampler.next_command` restores in the first 16 minutes of `ee32fc8` fetched
11,604–95,371 rows in 48–376 queries, with 16.2–105.2 MB of payload. Verification took
464–2,568 ms within those fetches. The restore phase includes native decoding, reference
expansion and assembly. All 71 dashboard query evaluations returned data in Mimir.
A separate Tempo search found five sampler transaction traces, including a 1,423 ms
`sampler.finish`. These checks establish telemetry coverage for the sampled operations.

During the second window at most one Session awaited its first successful turn after
automatic recovery. Its oldest observed wait was 2,725 s and the gauge returned to zero.
The blocked gauge briefly reached four between 01:34 and 02:34. From 02:34 to 03:10,
including the [online migration release](https://github.com/agentydragon/ducktape/pull/26190)
on both replicas by 02:53, the maximum was three and no Session awaited recovery.
Across these windows the counters showed no new repeated recoveries or failures recording
execution failure or reconciling host loss. This includes deadline failures. Take the
maximum across replicas for the shared gauges and repeated recovery counter.

At 06:57 UTC the read replica had three blocked Sessions out of 151. All three were
stopped, with no active turn, pending intent or native recovery wait. Gauge values alone
cannot identify the temporary fourth block or explain the historical ones. No effect
was replayed. The [December 17 lock waits](../sampler/debug/code_mode_host_loss/README.md)
predate bounded transcript reads. The [locked reads follow-up](../plans/task_dag.md#sampler_read_locks--shorten-locked-reads)
needs a current example of a fetch delaying a competing transaction on the same conversation.

At 23:04 UTC the three blocked Sessions were stopped with no pending intent, active turn,
active command or live lease. The one Session awaiting its first successful turn for
13 h 23 min was unblocked, with none of those four signs of activity. The preceding
14 hours of Mimir counters showed no repeat recovery or failed recovery operation.
The wait marker alone does not establish a stuck execution.
