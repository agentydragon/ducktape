# Reclaim Sampler journal entries after History export

**Proposal for review.** Transfer the retained evidence for a contiguous Sampler journal prefix to
History. Keep a recent local tail, every unexported entry, and the state Sampler needs to admit
commands, continue a Session, recover an interrupted attempt, and reconstruct a prepared request.
Keep the current event format and cursor. The preview must quantify the space eligible under
these rules before selecting a tail size or enabling deletion.
[Storage ownership discussion](service_and_storage_boundaries.md#who-retains-raw-events-for-each-harness)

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
and cursors, cells, interrupts and notices. The next turn and an independently authorized
`ReadProviderRequest` still use local state. An eligible provider retry reloads the original prepared
request, and a lost host builds fresh reset context within the existing step budget. Uncertain external
effects still settle without automated replay. [Recovery and request
contract](../sampler/SPEC.md#implementation-and-database-ownership) · [Provider request
reads](../sampler/internal/sessionstore/content_request.go) ·
[Recovery](../sampler/internal/sessionstore/recovery.go)

### Duplicate `Admit` and `SamplerAdmin.GetCommand`

New command rows reconstruct the original admission event from the command payload, admission sequence,
origin and timestamp. Legacy rows with NULL admission metadata still read that exact journal entry.
Backfill from the original entry under the Session lock and verify equivalence before advancing past
any such admission. A payload conflict for the same command ID must still fail. [Admission and
checkpoint](../sampler/internal/sessionstore/admission.go)

### Unfinished sampling reconciliation

The persisted dispatch turn and sequence plus `sampler_intent_source` and `sampler_intent_started_item`
reproduce the reverse journal scan. The scan remains a fallback with missing dispatch metadata. Require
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

### `SamplerAdmin.FollowEvents` and History readers

The operator recovery guide uses raw Sampler events, including fragment payloads for retained tool
output. Keep replay from zero, mid-page resume and follow working across the cut. The App's
chronological and delivery views read History, whose public API separately exposes evidence and
settlement/removal ranges. Keep its existing authorization and cursor behavior. [Admin
stream](../sampler/internal/rpc/admin_service.go) · [Recovery
guide](../sampler/docs/blocked_session_recovery.md) · [History
API](../history_service/api/history/history_service.proto) · [App chronological
view](../app/frontend/sessions/chronological_debug.tsx)

### Maintenance

`verify-journal`, journal inventory, `compact-journal` and `prune-http-bodies` need to use the retained
local range. Verification must still flag holes or overlaps within that range and report the reclaimed
prefix separately. [Verifier and repacker](../sampler/internal/sessionstore/compact_journal.go) ·
[Inventory](../sampler/internal/sessionstore/inventory_journal.go) · [Body
pruning](../sampler/internal/sessionstore/prune_http_bodies.go)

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

Add a History operation that verifies and durably protects a contiguous range of original
entries. Bind the proof to the destination store, exact Sampler service writer, Session and
source ID, execution Identity and executor UIDs, and the range. Use the direct service binding
check from HTTP-body maintenance so a retired execution Identity can still be verified.
The operation must never create a binding or authorize a push. Ordinary export still uses live
delegation. At first, compare bounded pages under History's Session lock using a shared,
versioned digest of deterministic `EventEntry` encodings in sequence order. The digest covers
opaque payloads and all event fields. The existing canonical equivalence for an optionally
detached provider HTTP body applies only where the configured diagnostic policy already allows
it. Any missing, settled, removed or mismatched entry stops the provable prefix at the preceding
cursor. A sealed or mismatched Session and unavailable History block reclamation.
[Bound maintenance lookup](../history_service/internal/storage/prune_http_bodies.go) · [HTTP body replay equality](../history_service/internal/storage/http_body.go)

Commit protection before returning the proof. Use the same History lock for appends and
maintenance that could settle or remove protected records. Future completion of an item must
preserve its protected early deltas and linked frames even if the completion arrives in a later
batch. Lossless compaction can continue. Any future explicit Session deletion must coordinate
with the protection and delete both services' retained copies under the Session lifecycle
contract. A proof at cursor zero or a gap near the start may leave a large Session ineligible.
Measure that first. If existing settlement is a material blocker, evaluate recovering the missing
original frames from Sampler before extending the rollout.
[History append and settlement](../history_service/internal/storage/store.go) · [Session deletion target](service_and_storage_boundaries.md#delete-one-session-by-id)

## Reclaim a local prefix

Add a per-Session `reclaimed_through` cursor, initialized to zero, with the destination binding
that owns any reclaimed data. Every cursor after it through `sampler_session.cursor` must have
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
   command deduplication and request reads valid after reopening.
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

## Serve old cursors

Keep `SamplerAdmin.FollowEvents` as the entry point. Within each authorized page, obtain the
floor and its History binding in the same database snapshot as the local range lookup. Above
the floor, read the local suffix. For a cursor below the floor, read the same original
`EventEntry` values from the bound History store, up to the floor, then look up the next page
again. Use a narrow service-to-service read that checks the retained writer and Session binding.
Recheck the Sampler admin grant and Session ownership on every page before using that route.
Keep the public History read policies independent. A moving floor can thereby put the next page
in History without skipping a cursor or emitting a duplicate.

If History is unavailable, return a retriable error for reads that need it. If the bound History
store cannot return a promised entry, report a data-loss error at that range. Never advance
the reader past a gap or return an empty successful page for reclaimed evidence. Local-tail
reads continue through a History outage. Cross-boundary smoke tests must cover the raw tool
evidence used in blocked-Session recovery, including multi-fragment records.
[Current Sampler stream](../sampler/internal/rpc/admin_service.go) · [Current History read coverage](../history_service/README.md#read-and-follow-one-session)

## Implementation and validation gates

1. **Ship readers and an additive migration with deletion disabled.** Update Sampler exporters,
   admin reads and maintenance, History proof and protected reads, and the compatible rollback
   images. Backfill command admission metadata or record ineligibility. Demonstrate old/new
   binaries can overlap before reclamation and fence or drain every incompatible writer and
   maintenance job before issuing the first protection or deleting the first entry.
2. **Preview on retained data.** Report eligible rows, blocks and encoded bytes; quantify
   separately the floors set by export lag, History loss or settlement, diagnostic retention,
   unresolved work, and the recent tail. Compare durable relation size and WAL after a canary
   because deleted tuples and their indexes may remain until PostgreSQL can reclaim space. Use
   preview results to choose the tail and batch limits.
3. **Exercise failure boundaries in real PostgreSQL integration tests.** Compare original
   events and operator reads byte-for-byte for opaque payloads and structurally for protobuf
   fields. Include legacy admissions, sampling projection versus reverse scan, retry request
   reconstruction, lost-owner settlement, recent tail reads with History down, and cross-floor
   pagination when GC or packing races a follower. Inject a crash after the History commit
   before the export reply or before the local GC commit, peer export racing a stale stream,
   and a receiver cursor below the floor. Prove that neither an older destination nor a plain
   checkpoint permits deletion, and that a future completion cannot remove protected delta
   evidence. Exercise the existing independent HTTP-body policy and command resumption.
4. **Enable bounded reclamation for the reviewed cohort.** Compare sampler DB/TOAST growth, WAL,
   lock waits, command and recovery latency, export backlog, old-cursor read errors and measured
   bytes reclaimed. Keep a pause for new garbage collection. After the first deletion, rollback
   requires readers that understand the floor and a History image that honors protection. To
   roll back further, first rehydrate and verify the local prefix. Expand to active Sessions
   only after demonstrating their recovery dependencies stay valid under concurrent appends,
   owner changes and retries.
