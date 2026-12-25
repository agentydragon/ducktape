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

1. **Bound restores first.** Compare cold reads before and after repeated compaction with equal
   active contexts and increasing archived history. Count rows and payload bytes fetched, lock
   duration and WAL. Check empty tails, damaged boundaries, retries, restart and historical replay.
2. **Remove avoidable reads independently.** Process handle snapshots select only the ID,
   status, TTY flag, exit code and model session ID; output stays on the keyed process read path.
   Migration 0068 indexes the snapshot's filter, which scanned the whole `sampler_process` table
   and caused most of the sampler's block reads by Dec 18. After it rolls, confirm with `EXPLAIN`
   on staging that the snapshot uses `sampler_process_snapshot_idx` and that sequential scans of
   `sampler_process` stop climbing.

## Retire compatibility storage

The [staging inventory](../../debug/storage/2026_12_18_sampler.md) measures the result and
journal copies. Results and events now keep response summaries; the
[rewrite of existing rows](../../plans/storage_representations.md#minimize-completed-results) remains. Preserve the distinction between generic effects, settlement
presence and provider state. A superseded attempt can have a different budget from its step.

For [background compaction](background_compaction.md), identify the precise prefix summarized
and preserve later appends exactly once. Keep journal reclamation independent of continuation
retention. See the [storage review](../../plans/storage_representations.md) and
[journal retention plan](../../plans/sampler_journal_retention.md).

Use new [Goose migrations](../../postgres/migrate/README.md) for chosen changes. Specify how old
and new writers coexist or how the writer cutover works. Verify existing user-authored records,
rollback behavior and recovery under an ownership change before retiring a representation.
