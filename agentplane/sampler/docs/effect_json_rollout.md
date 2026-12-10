# Retiring the sampler effect JSONB columns

Migration 0030 added `sampler_intent.request_json`, `sampler_intent.result_json`, and
`sampler_interrupt.result_json` to retain payloads that PostgreSQL's `jsonb` cannot
represent. The existing JSONB columns still serve the scheduler and older images.
Data copying and column removal are separate rollout steps.

1. Roll out the sampler that writes the raw columns on all intent and interrupt
   paths. Check that no previous sampler or maintenance process can still write.
2. Run the following with the sampler database URL supplied in
   `AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL`. Start with the inventory. It only
   prints counts. Run one backfill at a time; `--batch-rows` caps the rows per
   transaction. A stopped run leaves completed batches committed.

   ```sh
   central-sampler backfill-effect-json
   central-sampler backfill-effect-json --apply --batch-rows=100
   central-sampler backfill-effect-json
   ```

   Check for all zero counts after the run and again after normal sampler
   traffic. Busy rows may be skipped; repeat the command once their transactions
   finish. A marker with missing raw evidence requires investigation against
   retained journal evidence; it is not a recoverable payload on its own. The
   backfill preserves already stored raw text byte for byte. Older values copied
   from JSONB can only retain PostgreSQL's normalized representation. Unresolved
   results remain SQL `NULL`; settled JSON `null` is copied.

3. Move scheduler and recovery predicates to typed state for the intent kind,
   provider settlement status (including presence), failure class, retry
   suppression and retry deadlines. Backfill this state from the legacy control
   columns, since retry suppression can change after the original result is
   recorded. Replace the provider-attempt constraint that reads the legacy
   request, and build raw equivalents of the unresolved-intent and
   pending-interrupt partial indexes before switching the predicates. Move any
   remaining payload readers to the raw columns while continuing to write both
   formats. Preserve the existing lease and owner fencing.
4. While both formats are still written, verify zero copy gaps again and check
   that legacy and raw results agree on SQL nullness. Enforce that raw requests
   are present and relax constraints that still require writing the legacy
   columns, including the legacy request's `NOT NULL`. Set the rollback floor to
   a release that reads raw payloads and typed state before stopping legacy writes.
   At that point new rows are expected to lack legacy copies.
5. Once no supported sampler or maintenance binary reads or writes the legacy
   columns, ship a separate migration to drop `sampler_intent.request`,
   `sampler_intent.result`, `sampler_interrupt.result`, and the unused
   `sampler_effect_compat` helper. Keep a version that works without those
   columns as the rollback floor after the drop.
