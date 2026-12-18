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
2. **Remove avoidable reads independently.** Process handle snapshots now select only the ID,
   status, TTY flag, exit code and model session ID. The query still includes exited handles with
   unread output; output stays on the keyed process read path. No index was added. Inspect the
   query plan before considering one because the existing blocking-process index excludes those
   handles. [Model changes](../internal/rpc/service.go) still need distinct historical routes under
   the admission lock. Migration 0057 stores recipes and projection keys in
   `sampler_request_recipe`, but route identity remains in opaque request JSON. PostgreSQL field
   extraction can decode unrelated escaped surrogate values and fail, so route metadata needs typed
   columns populated without SQL JSON extraction. Revisit that migration after the writer cutover;
   keep removed routes and historical projection keys in admission checks.

## Retire compatibility storage

The [staging inventory](../../debug/2026_12_18_sampler_storage.md) separates the request
and call duplicates from the larger result and journal copies. Retire them in this order.

1. **Tool calls.** Under a short writer fence, reject any missing source record or
   encoding mismatch. Keep a writable archive view over the canonical call table for
   old inserts and rollback. Retire the view once every writer and rollback image
   inserts directly into the canonical table.
2. **Request writer.** Move admission and retry to one transactional writer. Resolve
   full inputs from either the intent or its linked recipe in recovery, inspection and
   tests. Check that the deployed reader grant covers model steps, attempts and recipes.
   Keep producing legacy request rows throughout this roll.
3. **Cut over only after step 2 rolls.** Verify the new writer on every replica and
   rollback target, including maintenance tools. Compare every request position,
   context, profile, projection, prefix and suffix before dropping the old relation.
   Recheck retries and host-loss preparation across a roll. Preserve position ordering
   and unfrozen inputs. Roll back only to the compatible writer after this point.
4. **Remove historical request copies.** Bound each transaction to one conversation
   and a finite batch of attempts. Follow the normal conversation-before-intent lock
   order. Recheck byte equality in the update. Preserve different or unlinked inputs.
   Verify a restart, the remaining exceptions, a lost-host successor and exact reads.
   Drop the progress record on completion. Keep versioned upgrade code for older stores.
5. **Move provider control fields off intents.** Convert admission, lease renewal,
   budget grants, settlement and retry scheduling together. Compare the current step
   budget with the frontier and all per-attempt status, deadline and suppression fields
   against the typed tables. Preserve historical budgets if required for inspection.
   Remove the projection triggers, old indexes and redundant provider columns only
   after the new write path and rollback floor are verified. Keep generic effects and
   settlement presence distinct from provider-specific state.
6. **Reduce response copies separately.** Follow the
   [result comparison](../../plans/storage_representations.md#minimize-completed-results)
   before changing promised evidence. No step here shortens journal or content retention.

For [background compaction](background_compaction.md), identify the precise prefix summarized
and preserve later appends exactly once. Keep journal reclamation independent of continuation
retention. See the [storage review](../../plans/storage_representations.md) and
[journal retention plan](../../plans/sampler_journal_retention.md).

Use new [Goose migrations](../../postgres/migrate/README.md) for chosen changes. Specify how old
and new writers coexist or how the writer cutover works. Verify existing user-authored records,
rollback behavior and recovery under an ownership change before retiring a representation.
