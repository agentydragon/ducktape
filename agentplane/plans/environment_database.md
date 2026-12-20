# Moving Environment records to Sessions

## Migration prerequisites (historical)

Freeze schema changes throughout the move. The inventory check requires Goose 17
and accounts for all Environment tables: templates and reservations (including
binary keys), Sandbox JSON, revisions and Identity pins, typed Runtime assignments,
volume allocations and Kubernetes claim pins. The data sequence is
`sandbox_record_version`; read last_value and is_called to preserve the next value. Each Goose ledger
keeps its own local sequence and history. No user triggers remain at 17.

Sessions bootstraps its own public schema first. Its v42 baseline refuses a
nonempty schema. Use a separate schema for Environment tables. The deployed
migration locks (0x454E5653 and 0x44535043) and ledgers
(environments_goose_version and runner_gateway_dispatcher_goose_version)
are distinct. LISTEN channels are database-wide: sandbox_record_changes and
environment_template_changes do not overlap agentplane_dispatcher_dispatch,
agentplane_dispatcher_session, agentplane_dispatcher_mailbox or
agentplane_dispatcher_provider. Notifications are hints, not change capture.

## After publication

Staging completed the handoff and retired the standalone database login.
Sessions opens the published schema at startup. Embedded automatic wake checks policy before
opening a transaction. The caller debit and guarded generation update commit
together. A missing or deleting target costs no budget. Version conflicts roll
back the debit before rechecking policy. Separate databases retain the
generation-keyed reservation protocol.

## Historical handoff gates

These steps describe the migration build (#26806). Current Sessions images
omit the migration command and the publication watcher.

Run `/usr/local/bin/recordmove` in one updated Sessions container before
removing its old database credential. The two service secrets are injected
as AGENTPLANE_ENVIRONMENTS_DATABASE_URL and AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL.
Verify both endpoints belong to the intended cluster. Never supply URLs on argv.

1. Rehearse with competing writers, a connected watch, and an active Runtime.
   Where backups are enabled, restore both databases in isolation first. For
   staging with backups intentionally disabled, use the isolated synthetic
   restore test (TestRestoreAndMove) and retain the fenced source. It cannot
   recover later writes to Sessions. Verify all Sessions replicas run the
   publication-aware binary, no standalone or shadow consumers remain, and the
   controller Lease has one holder. Freeze deployments and schema changes.
2. Run `-phase prepare -timeout 5m`, then repeat `-phase copy -timeout 5m` under
   load. Every pass scans all rows, applies differences (including deletes), and
   compares every row in both directions. Budget temp space for full tables.
   Record timings; if the final scan and reconnect exceed the agreed interruption
   budget, defer the move. This is bounded snapshot catch-up, not WAL streaming.
3. Drain management mutations and lifecycle transitions. Run
   `-phase cutover -timeout 30s` within the rehearsed window. The deadline
   includes lock acquisition; manager drain, Lease renewal and watch reconnect
   are additional. Existing Runtime pods and Sessions streams stay in place.
4. After any error inspect pg_namespace on both primaries and wait for outstanding
   transactions to resolve. Public source tables and environment_import mean
   retry from copy. With environment_frozen and environment_import, retry cutover
   or run `-phase abort -timeout 30s` against the same pair. With environment_aborted
   and a frozen source repeat abort; with public source the abort is complete.
   Preserve the aborted schema for review. A committed environment_records is
   authoritative: fix forward only. Stop on any other combination. Never restore
   one database independently or reopen the frozen source after publication.
5. Require fresh watch snapshots, one Lease holder, unchanged Runtime pod UIDs,
   successful create/idle/resume, claim reuse and a new revision above the old
   high-water mark. Repeat the verified procedure on staging before removing
   source credentials. Reader queries must use the environment_records schema.

## Retiring the old database

Keep the frozen database through the agreed retention window. Before merging
retirement, verify the source Database resource has reclaim policy retain,
all grant Jobs succeeded, no source connections remain, and every replica
uses the Sessions credential. Verify both migration histories, record counts
and revision allocation, and exercise template lookup, claim reuse and watch
reconnect. Record results with the rollout. Staging intentionally runs without
backups. Its frozen source preserves only the pre-publication state and must
never replace a destination that has accepted writes.

Retirement removes provisioning, grant Jobs and the source secret. Confirm
both former roles are NOLOGIN and the retained archive is inaccessible to
the reader. Physical deletion requires a separate archive disposal decision.
