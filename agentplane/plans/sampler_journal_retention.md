# Decide who retains exported Sampler journal entries

**[Operator hold](task_dag.md#sampler_journal_prune_trial--test-one-protected-prefix).** Staging backups are disabled and deleted. Only the read-only audit may proceed. Do not re-enable backups, issue protection, reclaim entries or retire rollback support.

## Decision and preview

1. Repeat the [exact audit](../sampler/docs/journal_audit.md) after [HTTP cleanup](../debug/storage/2026_12_19_cleanup.md#http-body-cleanup). Start with a 4,096-entry tail. The [December comparison](../debug/storage/2026_12_19_cleanup.md#same-snapshot-tail-comparison) predates the journal rewrites. Recheck even the [idle candidate](../debug/storage/2026_12_19_cleanup.md#why-exact-matches-fell-short).
2. Report matching whole rows, APB blocks and encoded bytes. Separate tail, export lag, binding, inline diagnostics, gaps, History settlement or removal, unresolved work and inspection limits. If early settlement blocks material savings, evaluate recovering original frames from Sampler first.
3. Bring the [ownership options](service_and_storage_boundaries.md#who-retains-raw-events-for-each-harness) to the operator. Keep both journals, read older entries from the producer, or transfer an exact protected prefix to History. Prefer a bounded local tail when History can preserve originals. Account for independent restores, export-disabled deployments and [whole-Session deletion](service_and_storage_boundaries.md#delete-one-session-by-id) across both stores.
4. Decide tail and batch limits from the preview. Keep the full transcript, recent tail, unexported entries and [continuation state](../sampler/docs/continuation_storage.md#retention-design) for the first trial. Continuous reclamation and [releasing the transcript or last local entry](service_and_storage_boundaries.md#minimal-sampler-retention) need separate recovery designs.

### Staging preview, 2027-01-01

The exact audit completed at 13:09 UTC on the PostgreSQL primary (Action
`0f9c4b13-0450-477b-aeff-08bc1c0378a1`). Serving Sampler and History revisions were
`82b1aa0` and `cc8e443`. The audit used independent read-only snapshots, a
4,096-entry retained tail, and limits of 200 Sessions, 10,000 entries per Session,
and 256 MiB of encoded bytes per Session.

| Matched scope            | Sessions with a nonzero exact prefix | Whole local rows (total) | APB blocks (included) | Local encoded bytes |
| ------------------------ | -----------------------------------: | -----------------------: | --------------------: | ------------------: |
| All inspected            |                                  181 |                   22,731 |                21,657 |         124,406,578 |
| Quiescent when inspected |                                  175 |                   22,156 |                21,082 |         120,186,171 |

The audit matched 1,782,337 entries across the sampled Sessions. The 200-Session
list was truncated, and 176 of the inspected Sessions hit an inspection limit.
Among first stopping reasons, 19 Sessions were bounded by the tail, four stopped
at a block crossing the tail, and one reached the audited boundary with a
matching unprotected prefix. The tail held 750,622 entries and measured export
lag was zero. No binding, inline diagnostic, gap, History settlement, removal,
missing entry, or mismatch stopped a prefix within the inspected bounds.

191 Sessions were quiescent. Reasons for excluding the other nine Sessions from
the quiescent subset overlap: six had a live owner; four each had an active turn,
active command, queued command, or unresolved intent; three had a recovery block.
These counts describe the inspected snapshots, not all Sessions or the state under
a reclamation lock.

The audit established zero reclaimable bytes. Exact matching does not verify
durable protection, and local encoded bytes do not measure physical space that
deletion would free. The operator hold below remains in force.

## Implementation and validation gates

**One idle Session only.** Require operator selection of History ownership, explicit approval for the bounded trial, release of the backup hold and [verified recovery from a staging base backup and archived WAL](storage_representations.md#verify-archive-recoverability). PostgreSQL fixture restores cannot discharge this gate.

### Before issuing protection

- Record deployed Sampler, History, maintenance and supported rollback image digests. Verify mixed versions with deletion disabled. Fence incompatible readers and writers, including old HTTP Jobs and orphaned Pods. Check [maintenance guards](../journal/maintenance/README.md#reclaim-selected-sampler-journal-ranges).
- Require a nonzero exact prefix on both sides. Check operator access through deployed [`ReadSessionEvents` and `FollowSession`](../history_service/api/history_service.proto), including fragmented tool output, settlements and explicit removals. Check opaque bytes exactly and protobuf fields structurally. A [data ACK, completed-export checkpoint](../sampler/SPEC.md#evidence-and-continuation) or summary cannot prove original frames survive.
- Verify [command deduplication from `sampler_command` alone](../sampler/internal/sessionstore/admission.go), conflict rejection, byte-identical [prepared request retries](../sampler/internal/sessionstore/content_request.go), step budgets, command resumption without diagnostic bodies and [lost-owner recovery](../sampler/internal/sessionstore/recovery.go) with History down. Never replay an uncertain effect.
- Require quiescence under lock. [Dispatcher close or archive](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state) cannot exclude late admitted work. Pin Sessions with setup, active or queued work, unresolved intents, cells, handles, interrupts or recovery blocks.

### Bounded trial

1. [Protect one page](../sampler/README.md#protect-a-journal-prefix-in-history) against the [pinned History database and binding](../history_service/README.md#protect-original-sampler-journal-entries). Require exact digest verification for every cursor. Stop on a seal, binding change, unavailable History or mismatch. After a lost reply resume at the locally committed cursor.
2. [Reclaim one page](../sampler/README.md#reclaim-one-protected-journal-page) with at least 4,096 entries left locally. Cap by completed export, verified prefix and tail. Bound rows, bytes and lock time. Check that [whole-record deletion and floor advance](../sampler/internal/sessionstore/reclaim_journal.go) remain atomic across live block sealing, concurrent appends and failure after physical deletion.
3. Verify exactly one local entry per cursor above the floor, no renumbering or new event, unchanged source ID and complete History replay including timestamps, origin sequences, record and fragment IDs. Check continuation after reopening. Race a stale exporter against reclamation and require a new announcement covering the floor before it resumes.
4. Pause before expanding. Measure heap, TOAST, WAL, lock waits, space reuse, command and recovery latency, export backlog and History read errors. Compare with the encoded-byte estimate. The [bulk Job](../sampler/README.md#preview-and-reclaim-multiple-journal-pages) requires its own reviewed ranges.

### Recovery and expansion

- Pause reclamation before restoring or replacing History. Verify the pinned UUID, binding, durable data and protection through **every** reclaimed floor, including idle Sessions with current checkpoints. Block affected exports on missing coverage and report the receiver cursor and local floor. Restore original entries and protection from an authoritative copy or report loss. If only the snapshot is stale, reannounce.
- After protection, require History rollback builds to preserve the store UUID and protected frames. After deletion, preserve command and recovery projections and require floor-aware Sampler readers, exporters, maintenance and recovery. Rehydrate and verify prefixes before any older Sampler rollback.
- Before considering active Sessions, prove [sampling reconciliation](../sampler/internal/sessionstore/sampling_recovery.go) across concurrent writes, owner changes and retries. Every allowed writer must persist dispatch turn, sequence, sources and started items transactionally. Dispatch metadata alone cannot certify complete projections. Keep the Session pinned until settlement if evidence is incomplete.

[PostgreSQL regression coverage](../sampler/docs/journal_audit.md#regression-coverage) · [Blocked Session recovery](../sampler/docs/blocked_session_recovery.md)
