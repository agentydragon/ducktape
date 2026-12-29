# Central sampler metrics

The sampler exports cumulative OTLP metrics every 10 seconds through Alloy.
Use rates over several minutes for histograms and counters. Sum in-memory
provider queues across replicas and take the maximum age. Use the maximum for
shared History export gauges. Series identify service instances.
They carry no session, request, or model identifiers.

Start with [Services](https://grafana.allegedly.works/d/agentplane-services) for
deployment availability and resource use. Follow the header links to
[Sampler](https://grafana.allegedly.works/d/agentplane) for provider latency and
export backlog, [Go runtime](https://grafana.allegedly.works/d/agentplane-go-runtime)
for memory, goroutines and garbage collection of every Agentplane service,
[PostgreSQL](https://grafana.allegedly.works/d/agentplane-postgres)
for cluster-wide WAL and archiving, or
[GitHub Observer](https://grafana.allegedly.works/d/agentplane-github-observer)
for delivery and API budgets. The links preserve the time range.

## Provider streams

These instruments cover Responses, Chat Completions and Anthropic Messages
streams with evidence recording enabled.
The names below use Prometheus unit and counter suffixes.

- For Responses only, `sampler_provider_generation_seconds` measures the difference between
  completed_at and created_at. `sampler_provider_completion_lag_seconds` measures
  wall time from completed_at until the sampler parses response.completed.
  Missing or invalid timestamp pairs are omitted. Clock skew and timestamp
  precision affect lag. Negative lag samples are omitted.
- `sampler_pending_provider_events` and `sampler_oldest_unpersisted_event_age_seconds`
  cover complete data-bearing SSE frames already read from the response body
  through successful evidence persistence. Pending frames disappear when a stream
  exits, including on failure. Partial frames and unread network data are invisible.
  On a Responses WebSocket each message is one event, pending once the parser takes
  it; messages queued behind an evidence write are not yet counted.
- `sampler_provider_events_total` counts stages received, parsed and persisted.
  A failed stream can leave a permanent difference between cumulative counts.
- `sampler_wire_to_projection_seconds` runs from the read containing the final SSE
  delimiter, or from a WebSocket message's read, to commit of the event and its
  observations. Only events with observations contribute. This includes earlier
  work from the same read.
- `sampler_terminal_wire_reads` and `sampler_terminal_first_read_to_commit_seconds`
  count the reads that delivered the terminal event and time its first read
  through commit. A WebSocket message is always one read.

## Storage and dispatch

- `sampler_evidence_transaction_seconds` covers provider evidence writes across
  protocols by outcome (ok or error). `sampler_evidence_batch_size` counts provider
  observations per successful transaction. HTTP response metadata commits separately.
  One transport read can overlap a parsed batch write without creating another transaction.
- `sampler_evidence_phase_seconds` splits writes by phase. begin_and_name includes
  pool acquisition, BEGIN and transaction naming. owner_lock includes the header
  query. attempt_and_session combines the DB-clock lease check and optional renewal
  with the narrow session-state lock/read. append includes journal writes and
  observation handling. commit includes
  transaction teardown. journal_seal measures individual sealing attempts across
  **all** journal writes and overlaps append. Do not sum these histograms.
- `sampler_context_transaction_phase_seconds` measures selected phases of sampler
  Store transactions by `operation_group` and final `outcome` (`ok` or `error`).
  Each attempted phase contributes one sample per transaction, including on
  cancellation. It sums repeated work, such as reading both the transcript
  and the active context.
  - `conversation_lock` and `session_lock` time the shared row-locking reads and scans.
    Use PostgreSQL's lock-wait records to confirm how much of that time was a wait.
  - `context_refs` covers the recursive context prefix query, row transfer and
    chain validation.
  - `context_content_fetch` covers content row queries, transfer and integrity
    verification. Reads served by the transaction's content cache contribute no
    fetch time. Slow transaction logs include the attempted content query count
    (`context_content_queries`), scanned rows (`context_content_rows`) and their
    payload bytes before decoding (`context_content_payload_bytes`, excluding wire
    overhead). `context_content_verify_ms` is the subset of fetch time spent
    canonicalizing JSON and checking hashes. The remainder includes SQL, transfer,
    driver decoding, scanning and cache insertion. It does not isolate disk I/O.
  - `context_restore` covers the remaining reconstruction, including reference
    expansion, native record decoding and context assembly. Turn checkpoint hits
    skip all three reconstruction phases.

  The phases do not overlap. They cover part of each transaction, excluding pool
  acquisition, transaction setup and teardown, and other SQL or work. Use
  `sum by (operation_group, phase) (rate(sampler_context_transaction_phase_seconds_sum[5m]))`
  for aggregate seconds per second of measured work. Compare individual slow
  transactions using the same fields in the
  [transaction log](blocked_session_recovery.md#investigate-a-postgresql-lock-wait).

- `sampler_sampling_result_to_cell_dispatch_seconds` and
  `sampler_cell_result_to_sampling_dispatch_seconds` pair adjacent result and
  dispatch boundaries within a driver turn. They measure from a committed
  result boundary to the next opposite dispatch boundary. Timestamps are taken
  at journal recording. A newer result or same-side dispatch clears the pending
  pair.
- `sampler_handoff_to_request_seconds` measures from a ready result before
  persistence through the first matching transport start, immediately before the
  provider HTTP call or the host frame write. Compare by `direction` and
  `commit_path` (shared or separate). `sampler_handoff_pairs_total` counts
  paired, superseded, interrupted and missing endpoints by outcome.
- `sampler_shared_handoff_phase_seconds` splits that full interval for a shared
  commit. Both directions use the sampler's own clock. Only the first matching
  send publishes phases. Rollbacks, missing sends and unordered timestamps
  produce no partial breakdown. An invalid intermediate timestamp leaves the
  end-to-end measurement intact.
  - `ready_to_result` covers preparation before recording the result.
  - `result_to_dispatch` spans the two journal marks in one transaction.
  - `dispatch_to_commit` includes remaining writes and the return from commit.
  - `commit_to_request` includes request rendering and checks. On the host
    path this can include JavaScript send journaling.

  For a direction, divide each phase's sum by that phase's count over the same
  interval. The four means should add up to the shared result-to-request mean
  when counts agree. Check each count against the shared send count. Exclude
  older replicas during rollout. Percentiles do not add, and the journal and
  transaction metrics overlap these phases.

- `sampler_handoff_phase_seconds` decomposes the narrower gap between journal
  marks for separate transactions into
  `result_transaction_finish`, `intervening_transactions`,
  `dispatch_transaction_begin`, and `outside_transactions`. Its `direction` is
  `model_to_cell` or `cell_to_model`. The phase `_sum` values are additive per
  completed handoff; divide by the result phase `_count` to get mean seconds
  per handoff. Phase decomposition is omitted when transactions overlap in the
  turn or the durations cannot form a nonnegative partition. The end-to-end
  histogram still records the boundary gap; compare it with the phase sum, but
  do not add the two.
- `sampler_handoff_intervening_transaction_seconds` breaks down the middle
  phase by the bounded `operation_group` values `read`, `execution`, `process`,
  `lease`, `intent`, `provider`, `notification`, `recovery`, and `other`. One
  sample per present group records that group's cumulative transaction duration
  within the handoff. Divide each group's `_sum` by the result phase `_count`
  to get mean seconds per handoff, with an absent group contributing zero.
  These group values overlap the `intervening_transactions` phase total; use
  either the total or its breakdown when summing a gap.

Transaction groups come from the Store transaction wrapper's fixed operation-name
map. Raw operation names, Session IDs, and task IDs are not labels.
`outside_transactions` is the remaining wall time between measured transaction
slices; it can include provider work, scheduling, and other work outside Store
transactions. The controlled-advance interrupt observer drops the turn tracker
after the advance goroutine starts, so its concurrent reads do not distort the
measured middle phase. The initial interrupt check remains tracked.

For an incident, compare the p95 completion lag with the p95 generation time.
If lag rises, check wire-to-projection and the storage phases. A high completion
lag alone can include network buffering. For a single thread, use the
[journal matching procedure](../../debug/2026_11_23_sampler_stream_latency.md#matching-journal-events) to correlate exact attempts.

## Automatic native recovery

- `sampler_native_recoveries_total` counts committed automatic recovery boundaries after
  uncertain native execution, including uncertain interrupt cleanup.
- `sampler_native_recovery_abandonments_total` counts the records retired in those transactions by
  `kind` (`intent`, `cell`, `process`). One effect may have both an intent and a handle.
- `sampler_native_recovery_successful_turns_total` counts the first completed turn in a Session
  after one or more such recoveries. The pending marker survives owner changes and interrupted or
  failed turns.
- `sampler_native_recovery_waiting_sessions` counts Sessions with that pending marker. These
  Sessions can be idle, waiting for input, running, or blocked.
- `sampler_native_recovery_oldest_waiting_age_seconds` measures time since the first recovery in
  the oldest open episode with a known start time. An episode spans all recoveries until the first
  successful turn. The gauge is zero when no Sessions are waiting. If all waiting Sessions were
  already waiting at migration time, the sampler omits the age sample. Use
  `sampler_native_recovery_waiting_unknown_age_sessions` to see how many waits lack a timestamp.
- `sampler_native_recovery_repeated_total` counts recoveries that commit while the Session is
  already awaiting a successful turn. During a mixed-version roll, only upgraded replicas
  increment this counter.
- `sampler_blocked_sessions` counts all currently blocked Sessions, including preexisting blocks.

These instruments read committed PostgreSQL state. Each replica reports the same shared
totals. Take the maximum across replicas for each series, grouping by `kind` for abandonments.

`sampler_recovery_operation_failures_total` counts failed calls by `operation` (`fail_execution`
or `reconcile_code_host_loss`) and `reason` (`deadline_exceeded`, `canceled`, `lost_ownership`,
or `other`). A reconciliation failure can happen before the runtime has a chance to mark
a Session blocked. This counter is local to each replica so it can record failures when
PostgreSQL is unavailable. Sum its rates across replicas. Cancellation and lost ownership can
occur during ordinary handoff or shutdown.

Use the [Sampler dashboard](https://grafana.allegedly.works/d/agentplane) and the
[recovery runbook](blocked_session_recovery.md) to investigate a block.

## History export backlog

When `history_target` is configured, the Sampler exports these aggregate
gauges from the shared PostgreSQL journal:

- `sampler_history_export_pending_sessions` counts Sessions with entries beyond
  their last completed History snapshot.
- `sampler_history_export_pending_entries` sums those unexported journal
  entries across Sessions.

Each replica samples the same database-wide values. Use `max` across Sampler
instances; summing them multiplies the backlog by the replica count. A failed
database read omits both samples and leaves unrelated metrics exportable. These
gauges do not expose Session identifiers.

## PostgreSQL WAL and archive metrics

Agentplane staging's CNPG Cluster adds `sampler_wal_metrics.yaml` to its own
monitoring queries while retaining CNPG's standard query ConfigMap. The custom
query is scoped to the `central_sampler` database for collection, then joins
`pg_stat_statements.dbid` to `pg_database` to attribute top-level statement WAL
bytes, records and full-page images across databases. Those series are named
`cnpg_sampler_wal_bytes_total`, `cnpg_sampler_wal_records_total` and
`cnpg_sampler_wal_fpi_total`, with a `datname` label. `cnpg_sampler_wal_cluster_*`
series read PostgreSQL's cluster-wide `pg_stat_wal` counters. The custom
queries are not part of the global CNPG monitoring Secret, so unrelated CNPG
Clusters need no `central_sampler` database or `pg_stat_statements` extension.

On the [PostgreSQL dashboard](https://grafana.allegedly.works/d/agentplane-postgres),
compare the cluster total with the database breakdown first. Statement counters omit
background WAL. Then use the per-table panels for Sampler (`central_sampler`), History
(`sandbox_service`), GitHub Observer (`notifications`) and the other databases. The
`cnpg_sampler_wal_table_{bytes,fpi,calls,rows}_total` counters carry `datname` and
`tables` labels. Rates and ratios use the same Pod's counters before taking the
maximum across Pods during a primary change.

The [query](../../../cluster/cdk8s/agentplane/wal_by_table.sql) labels each top-level
statement with every table it writes, found in the first 4,096 characters of its text.
PostgreSQL keeps one set of counters per statement, so a statement that writes several
tables, such as appending journal events and moving the Session cursor in one CTE, is one
series named after all of them, joined with `+`. Writes by triggers, foreign-key
cascades and called functions count under the calling statement. A call to a writer
function, such as the Sampler's `sampler_begin_provider_attempt`, is labeled with the
function's name. `other` holds statements that write no table, such as reads that set hint
bits (staging has data checksums on), row locks from `SELECT … FOR UPDATE` and DDL, and
statements whose text is unavailable. A change in SQL shape can move work between
series. No SQL text or query IDs leave PostgreSQL in these metrics.

WAL per call uses all executions. WAL per row uses the rows PostgreSQL reports for
the outer command, which can differ from the number written by its CTEs or triggers.
The GitHub Observer transaction chart counts application operations across all outcomes.
Several operations can issue identical SQL, so use it to compare timing only.

Check the statement statistics panel for eviction cycles and global resets.
Eviction can lower a per-table total and make Prometheus infer a counter restart.
The per-table panels omit five-minute windows where a counter used in the calculation
decreased. New writes can mask smaller losses, and the database totals can still
show apparent spikes.

The dashboard shows WAL bytes per reported full-page image as a workload-
sensitive indicator. PostgreSQL does not expose a counter for the original
uncompressed bytes or the bytes saved by `wal_compression`; the ratio is not a
compression ratio. CNPG's `pg_stat_archiver` counters track archive activity
and failures. The Agentplane database backup bucket gauges measure SeaweedFS
logical and physical bytes for compressed base backups and WAL across the
shared Cluster, including retention deletions in the net growth trend.

## Tuning buffered writes

Set these optional central sampler fields in the environment's `central_sampler`
configuration. Omitting them leaves the defaults in the sampler binary.

| Setting                      | Default |      Range | Effect                                                                 |
| ---------------------------- | ------: | ---------: | ---------------------------------------------------------------------- |
| `provider_batch_events`      |     128 |     1–4096 | Maximum parsed events per transaction. Set 1 for single-event commits. |
| `provider_read_buffer_bytes` |   32768 | 16–1048576 | Size of the SSE reader buffer in bytes.                                |

The first projection commits before another read. After that, when the
buffer is empty, one HTTP read can overlap the parsed batch's transaction.
After checking ownership and the attempt lease, the store takes the raw
bytes if already available. Otherwise they commit separately. Neither path
waits for network data while holding database locks. Terminal frames and
failures flush immediately. The extra buffer is at most one configured
read buffer per active stream.

One event can span multiple reads, so the
buffer size does not cap the size of an individual event. The existing 64 MiB
provider stream limit still applies. The journal may split bulk inserts to
fit the block packer's lookback within the same transaction.
