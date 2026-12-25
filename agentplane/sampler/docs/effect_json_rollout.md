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

| Store                                                        | Plain JSON cutover and cleanup                                                                                                                                  |
| ------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Actions](../../action_service/migrations/actions)           | 15–17 moved request arguments and execution results and errors. 18–20 moved MCP OAuth scopes. 21 dropped all six legacy copies.                                 |
| [History](../../history_service/internal/migrations/history) | 22–27 moved summary attachments, endings and entity state. 28 dropped the three legacy copies.                                                                  |
| [MCP edge](../../mcp_edge/migrations/mcp_edge)               | 3–5 moved registered OAuth client metadata. 6 dropped the legacy copy.                                                                                          |
| [Policy](../../policy/internal/identitystore/migrations)     | 10–14 moved policy documents and retired the PolicyBinding copy. 15–18 moved workload registrations, indexed typed subject fields and dropped the old document. |

## Caller-controlled fields

The following cutovers landed in [Environments #23559](https://github.com/agentydragon/ducktape/pull/23559),
[Actions #23567](https://github.com/agentydragon/ducktape/pull/23567) and
[Policy #23566](https://github.com/agentydragon/ducktape/pull/23566). The [JSONB cleanup checklist](../../plans/json_persistence.md)
covers the remaining columns. These source checks do not establish deployment.

- Sandbox creates accept UTF-8 bootstrap scripts and inbox tags. Both reach the record
  document along with the create receipt. Migration 6 changes the document to `json`.
  The lost-response test checks the same UID and both strings after recovery.
  [Sandbox access](../../controlplane/environments/internal/service/management/access.go)
- Environment template names are DNS subdomains. The typed spec carries strings such as
  Pod annotations. Migration 6 changes the spec to `json`. Migration 7 stores NUL-bearing
  receipt keys in `bytea` and keeps existing text keys readable by older replicas.
  Tests cover keyed retry, readback and deletion.
  [Template RPCs](../../controlplane/environments/internal/service/templates.go)
- Action submitters select a configured execution profile by ID. The catalog validates
  its ID and mode and bounds the description by length. Migration 23 changes the snapshot
  to `json` so the description survives submit and readback.
  [Profile selection](../../action_service/internal/rpc/submit.go)
- PolicyBinding condition reporters supply reason and message. The retired-condition checks
  and expiry trigger used to decode unrelated strings. The writer reads expiry and
  condition types in Go, writes the typed expiry and carries the original `json` into PostgreSQL.
  Migration 19 retains the old checks and expiry projection for overlapping writers on previously
  representable documents. Older binaries still reject updates to documents containing these escapes.
  [PolicyBinding writes](../../policy/internal/identitystore/policies.go)
- MCP enrollment and rebind require an exact selectable Identity and recheck the live
  incarnation. The persisted name is a PolicyService DNS subdomain and the Identity store
  assigns the UID. The grant and enrollment JSONB snapshots retain those identifiers.
  [MCP connections](../../mcp_edge/internal/connections/store.go)
- Dispatcher attribution takes the authenticated service SPIFFE ID from the admitted allowlist.
  Delegation adds a validated Identity name, its current UID and the UUIDs of the Action
  request and execution. [Dispatcher caller admission](../../controlplane/session_dispatcher/dispatcher/api.go)
- Browser login attempts carry an app-generated state, nonce, PKCE verifier and expiry.
  [Browser authentication](../../app/internal/auth/auth.go)

The typed protobuf string inputs in Environments and Actions carry NUL. They require valid
UTF-8 and cannot express a lone surrogate. Raw PolicyBindings written through the store
preserve escaped NUL and lone surrogates even when projecting expiry. Existing [Actions
settlement](../../action_service/internal/store/leases_integration_test.go) and [History
byte-storage](../../history_service/internal/storage/store_integration_test.go) tests cover
opaque JSON and retained binary records respectively.

## Remaining reachability

- [GitHub delivery ingestion](../../github_observer/internal/sources/github/state/ingest.go)
  casts the signed body and derived fact to `jsonb`. The body can carry escaped NUL or a lone
  surrogate. [Fact projection](../../github_observer/internal/sources/github/facts/project.go)
  copies externally authored titles, bodies and other text into a separate document, so it can
  carry the same escapes. GitHub's normalized PR, check and status state also uses `jsonb`
  and compares selected fields in SQL. Body retention, fact fanout and normalized state have
  separate persistence and readback paths. The [staging inventory](../../debug/storage/2026_11_25_census.md#postgresql-allocation)
  measured approximately 4 GiB of webhook TOAST data in November.
- [Action request and decision envelopes](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/action_service/migrations/actions/00023_baseline.sql)
  store length-checked title, description, notes and idempotency keys as text. This is a separate
  write path from profile snapshots and effect payloads.
- [Policy create receipts](../../policy/internal/identitystore/policies.go)
  and [Identity create](../../policy/internal/identitystore/identities.go) still
  store length-bounded idempotency keys as text. Identity descriptions are also text. In
  Environments, a template reference on Sandbox create is only checked for nonemptiness before
  the controller later uses it in a [text lookup](../../controlplane/environments/internal/recordstore/templates.go).
- [MCP enrollment](../../mcp_edge/internal/authserver/authorize.go) copies the client's
  display name and OAuth state into text fields, even though registered client metadata is
  stored as `json`. [Connection display names](../../mcp_edge/internal/connections/service.go)
  are trimmed and length-checked before text storage.
- [Dispatcher mailbox messages](../../controlplane/session_dispatcher/internal/store/mailbox.go) validate
  UTF-8 and byte length before writing the body to text. The sender's receipt key also uses
  text. Provider event payloads in the same mailbox use `bytea`.
