# Retiring the sampler effect JSONB columns

On 2026-12-04, a tool printed bytes from an executable. The NUL in its output caused
`sampler.finish_nested` to fail with PostgreSQL error `22P05` when writing the tool result to
`sampler_intent.result`. The turn left unresolved work; the next owner abandoned it without
replay. The same write failed again in staging on 2026-12-10. The raw JSON columns preserve
NUL and lone surrogate escapes; typed columns carry the scheduler and recovery fields.

[The effect-column drop](https://github.com/agentydragon/ducktape/pull/23298) completed in
staging on 2026-12-11. A read-only database check confirmed migrations 37–39 applied, all
three old columns were gone, the raw-effect readiness check passed, and both typed constraints
were valid.

## Effect rollout sequence (completed in staging)

Migration 0030 added `sampler_intent.request_json`, `sampler_intent.result_json`, and
`sampler_interrupt.result_json` while the old columns still served the scheduler and older
images. The sequence below records how the data was moved. The drop release retired
`backfill-effect-json`; the command examples apply only to the older rollout images.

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

## Conversation metadata

The sampler moved the environment baseline to plain `json` in migrations 31–33 and
[removed the old copy](https://github.com/agentydragon/ducktape/pull/23346) in migration 40.
Migrations 41–42 [add and backfill the typed pending ID and kind](https://github.com/agentydragon/ducktape/pull/23353).
Migrations 43–45 [switch transcript and active-context controls to plain JSON](https://github.com/agentydragon/ducktape/pull/23360).
The [last pending reader](https://github.com/agentydragon/ducktape/pull/23369), the provider
dispatch fence, now uses the typed pair. On 2026-12-11, both staging replicas ran that image
and a read-only check confirmed migrations 40–45, a valid typed constraint and zero pending
mismatches. [Migration 46](https://github.com/agentydragon/ducktape/pull/23377) then removed
the legacy column. A read-only check confirmed that staging had applied migration 46, the
typed constraint remained valid, and the sampler schema had no remaining `jsonb` columns.
The last-reader image can serve as a rollback because it uses only the typed pair. Older
binaries that read the legacy column cannot.

## Related storage cutovers

These migrations landed on `devel`. The staging checks above cover the sampler only.

| Store                                                               | Plain JSON cutover and cleanup                                                                                                                                  |
| ------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Actions](../../action_service/migrations/actions)                  | 15–17 moved request arguments and execution results and errors. 18–20 moved MCP OAuth scopes. 21 dropped all six legacy copies.                                 |
| [History](../../history_service/internal/migrations/history)        | 22–27 moved summary attachments, endings and entity state. 28 dropped the three legacy copies.                                                                  |
| [MCP edge](../../mcp_edge/migrations/mcp_edge)                      | 3–5 moved registered OAuth client metadata. 6 dropped the legacy copy.                                                                                          |
| [Policy](../../policy_controller/internal/identitystore/migrations) | 10–14 moved policy documents and retired the PolicyBinding copy. 15–18 moved workload registrations, indexed typed subject fields and dropped the old document. |

## Remaining JSONB uses

The remaining columns serve different purposes. A column's type alone does not establish
that a tool result or other arbitrary input can reach it.

- [Browser sessions](../../app/internal/auth/auth.go) store pending login attempts. The app
  generates the state, nonce, PKCE verifier and expiry. The payload contains no conversation data.
- [MCP connections](../../mcp_edge/internal/connections/store.go) encode Identity names and UIDs.
  [Migration 2](../../mcp_edge/migrations/mcp_edge/00002_identity_connection_bindings.sql)
  retired the old caller binding and retained historical attribution.
  [Dispatcher attribution](../../session_dispatcher/internal/store/service_attribution.go)
  records the service SPIFFE ID and optional Identity and Action identifiers.
- [Action execution profiles](../../action_service/migrations/actions/00014_execution_profiles.sql),
  [Sandbox records and templates](../../environments/internal/recordstore/migrations) and
  [PolicyBinding checks](../../policy_controller/internal/identitystore/migrations/00013_drop_binding_jsonb_copy.sql)
  still use JSONB columns or casts. Check which fields callers can supply before proposing migrations.
- [GitHub delivery ingestion](../../notification_service/internal/sources/github/state/ingest.go)
  casts both the raw webhook body and its derived fact to JSONB. These have different fidelity
  requirements. The raw body can contain externally authored text.
