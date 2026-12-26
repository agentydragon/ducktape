# Sampler SQL follow-up

The [storage contract](../SPEC.md#implementation-and-database-ownership) describes the
provider step, attempt and frozen recipe. [Continuation storage](../docs/continuation_storage.md)
covers ordered transcript reads, compaction adoptions and the retention design.

## Measure reads and writes

For active contexts, the logical relation is `(context_id, position, record_id)`. Preserve cheap
snapshots. Copying every membership row on each provider request would turn repeated appends into
quadratic writes. First keep the existing immutable heads for frozen views. If traversal still
dominates, compare ordered ranges of shared immutable records with the current chains. Measure
both reads and WAL before adding a second physical representation. Preserve provider-native bytes,
signed blocks, opaque reasoning and source identity.

Compare cold reads before and after repeated compaction with equal active contexts and
increasing archived history. Count rows and payload bytes fetched, lock duration and WAL.
Check empty tails, damaged boundaries, retries, restart and historical replay.

### Verified process snapshots

[SnapshotProcesses](../internal/sqlcdb/process.sql) reads handle metadata and leaves output
on the keyed read path. On the staging primary at Goose 76 on 2026-12-26 UTC, `EXPLAIN`
selected `sampler_process_snapshot_idx` for this query. Between 03:45:36 and 03:45:55,
`pg_stat_user_indexes.idx_scan` for that index rose from 57,363,222 to 57,363,560 while
`pg_stat_user_tables.seq_scan` for `sampler_process` stayed at zero. The
[baseline](../migrations/schema/00071_baseline.sql) includes the partial index.

## Retire compatibility storage

When changing [provider results](../../plans/storage_representations.md#verify-provider-evidence), preserve the distinction between generic effects, settlement presence and provider state. A superseded attempt can have a different budget from its step.

For [background compaction](background_compaction.md), identify the precise prefix summarized
and preserve later appends exactly once. Keep journal reclamation independent of continuation
retention. See the [storage review](../../plans/storage_representations.md) and
[journal retention plan](../../plans/sampler_journal_retention.md).

Use new [Goose migrations](../../postgres/migrate/README.md) for chosen changes. Specify how old
and new writers coexist or how the writer cutover works. Verify existing user-authored records,
rollback behavior and recovery under an ownership change before retiring a representation.
