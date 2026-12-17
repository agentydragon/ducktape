# Reclaim Sampler journal entries after History export

**Proposal for review.** Transfer the retained evidence for a contiguous Sampler journal prefix to
History. Keep a recent local tail, every unexported entry, and the state Sampler needs to admit
commands, continue a Session, recover an interrupted attempt, and reconstruct a prepared request.
Keep the current event format and cursor. The preview must quantify the space eligible under
these rules before selecting a tail size or enabling deletion.
[Storage ownership discussion](service_and_storage_boundaries.md#who-retains-raw-events-for-each-harness)

**Current operator hold, December 17, 2026.** Agentplane backups have been disabled and deleted
for now. Do not re-enable them or delete Sampler journal entries. The backup-restore check in the
[implementation gates](#implementation-and-validation-gates) cannot be satisfied from the removed
backups. Keep the proof, reader-compatibility and deletion gates below; a read-only preview or
History protection alone does not authorize reclamation.

This trial preserves the full transcript and a recent journal tail. The
[minimal deployment goal](service_and_storage_boundaries.md#minimal-sampler-retention)
also requires identifying when Sampler can release both while preserving each hosted
Session's current context and recovery guarantees.

## Durable state and readers

### Journal identity and ordering

Preserve `sampler_session.source_id` and keep `sampler_session.cursor` as the logical tail
across `sampler_event` and `sampler_event_block`. Advance it only on append. Retain each entry's cursor, origin,
timestamp, opaque payload, record and fragment IDs, and `source_sequences` in History. Physical
repacking may change row boundaries. [Store](../sampler/internal/sessionstore/store.go) · [Journal
reads](../sampler/internal/sessionstore/event_journal.go)

### Conversation and effect state

Keep transcript and active context, content and controls, frozen provider request recipes and profiles,
step ancestry, retry due time, budget and result, plus commands, intents, pending work, process output
and cursors, cells, interrupts and notices. The next turn still uses local state. An eligible provider retry reloads the original prepared
request, and a lost host builds fresh reset context within the existing step budget. Uncertain external
effects still settle without automated replay. [Recovery and request
contract](../sampler/SPEC.md#implementation-and-database-ownership) · [Provider request
reads](../sampler/internal/sessionstore/content_request.go) ·
[Recovery](../sampler/internal/sessionstore/recovery.go)

### Duplicate command admission

Duplicate admission reconstructs the original event from the command row alone.
Migration 0050 requires the source ID and timestamp alongside the payload and admission sequence.
A payload conflict for the same command ID must still fail. [Admission and
checkpoint](../sampler/internal/sessionstore/admission.go)

### Unfinished sampling reconciliation

The persisted dispatch turn and sequence plus `sampler_intent_source` and `sampler_intent_started_item`
supply the reconciliation report locally. Missing dispatch metadata stops recovery. Require
every allowed writer to maintain the projection transactionally. For the first cohort, keep all entries
for Sessions with unresolved work or a recovery block. Before permitting active Sessions, prove the
projection complete for every attempt that could still need those entries, or pin the Session until
settlement. Presence of dispatch metadata alone cannot certify started-item coverage after an
incompatible writer. Settlement may clear the projection once recovery has finished. [Sampling
reconciliation](../sampler/internal/sessionstore/sampling_recovery.go) · [Evidence
writes](../sampler/internal/sessionstore/provider_evidence.go)

### History export

Send original entries in cursor order. The completed-export checkpoint tracks one destination's
acknowledged entries and metadata. It is a bound on reclaimable history and continues to serve export
scheduling. [Exporter](../sampler/historyexport/exporter.go) · [Pending
scan](../sampler/internal/sessionstore/leases.go)

### History readers

Operators and the App read exported events directly from History under its own authorization
policy. Sampler has no admin event stream. A History outage or export lag can delay inspection
even while Sampler continues to admit commands and record events. Use `ReadSessionEvents` or
`FollowSession` for every cursor. Check settlements and explicit removals, and verify that
operators can reconstruct retained fragmented tool output after export. See the
[recovery guide](../sampler/docs/blocked_session_recovery.md) and
[History API](../history_service/api/history/history_service.proto).

### Maintenance

[Floor-aware reads and maintenance](https://github.com/agentydragon/ducktape/pull/24839)
use the local suffix after `reclaimed_through`. Verification reports the reclaimed prefix
separately and rejects gaps in the suffix. The former ServiceAccount writer repair still
requires a complete journal. Finish that repair before advancing the affected floors.
[Inventory](../sampler/internal/sessionstore/inventory_journal.go) ·
[Legacy repair](../sampler/internal/sessionstore/prune_legacy_writer.go)

### Remaining dependencies before deletion

- **Unfinished sampling requires complete local evidence.** [Recovery](#unfinished-sampling-reconciliation)
  no longer scans old entries. Keep Sessions with pending work or recovery blocks out of the
  first cohort. Verify writer compatibility before expanding it.
  Other recovery state, duplicate admission and provider retries read
  from conversation/intent/content or command rows, not old journal entries; keep those rows intact.
  [Reconciliation](../sampler/internal/sessionstore/sampling_recovery.go) ·
  [Recovery](../sampler/internal/sessionstore/recovery.go) · [Admission](../sampler/internal/sessionstore/admission.go) ·
  [Provider request](../sampler/internal/sessionstore/content_request.go)
- **Export and rollback.** [Export](../sampler/historyexport/exporter.go) reannounces a
  Session if the floor overtakes the stream. Demonstrate that deployed readers, rollback
  images and maintenance jobs all honor the floor. Fence incompatible versions.
- **Diagnostics.** Wait for normal handoff of pending `sampler_http_body` rows before
  reclaiming their cursors. Inline diagnostics keep their independent retention rules.
  [Body pruning](../sampler/internal/sessionstore/prune_http_bodies.go) ·
  [Audit](../sampler/internal/sessionstore/journal_audit.go)

Keep admission metadata and frozen request rows available after their journal entries leave the
local prefix. Do not reset `cursor` or renumber History events.

The local reader audit and PostgreSQL tests cover these paths.

- Command admission and `GetCommand` use `sampler_command`. Provider request readback and
  retry use the intent recipe and retained content. Unfinished sampling settlement uses the
  dispatch and item projections. The PostgreSQL recovery test deletes a completed prefix through
  `ReclaimJournalPrefix`, reopens Sampler with History unavailable, and checks duplicate
  admission, byte-identical request readback and retry, and later unfinished-attempt settlement.
  Active attempts stay ineligible for reclamation.
  [Recovery test](../sampler/internal/sessionstore/reclaim_journal_test.go)
- The exporter, inventory verifier, repacker, and HTTP-body pruner respect the floor. The legacy
  writer repair requires the full prefix and refuses a reclaimed Session. App investigation and
  operator recovery use History's own read API for the full journal.
  [Floor tests](../sampler/internal/sessionstore/exporter_test.go) ·
  [Legacy repair](../sampler/internal/sessionstore/prune_legacy_writer.go) ·
  [Operator recovery](../sampler/docs/blocked_session_recovery.md)
- Existing PostgreSQL tests cover a lost proof reply, a concurrent repack or block before local
  commit, rollback after physical deletes, and a stale exporter interrupted by real deletion.
  History's own tests verify that a later completion cannot settle protected evidence.
  [Proof tests](../sampler/internal/sessionstore/protect_journal_test.go) ·
  [Deletion tests](../sampler/internal/sessionstore/reclaim_journal_test.go) ·
  [History protection tests](../history_service/internal/storage/protection_integration_test.go)
- The [cross-service PostgreSQL test](../history_service/internal/ingress/sampler_export_test.go)
  drops a reply after History commits protection. It checks that Sampler still has the prefix,
  retries through the real ingress, reclaims several pages, admits another command and verifies
  the original entries and new suffix through History's page reader.
- In the same suite, `TestRestoredHistoryReconcilesReclaimedSamplerJournal` restores three
  logical History backups with `pg_restore` while Sampler keeps its reclaimed floor and
  completed checkpoint. A backup taken before protection must stop export even if it contains
  every reclaimed entry. With protection intact, Sampler resends only missing entries or
  reannounces the Session without sending entries when only the snapshot is stale. The test
  compares every recovered event and the final model with the originals.

Record the deployed Sampler, History, and database maintenance image digests and each supported
rollback image before trial. After protection, History rollback must honor the protected prefix
and preserve its store UUID. After deletion, Sampler rollback must preserve command and recovery
projections and use the floor-aware export and maintenance paths. A backup restore or receiver
replacement requires pausing reclamation first. Resume only after the same History binding reports
protection through every reclaimed floor. A rollback to older Sampler code requires rehydrating and
verifying the local prefixes first. Before enabling reclamation, verify mixed-image overlap,
the deployed rollback set, an operator read through the deployed History API, and
[recovery from a staging base backup and archived WAL](storage_representations.md#verify-archive-recoverability).

## Proof of retention in History

Sampler's exporter obtains durable data ACKs while the Session snapshot is still in flight.
A successful close with coverage through the announced snapshot advances
`sampler_export_checkpoint` only to that snapshot cursor. This preserves metadata catch-up if
History commits and Sampler loses the reply. A concurrent copier can advance History ahead of the
entries one stream has sent. Keep the sent cursor, ACK cursor, and local completed checkpoint
independent. [Export contract](../sampler/SPEC.md#evidence-and-continuation)

The ACK covers logical cursors. History can settle deltas into a completion, and it tracks
explicit removals. Both allow a replay to succeed even when History no longer holds the
original frame. The HTTP-body handoff permits the receiver to discard diagnostic bytes. A data
ACK, a local completed checkpoint, a History summary, and an HTTP-body handoff each leave open
whether History can return the original entries. [History replay comparison](../history_service/internal/storage/store.go) · [Settlement contract](../history_service/api/history/history_service.proto) · [Diagnostic retention](../sampler/README.md#provider-http-diagnostics)

Use [History prefix protection](../history_service/README.md#protect-original-sampler-journal-entries)
from Sampler. Pin the returned store UUID and exact binding. Verify each page with
[the shared digest](../history_service/api/ingress/journalproof/digest.go) before trusting its
`verified_through` cursor. Restart from the last locally committed cursor after a lost reply.
Keep legacy inline diagnostics ineligible until their own retention policy permits pruning
and both stores have exactly matching references. A sealed or mismatched Session and
unavailable History block reclamation.

Any future explicit Session deletion must coordinate
with the protection and delete both services' retained copies under the Session lifecycle
contract. A proof at cursor zero or a gap near the start may leave a large Session ineligible.
Measure that first. If existing settlement is a material blocker, evaluate recovering the missing
original frames from Sampler before extending the rollout.
[History append and settlement](../history_service/internal/storage/store.go) · [Session deletion target](service_and_storage_boundaries.md#delete-one-session-by-id)

## Reclaim a local prefix

[Migration 0051](../sampler/migrations/schema/0051_journal_protection.sql) stores the binding,
store UUID, verified cursor and reclamation floor. A missing row means the entire journal
is local. [`protect-journal`](../sampler/README.md#protect-a-journal-prefix-in-history)
pins one verified page at a time and leaves `reclaimed_through` at zero.
Every cursor after the floor through `sampler_session.cursor` must have
one local entry. Keep the fixed source ID and origin sequences so source references into the
prefix still resolve in History. Reclamation advances no logical cursor and emits no event.

1. Plan a bounded range starting immediately after `reclaimed_through`. Its upper end is the
   minimum of the destination's completed-export checkpoint, the protected-through cursor,
   and the tail minus the configured recent-tail size. Stop before a local dependency or a pending
   `sampler_http_body` row. Leave inline diagnostic bytes in place wherever the current Sampler
   policy still promises to retain them. Let the existing diagnostic handoff and pruner act
   under their own policy. A body row for an old target still blocks deletion of its reference.
2. Delete only complete standalone rows or APB blocks in a batch. Round the boundary down if a
   block crosses it. Prepare the range and get the History proof outside the Sampler transaction.
   Acquire the conversation and Session locks in the existing order, then recheck the floor,
   binding, checkpoint, eligibility, contiguity and candidate physical rows. A concurrent
   append, repack, recovery, command or policy change can require a fresh plan. Commit the
   deletes and `reclaimed_through` together. Bound rows, encoded bytes and lock time and retry
   from the last committed cursor. A crash after History protects the range leaves extra
   protected entries. A failed Sampler transaction leaves the local prefix and its floor intact.
3. Start with explicitly selected, quiescent Sessions. Check local setup, active turn, queued
   commands, unresolved intents/cells/handles and recovery blocks under the lock. Dispatcher
   close or archive can select a candidate, but neither proves Sampler has drained or that its
   past events can be dropped. Work already admitted can still arrive, unarchiving and reopening
   have distinct semantics, and a blocked Session can still need inspection or recovery. Keep
   command deduplication and provider retries valid after reopening.
   [Dispatcher admission lifecycle](../session_dispatcher/dispatcher/SPEC.md#session-admission-state) · [Sampler work scan](../sampler/internal/sessionstore/leases.go)

Require the same bound History destination after the first deletion. Reject a changed binding
before announcing a snapshot. A restored receiver needs both its durable prefix and protection
to cover `reclaimed_through`. For example, a backup made after export and before protection can
restore a receiver whose data ACK is high enough while its protection is missing. Pause GC and
surface a per-Session export error with the receiver cursor and local floor. Reconcile already
reclaimed Sessions even when the local completed checkpoint equals the tail, since the ordinary
pending scan would skip them. Recover the original prefix and protection from an authoritative
copy before resuming export to a receiver that has lost them. If no retained copy covers the
prefix, report the loss explicitly. Appends and recovery use local state. Keep replication and
restore procedures for the two stores consistent with this ownership transfer.

An in-flight copier can still hold an old sent cursor after a peer completes export and
reclamation advances the floor. If its next read falls below the floor, end the call and
reannounce. A new call can resume when the receiver's own initial ACK covers the floor. Advancing
only the sender would introduce a gap within the old call. [Export send and ACK loops](../sampler/historyexport/exporter.go)

## Implementation and validation gates

The [manual bulk Job](../httpbody/maintenance/README.md#reclaim-selected-sampler-journal-ranges)
can now preview all Sessions and apply only explicit, reviewed ranges. Each page still uses
the [protection and deletion checks](../sampler/README.md#preview-and-reclaim-multiple-journal-pages).
Running a preview does not enable proof issuance. Continuous retention and a zero-entry local
tail remain future work.

**Proposed first trial.** Retain 4,096 entries per Session. In the
[same-snapshot comparison](../sampler/docs/journal_audit.md#december-15-staging-follow-up-utc)
this kept 16 times the 256-entry tail for about 157 MiB more local payload. The remaining
23.04 GiB is an upper bound before exact verification and protection.

For the [candidate Session](../sampler/docs/journal_audit.md#candidate-for-the-first-protected-prefix),
wait for guarded HTTP cleanup and repeat the exact audit. After the rollout checks below,
enable proof issuance for a bounded trial. Confirm a nonzero matching prefix on both sides
before testing local reclamation. Stop on a binding change or verification failure.
Measure WAL and physical space separately from encoded bytes.

1. **Verify reader rollout with deletion disabled.** Check exporters, recovery,
   maintenance and compatible rollback images. Demonstrate old/new
   binaries can overlap before reclamation and fence or drain every incompatible writer and
   maintenance job before issuing the first protection or deleting the first entry.
2. **Preview on retained data.** Report eligible rows, blocks and encoded bytes; quantify
   separately the floors set by export lag, History loss or settlement, diagnostic retention,
   unresolved work, and the recent tail. Compare durable relation size and WAL after a canary
   because deleted tuples and their indexes may remain until PostgreSQL can reclaim space. Use
   preview results to choose the tail and batch limits.
3. **Exercise failure boundaries in real PostgreSQL integration tests.** Compare original
   events and operator reads byte-for-byte for opaque payloads and structurally for protobuf
   fields. Include duplicate admissions without a local journal, sampling recovery without old entries, retry request
   reconstruction, lost-owner settlement, local recovery with History down, and export
   pagination when GC or packing races a reader. Inject a crash after the History commit
   before the export reply or before the local GC commit, peer export racing a stale stream,
   and a receiver cursor below the floor. Prove that neither an older destination nor a plain
   checkpoint permits deletion, and that a future completion cannot remove protected delta
   evidence. Exercise the existing independent HTTP-body policy and command resumption.
4. **Enable bounded reclamation for the reviewed cohort.** Compare sampler DB/TOAST growth, WAL,
   lock waits, command and recovery latency, export backlog, History read errors and measured
   bytes reclaimed. Keep a pause for new garbage collection. After the first deletion, rollback
   requires readers that understand the floor and a History image that honors protection. To
   roll back further, first rehydrate and verify the local prefix. Expand to active Sessions
   only after demonstrating their recovery dependencies stay valid under concurrent appends,
   owner changes and retries.
