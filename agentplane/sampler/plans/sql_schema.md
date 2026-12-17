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
2. **Remove avoidable reads independently.** [Execution inventory](../internal/sessionstore/processes.go)
   selects buffered output even when [handle snapshots](../internal/sessionstore/execution_context.go)
   need only metadata. Include exited handles with unread output. Check the query plan before
   adding an index because the blocking-process index excludes those handles.
   [Model changes](../internal/rpc/service.go) enumerate past request JSON under the admission
   lock to discover distinct routes. Consider a typed set of routes used per conversation, including
   removed routes and projection keys. Verify identical admission decisions.

## Retire compatibility storage

Keep the old writer interface and its transactionally maintained projections while rollback
can restore an older writer. Before retiring the interface, verify that every writer and
inspection tool can read the new relations. Account for attempts without a frozen request
and checkpoints without adoption provenance. Rehearse the upgrade with realistic history,
including writer contention, migration time and WAL. Test a roll between ordinary retries
and between a lost host and its successor.

For [background compaction](background_compaction.md), identify the precise prefix summarized
and preserve later appends exactly once. Keep journal reclamation independent of continuation
retention. See the [storage review](../../plans/storage_representations.md) and
[journal retention plan](../../plans/sampler_journal_retention.md).

Use new [Goose migrations](../../postgres/migrate/README.md) for chosen changes. Specify how old
and new writers coexist or how the writer cutover works. Verify existing user-authored records,
rollback behavior and recovery under an ownership change before retiring a representation.
