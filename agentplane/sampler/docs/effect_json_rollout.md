# Retiring the sampler effect JSONB columns

Migration 0030 added `sampler_intent.request_json`, `sampler_intent.result_json`, and
`sampler_interrupt.result_json` to retain payloads that PostgreSQL's `jsonb` cannot
represent. The existing JSONB columns still serve the scheduler and older images.
Data copying and column removal are separate rollout steps. Use the binaries
from steps 1–3 for the maintenance command; the drop release retires it.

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

3. Deploy the typed effect control projection before switching scheduler or
   recovery queries. The projection covers the intent kind, provider settlement
   status (including presence), failure class, retry suppression and capacity
   deadline. Migration 0034 mirrors legacy writes for mixed-version deployments;
   migration 0035 builds replacement pending indexes concurrently. After deploying
   these migrations, rerun `backfill-effect-json --apply` and verify
   `missing_intent_control=0`. The second pass copies control directly from the
   legacy columns: retry suppression can change after the original result was
   recorded. It leaves existing opaque payloads unchanged. Use bounded batches
   and check disk and replication headroom since updating rows also generates WAL.
   Then deploy the raw reader release. Startup checks that every intent has
   its raw request and projected kind, and that result nullness matches in
   both tables. If the check fails, existing replicas keep serving; run the
   backfill and verify zero gaps before resuming the rollout. The new binary
   writes raw payloads and typed control. Migration 0036 mirrors those writes
   back to the legacy columns, so rolling back to the prior release remains safe.
4. Verify that every running sampler, including any maintenance jobs or
   other supported rollback images, works without the legacy columns. Once the
   compatibility release has rolled out, verify zero gaps and agreement on SQL
   nullness again. It is the oldest supported serving image after the drop.
5. Ship the separate drop release. Migrations 0037–0039 validate the typed
   provider-attempt constraint before removing the temporary mirrors and dropping
   `sampler_intent.request`, `sampler_intent.result`, `sampler_interrupt.result`,
   and the unused `sampler_effect_compat` helper. Drop the old indexes with
   the columns. The sampler releases that predate step 3 cannot serve after
   this point. A column drop makes space reusable but does not by itself shrink
   the table files on disk.
