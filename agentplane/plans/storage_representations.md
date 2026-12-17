# Storage representations, content sharing and compression

**Storage design follow-up, requested 2026-11-12.** Reduce the physical cost of retaining
Agentplane activity, including the several representations of the same content in central sampler,
History and hosted harnesses. The broader content ownership and sharing work remains a design
follow-up. The historical HTTP body migration and ongoing WAL investigation below are active work.
This plan does not select a shared storage service or authorize a data reset.

**Current operator direction, December 17, 2026.** Agentplane backups have been disabled and
deleted for now. Do not re-enable them without new operator direction, and do not delete Sampler
journal entries. Backup schedules, archive headroom and restore points described below are
historical measurements or future validation requirements; they do not establish current backup
coverage.

Coordinate durable content ownership with the
[authored-conversation design](task_dag.md#agent_authored_conversations_design--conversations-agents-act-on-through-tools).
Keep harness-specific diagnostic activity separate from an optional authored conversation that an
agent communicates through. Storage efficiency must not require forcing divergent harnesses into
one user-visible transcript schema. Local improvements need not wait for that broader design.

## Measured targets

Read-only staging measurements on 2026-11-13, approximately 05:43–05:52 UTC, after removing old
sampler request snapshots and running `VACUUM FULL`. MB below means 1,000,000 bytes. Table sizes
include indexes and TOAST; payload figures count stored column values and exclude that overhead.
Uncompressed JSON repetition is not a prediction of physical savings. These are a dated baseline,
not current capacity figures.

| Representation                                |                                                                                  Measured cost | Opportunity                                                                                                                  |
| --------------------------------------------- | ---------------------------------------------------------------------------------------------: | ---------------------------------------------------------------------------------------------------------------------------- |
| History ordinary events                       |                                                1,009 MB table; 760 MB payloads; 110 MB indexes | Share bodies and reduce small-event overhead                                                                                 |
| Sampler response evidence within those events | 76 MB raw transport payloads, 121 MB parsed stream-event payloads, 33 MB final sampling audits | Stop retaining the same response through each encoding; the audits' `events` arrays contain another 77 MB before compression |
| Sampler progress observations                 |                                                            63 MB payloads, plus row/index cost | Reduce or compress repeated operation identifiers and boundary/progress bookkeeping                                          |
| History projection chunks                     |                                    476 MB table: 296 MB text, 76 MB indexes, 54 MB key columns | Share content with source observations; improve granularity of small chunks                                                  |
| History event blocks                          |                      377 MB table; 314 MB gzip payloads retaining 2.95 million original events | Packing retains both native and semantic representations; compression alone does not remove those copies                     |
| Projection evidence and native links          |                                                      442 MB combined, including 209 MB indexes | All 1.43 million native-link rows repeat four keys already held in their evidence rows                                       |
| Projection manifests                          |                             180 MB for 733,134 revisions, including an 83 MB primary-key index | Reduce revision/key overhead while preserving immutable body references                                                      |
| Projection entities                           |                                           191 MB, including 87 MB JSON state and 72 MB indexes | Review repeated reference fields and necessary indexes                                                                       |
| GitHub webhook receipts                       |                                                 About 731 MB; 583 MB compressed payload values | About 145,000 deliveries repeat 3,980 distinct repository objects and seven sender objects                                   |
| GitHub normalized event/current state         |                                                                          About 247 MB combined | 131,243 current payloads equal their referenced event payloads, duplicating 57.8 MB of stored values                         |

Concrete content equality: a 1,629,022-byte tool output in Session
`787670a2-3b8f-4101-970b-e9f76fbe34b8` appears in native completion cursor 146413,
semantic completion cursor 146414 and projected output owner cursor 146406. Those values occupy
632,979, 526,797 and 632,335 stored bytes respectively: 1,792,111 bytes for three representations,
before row/index overhead. Another identical 455,262-byte output appears in 20 rows across five
Sessions. Distinct calls remain distinct observations even when their result bodies are equal.

Whole projection chunks of at least 1 KiB have only about 7 MB of repeated stored text internally.
Deduplicating just that table misses the larger duplication across representations. Its 511,780
text chunks include 449,883 smaller than 256 encoded bytes, so row/key/index costs matter too.
Manifests already share existing prefix chunks; summing their cumulative `content_bytes` incorrectly
counts those prefixes repeatedly.

Webhook repository objects account for 775 MB of uncompressed JSON text, including 754 MB of exact
repetition; sender objects add about 149 MB of repeated text. Exact complete receipt duplicates
account for only about 5 MB of stored payloads. Shared subobjects and retention are larger targets
than whole-receipt deduplication alone.

The [earlier investigation](../history_service/debug/2026_11_12_retained_request_amplification.md)
and [packing rollout](../history_service/debug/2026_11_12_event_packing_rollout.md) provide context;
their earlier capacity snapshots precede this baseline. The obsolete inline request snapshots are
already removed. Response logging and cross-representation body sharing remain open.

## November 24 recurrence and storage decision

History accumulation predates block packing. On October 11 the staging dry run found **12.8 million
streamed-delta rows and 2.68 GB of payload** eligible for settlement across 50 of 62 Sessions.
This measured redundant payload that completions could replace. It excluded indexes and other event
kinds. [Staging settlement measurements](https://github.com/agentydragon/ducktape/pull/10061)

On November 11, before the first History block writer, `session_event` alone occupied **4,937 MiB**
(1,836 MiB heap, 780 MiB indexes, 2,321 MiB TOAST). After intervening cleanup, the November 13
03:13 UTC pre-packing snapshot counted **4,173,159 logical events and zero blocks**. History
occupied 5.75 GB and `session_event` occupied 4.41 GB. The first packing pass converted 2,953,091
historical events. After packing and full vacuum, History occupied 4.32 GB, a 24.9% reduction.
These are dated snapshots across maintenance, so their difference cannot establish an ingestion
rate. [November 11 relation inventory](../debug/2026_11_11_staging_storage_exhaustion.md#storage-measurements)
and [November 13 packing and vacuum measurements](../history_service/debug/2026_11_12_event_packing_rollout.md#historical-maintenance).

On November 11 the staging PostgreSQL volume filled at 16 GiB. History event rows, sampler
events and intents, and GitHub deliveries were the largest measured relations. On November 24
the operator reported another exhaustion and a volume expansion from 24 to 48 GiB. Across the
measured 24-hour interval, databases grew by 7.99 GiB in total, including 4.37 GiB in
`sandbox_service` (History) and 3.57 GiB in `central_sampler`. At inspection, History's
`session_event` occupied 6.57 GiB and the sampler's `sampler_event` occupied 4.63 GiB,
including indexes and TOAST. Those are relation sizes at one instant. The daily changes above
were measured per database. Compare the [November 11 incident](../debug/2026_11_11_staging_storage_exhaustion.md),
[November 12 amplification investigation](../history_service/debug/2026_11_12_retained_request_amplification.md)
and November 13 measurements above.

Use [History packing](https://github.com/agentydragon/ducktape/pull/19805) and
[sampler journal blocks](https://github.com/agentydragon/ducktape/pull/19801) as the stopgap
baseline. On November 24 both implementations had merged and staging activation was pending
([History](https://github.com/agentydragon/ducktape/pull/19822),
[sampler](https://github.com/agentydragon/ducktape/pull/19827)). Both writers produced blocks in the
[December 14 samples](#why-ordinary-rows-still-churn). Those samples do not establish
the first activation time or coverage of historical backfill. The [CNPG table graphs](https://github.com/agentydragon/ducktape/pull/19816)
can show which relations continue to grow. Report bytes per retained event alongside bytes/day
so a quieter day or space reused after vacuum does not masquerade as a better representation.

Evaluate whether an existing storage engine or library can own cross-record compression behind
operations such as append an exact value, fetch by cursor or reference, and scan an ordered range.
Exercise repeated tool schemas, shared conversation prefixes and content blocks, and streams of
small events with similar structure but distinct values. Compare the two service-owned packers
against storage engines with compressed ordered blocks and standard column or segment formats.
Prefer compression metadata owned by the engine or stored with the segment. An application-managed
shared dictionary would require training, versioning, and retaining the matching decoder dictionary
for every readable value. Revisit that option if measurements justify owning that lifecycle.
Evaluate immutable content references separately using the sampler's existing content store or
the [catalog proposal](https://github.com/agentydragon/ducktape/pull/19800). Consider
staying on PostgreSQL, separating payload storage from its transactional index, or moving to another
backend. Compare combinations when they address different measured costs.

Use the same representative workload for each candidate. Count payloads, reference tables,
indexes and duplicated service copies toward total physical bytes. Measure append cost, bounded
point and kind-filtered range reads, sequential recovery/export reads, and whole-session deletion. Demonstrate exact replay through
a retry and a reader restart. Compare operational costs, including atomic publication of a value
and its reference, retention and deletion, restore, and mixed-version rollout. Present the simplest
option that meets those contracts, its measured advantage over the stopgap, and which custom
storage code it would retire. Keeping the stopgap is an available outcome.

## Design work

The [architecture review](service_and_storage_boundaries.md#who-retains-raw-events-for-each-harness)
leaves long-term journal ownership open. Direct packing preserves the event contract.
The [Sampler retention proposal](sampler_journal_retention.md) describes what History would
have to preserve before Sampler could reclaim an exported journal prefix.

### Estimate the exported Sampler prefix

On December 14 a read-only staging replica query matched all 132 Sampler Sessions to
History by Session and source ID. Each local export checkpoint covered its observed tip
and History had reached at least that cursor. No matching Session had a recorded removed
or settled range. The query stopped at the earliest of those ranges, the local tip,
the export checkpoint and the History cursor. It counted whole blocks only.

| Sampler state                                    | Sessions | Whole blocks | Encoded payload bytes | Bytes outside a sample 1,024-event tail |
| ------------------------------------------------ | -------: | -----------: | --------------------: | --------------------------------------: |
| No active turn, active command or recovery block |      125 |      952,160 |        26,847,949,590 |                          26,799,994,060 |
| At least one of those flags                      |        7 |      229,213 |         7,491,154,301 |                           7,488,027,895 |

These are sums of PostgreSQL column sizes, excluding indexes, row overhead and ordinary
entries. The illustrative tail excludes any block touching the last 1,024 cursors.
The two databases were read at different instants. The roughly 25 GiB in the first group
is a candidate pool. The query did not inspect pending work, legacy admissions, diagnostic
holds or exact event content. HTTP body migration can change the encoded size. Verify
the original entries and every recovery dependency before choosing a retention policy.
No prefix has durable History protection or approval for deletion.

#### Sampler audit rollout

**Staging, December 15 at 22:20 UTC.** A read-only `LIMIT 0` query against `session_history`
accepted the Environment columns. Selecting `sandbox_namespace`, `sandbox_name` and
`sandbox_uid` failed on the first column. [History migration 36](../history_service/internal/migrations/history/00036_drop_sandbox_columns.sql)
dropped all three. [#25031](https://github.com/agentydragon/ducktape/pull/25031) changed
the [binding query](../sampler/internal/sessionstore/journal_audit.go) to match
`environment_name` and `environment_uid` as [History does](../history_service/internal/storage/protection.go).
This affects `audit-journal` and the [former writer comparison](../sampler/internal/sessionstore/prune_legacy_writer.go).
The ordinary [HTTP handoff RPC](../history_service/internal/ingress/http_body_maintenance.go) is independent.

**December 15 at 23:29 UTC.** Both staging replicas ran the image built from `7db404d`.
A [read-only audit](../sampler/docs/journal_audit.md) pinned to their image digest checked
one idle Session. Sampler, its export checkpoint and History agreed at cursor 998.
All 256 inspected entries matched exactly across four Sampler blocks. The audit stopped
at its entry limit before cursor 257. It found no History protection and reported zero
reclaimable bytes. This verified the shared query for the current writer. The former
writer still requires a separate comparison with its original ServiceAccount namespace,
name and UID.

### Avoid writing History events twice

[History append](../history_service/internal/storage/store.go) now settles the pending batch
against the durable prefix and [writes complete blocks directly](../history_service/internal/storage/pack.go)
for every configured kind. [History](https://github.com/agentydragon/ducktape/pull/24740)
and [Sampler](https://github.com/agentydragon/ducktape/pull/24742) also seal profitable partial
blocks at commit. History still writes an ordinary tail when there are too few entries or
compression saves too little. A later seal deletes the ordinary rows it consumes.

Measure WAL per event by append size and event kind across checkpoints. Compare table, index
and TOAST growth, Session lock time and append latency. The estimate for unwritten rows uses
wire length, so check large compressible frames against PostgreSQL’s actual storage costs.
Use the distribution of small appends to evaluate any further batching. Preserve timely
acknowledgements, exact replay, filtered reads and rebuilt Threads.

### Make raw HTTP capture optional

The [Sampler capture settings](../sampler/README.md#provider-http-diagnostics) and
[History retention window](../history_service/README.md#runner-ingress) apply across provider
APIs. Native harness frames, request recipes and provider-side `store` are separate decisions.
Check release after handoff and the seven-day window on new staging traffic before each
historical maintenance run.

For normal production, propose **release after export** in the sampler and **none** in History.
When both choices are explicit, the deployment can skip capture at the source and save both
the temporary write and the transfer. Pin that choice for the attempt. An unreachable History
never implies a discard decision. With export disabled, choose local capture or no capture
explicitly. There is no handoff to wait for.

For time-limited debugging, pair **release after export** with a **duration**. History becomes
the only place to inspect the exchange after handoff. Its time limit applies to its own copy.
The sampler can hold pending bytes longer during an outage, or keep them indefinitely if
configured to do so. These two settings alone cannot guarantee a deletion deadline across
both stores.

If History is restored behind the released prefix, replay the immutable events and report
unavailable diagnostics explicitly. A missing body must never cause a provider or tool call
to run again. Define backup retention and check expiry on restore. A change of destination
cannot inherit another receiver's acknowledgement.

#### Complete the historical HTTP body migration

The remaining work covers old inline `provider_wire/received` fragments in both journals.
Keep the capture, handoff and retention settings for new traffic in service. Deployment alone
does not start a rewrite.

**December 14 staging canary completed.** The [read-only History lookup](../history_service/internal/ingress/http_body_maintenance.go)
confirmed receipt for an idle Session whose original Identity had retired. The History
maintenance run had already removed the expired inline bodies when
[Sampler](../sampler/historyexport/http_body_handoff.go) checked the acknowledgement.
Both journals still had 998 contiguous events after cleanup. The 875 non-HTTP events, HTTP
metadata and 123 body digests matched before and after. Repeat previews found no remaining
inline bodies or skipped ranges in this Session.

| Store   | Blocks rewritten | Stored payload bytes saved | WAL bytes attributed to block updates |
| ------- | ---------------: | -------------------------: | ------------------------------------: |
| Sampler |               20 |                    266,924 |                               835,084 |
| History |               14 |                    244,847 |                             1,138,595 |

**December 14 staging run.** The [bulk Job](../httpbody/maintenance/README.md) started
in preview mode at 22:23 UTC. At 22:50 UTC Sampler had scanned 3,226,595 of 77,701,873
opening cursor positions and estimated 283,114,972 bytes of payload savings. The preview
stopped early at operator request. History never started in that run.

The replacement Job started applying at 22:52 UTC at 1 MiB/s with the same 88 GiB per-disk
archive threshold. Sampler reported live handoff and 10,289,181 payload bytes saved after
one minute. History starts only if Sampler succeeds. The most recent successful base
backup was December 13. Continuous archiving was healthy at launch. Check both phase
summaries, skipped ranges and subsequent backup coverage before declaring completion.
Do not add preview estimates to committed savings.

**December 15 staging check, 21:05 UTC.** The December 15 base backup completed and
continuous archiving was healthy. Two archive disks were below 88 GiB. The paused
Sampler run reported 3,075,844,389 payload bytes saved and one failed handoff.
History retained 29 Sessions for a single former Sampler ServiceAccount UID. Only
the failed Session still existed in Sampler. Both stores recorded cursor 970.
The current service URI could not confirm the old binding, leaving 134 fragments
pending and zero replacements for that Session. Equal cursors do not prove receipt.
Recheck the overlap. The [former writer procedure](../httpbody/maintenance/README.md#clean-up-a-former-sampler-serviceaccount)
needs the [verified Sampler image](#sampler-audit-rollout) even for preview.
Wait for the current Job to end and the [archive guard](#restore-archive-headroom) to clear
before starting another Job.

**December 17 staging follow-up.** The former-writer preview, apply and verification jobs are
complete. The History-only apply reached 25.6% before the primary changed at 03:07 UTC; it had zero
failures and 234 skipped ranges. A guarded History-only apply resumed at 06:09 UTC with initial
readings of `archive OK`, zero replica lag and a 1 MiB/s scan rate. Those guard readings do not
establish a current base backup or a restore point. Agentplane backups remain disabled and deleted;
do not re-enable them. After any primary change or restart, save the previous Job results, confirm
the old Job and Pod are stopped, recheck the primary and current guard readings, and create a fresh
guarded Job. It rescans from the beginning while retaining already committed replacements. Review
the fresh summary and all skipped ranges. This body cleanup does not authorize Sampler journal GC.

Ordinary Sampler previews use the local checkpoint. Release only the prefix confirmed by live
History, even if a restore moved History behind that checkpoint. Apply requires the receiver
to confirm the recorded writer, Session, journal source, executor and original Identity
including UIDs. A mismatch
must leave the bytes in Sampler. A same-name successor cannot act as the original Identity.
The lookup cannot bind a writer, reopen a seal or advance a cursor. Check History expiry
independently. Repeat both previews and verify the event and digest checks after each run.

Use both source bytes and changed blocks to estimate update WAL. The canary and an earlier
Sampler sample imply 1.67–2.21 bytes per source byte or 42–63 kB per changed block. Treat these ratios
as planning estimates. Allow separately for commits and vacuum. Budget close to raw WAL size
for packed rewrites before accounting for archive replication. Compare measured WAL with
payload savings and the available headroom during the run.
Smaller payloads allow reuse after vacuum without guaranteeing a smaller filesystem footprint.

1. **Budget the run.** Compare compressed bytes rewritten and saved with WAL generated,
   vacuum progress and actual free space. Allow for live traffic, scheduled backups, archive
   replication and placement on each disk. Review backup coverage and restore options. Pace
   bounded batches and recheck cumulative usage between them. The guard limits immediate
   pressure but cannot reserve space for future writes.
2. **Finish both journals.** Drain pending exports and investigate every malformed, oversized,
   changed, busy or otherwise skipped range. Collect missing handoffs separately from successful
   scans. For a [former ServiceAccount writer](../httpbody/maintenance/README.md#clean-up-a-former-sampler-serviceaccount),
   verify and release every overlapping Sampler Session before running History expiry for that
   exact writer UID. Include History-only Sessions in the inventory. History applies the
   current retention window from each original capture. Repeat the
   full scan once the last inline capture has aged out of the seven-day staging window.
3. **Prove completion before removing readers.** Independently audit ordinary rows and packed
   blocks in both journals. Require zero legacy inline bodies, pending legacy exports and
   unresolved skips. Verify detached formats separately. Check supported rollback images and
   restores. Keep a compatible restore image for older backups until they expire.
4. **Remove the temporary paths.** Delete both HTTP body prune commands, the maintenance RPC
   and client, former ServiceAccount selector and one-Session comparison, workstation publisher,
   legacy converters and readers, and their dedicated tests and documentation. Keep the shared
   manual Job renderer, control and monitor guards, Mimir access, and `http_body_monitor` role
   while guarded Sampler journal reclamation still uses them. Retire those shared paths and
   credentials only after both HTTP cleanup and journal reclamation are retired. Reconcile the
   Remove the Job's Mimir egress policies. Reconcile the temporary `http_body_monitor` role to
   `ensure: absent` before removing the managed role and credentials. Remove obsolete database
   support with forward migrations. Preserve
   current capture and compression, delegated export, handoff acknowledgements, digest reads,
   replay and History expiry. Remove this checklist when retirement is complete.

#### Measure steady-state WAL production

Compare ordinary traffic over multiple checkpoints, excluding migration runs. Record
`pg_stat_wal` deltas and group `pg_stat_statements` WAL by database, operation and relation.
Check counter resets and statement evictions. Report WAL per hour and per event, including
the share outside tracked statements. Compare full-page images, table and TOAST growth,
archive compression and replication.

Use the largest contributors to choose the next write-path experiment. Compare identical
workloads for WAL, stored bytes, append latency, recovery and replay before rollout.

**December 14 staging baseline.** At 18:16 UTC, the primary had generated 111.5 GiB of WAL in
29 h 14 min since its restart, averaging 3.8 GiB/h (91.6 GiB/day). Top-level statements account for
82.7 GiB (74%). The statement counters started with the primary and reported zero evictions.
A second sample 56 seconds later added 159 MiB. Use a longer window for capacity estimates.
The 29-hour window includes scheduled backup and background maintenance.

- History generated 43.9 GiB of attributed WAL, including 22.5 GiB inserting ordinary events,
  6.6 GiB inserting packed blocks and 1.5 GiB deleting ordinary events. The writer inserted events
  before sealing their tail.
- Sampler generated 30.2 GiB of attributed WAL. The append-and-advance statement generated 13.3 GiB,
  and the statement that packed and deleted the tail generated 8.0 GiB. Table counters recorded
  10.9 million ordinary event inserts and about as many deletes. The two HTTP-body insert statements
  generated 1.5 GiB combined. Evaluate body retention against its own footprint and handoff requirements.
- The cluster recorded 8.1 million full-page images and 376 checkpoints, including 100 requested,
  with `wal_compression=off`. The original counters cannot attribute the remaining 28.8 GiB.
  [Later WAL samples](#separate-statement-wal-from-page-images) distinguish maintenance
  and page images from statement accounting.

**December 14 rollout.** Both staging replicas of
[History](https://github.com/agentydragon/ducktape/pull/24696) and
[Sampler](https://github.com/agentydragon/ducktape/pull/24698) were ready by 18:40 UTC on
revisions `c2d06cd` and `4b62b2d`, respectively.

Between 18:43:17 and 19:02:01 UTC, the primary generated 4.20 GiB of WAL (323 GiB/day at that
interval's pace, versus the 91.6 GiB/day baseline). Top-level statements accounted for 41% of
the bytes. History rose from 36.1 to 74.9 GiB/day and Sampler from 24.8 to 47.3 GiB/day in
statement-attributed WAL. The interval included 449,319 full-page images and eight checkpoints,
six requested. The WAL and statement counters kept their reset times and reported zero statement
evictions.

Statements inserting ordinary journal rows reported 272,476 rows in History and 45,809 in
Sampler. The respective aggregate cursors advanced by 300,439 and 329,611. The Sampler-to-History
export gap grew from 2,309 to 47,685 cursor positions. This short, busy interval measures
observed write shapes and WAL cost. Repeat at comparable event volume, payload mix and checkpoint
activity over a normal backup cycle to estimate the writer changes' effect on WAL.

#### Identify the cost of short History appends

On December 14 from 19:29:52 to 19:30:37 UTC, History advanced 3,967 cursors in
556 appends. It inserted 3,786 ordinary rows. Packing deleted 3,463 rows in 119 calls,
while settlement deleted 110. The 102 complete blocks sampled entirely within that
window held 3,264 events. Their 5,211,109 bytes of protobufs compressed to 964,312
payload bytes. A 32-entry boundary-record block spanned 82.7 cursor positions on
average because kinds interleave. A 64-entry page can leave several incomplete tails.

The [heartbeat change](https://github.com/agentydragon/ducktape/pull/24719) stopped a
temporary empty receive queue from ending a Sampler transaction. [Explicit batches](https://github.com/agentydragon/ducktape/pull/24733)
then let History advertise a transaction budget and acknowledge a bounded batch after commit.
By the second sample, staging had the [deployment settings](https://github.com/agentydragon/ducktape/pull/24735),
[runtime enforcement](https://github.com/agentydragon/ducktape/pull/24736) and both partial
block writers. Both services ran revision `98c0920`. Sampler read at most
64 entries per page. History accepted up to 128 entries or 1 MiB per transaction.

| Staging counter delta, December 14 UTC             | 19:29:52–19:30:37 | 21:30:40–21:31:55 |
| -------------------------------------------------- | ----------------: | ----------------: |
| Aggregate History cursor advance                   |             3,967 |            29,000 |
| Cursor advances per append                         |               7.1 |              14.3 |
| Ordinary inserts / cursor advance                  |             95.4% |             44.2% |
| Previously persisted rows deleted per packing call |              29.1 |              15.3 |

Count appends by the statement that sets `session_history.source_id` and `last_cursor`.
Count packing deletes by the cursor-array delete, excluding range settlement. The counters
cover all History writers. The short intervals differ in traffic and payload mix, so they
cannot isolate the effect of framing. In the second interval Sampler advanced 26,934 cursors
and the aggregate export gap fell from 162 to 15. Ordinary inserts, block inserts and
ordinary deletes together produced 59.2 MiB of statement WAL (2,141 bytes per History cursor
advance). These three statements omit projection, body storage and maintenance.

#### Separate statement WAL from page images

In the second interval PostgreSQL generated 194.8 MiB of WAL with one requested checkpoint.
Top-level statements accounted for 85.5%, including 107.0 MiB in History, 49.7 MiB in Sampler
and 7.6 MiB in Notifications. There were no statement evictions or counter resets.
The bounded `pg_waldump` scan of the corresponding flush positions decoded 193.8 MiB of
records, including 84.5 MiB of full-page images (43.6%). Hint-bit records alone contained
44.4 MiB of images. Record types overlap statement attribution. The WAL positions and
statistics were read separately and the statistics can lag.

Maintenance varies substantially between windows. In a 40-second sample starting at
19:30 UTC, 19.1 MiB of 42.1 MiB fell outside statement counters. Visibility and hint-bit
records on History's `session_http_body` accounted for 17.5 MiB of WAL as autovacuum finished
at 19:30:06. In the preceding 256 MiB of WAL address space, vacuum pruning of `session_event`
and hint images on its TOAST relation accounted for 20.9 MiB. These samples show why the
unattributed share varies. They cannot retrospectively assign the earlier 4.20 GiB burst.

#### Compare full batches with the same input

A December 14 disposable PostgreSQL 18.6 experiment called the real History `Store.Append`
with the same 4,096 events at each batch size. Each run used a new Session and began after
a checkpoint. We measured the difference in WAL insert positions across appends, then read
back every entry and replayed the last batch. Both checks passed in all runs. The order was
64, 512, 512, 64, 64, 512. The table gives medians of three runs per size.

| Input                                                                                                                   | WAL bytes at 64 | WAL bytes at 512 | Reduction |
| ----------------------------------------------------------------------------------------------------------------------- | --------------: | ---------------: | --------: |
| [Repeating payloads and order](https://app.buildbuddy.io/invocation/79df940f-be58-4414-9389-cd8fb94cedb7)               |       1,183,000 |          231,680 |     80.4% |
| [High-entropy payloads and randomized order](https://app.buildbuddy.io/invocation/1539743d-25b7-4509-9408-979ee4dbf885) |      11,690,328 |        7,066,232 |     39.6% |

The streams mixed native frames, progress and 3,840-byte provider boundary records in
roughly 2:3:3 proportions. Both used 32-entry per-kind targets, a 2 MiB boundary target
and 64 KiB for other kinds. The test used replica WAL level, full-page writes and no WAL
compression. Staging uses logical WAL. This isolates the writer on full pages and excludes
transport, projections and HTTP body handoff. A live exporter reads the available prefix
without waiting to fill a page, so sparse Sessions may see little change.

#### Staging results for larger batches and WAL compression

[Sampler and History](https://github.com/agentydragon/ducktape/pull/24757) both rolled to
512 entries on December 14. History reserves framing within its 4 MiB limit. The queue still
holds 16 frames. Sampler loads bodies before splitting a page and can now process 2,048 events
per turn across four pages. Watch peak memory and quiet Sessions' export delay under load.

[PostgreSQL reloaded LZ4](https://github.com/agentydragon/ducktape/pull/24763) at 22:05:22 UTC
without restarting. Both samples below used 512 entries and a 1 GiB checkpoint budget. Each
crossed two scheduled checkpoint starts and no requested checkpoints.

| December 14 UTC   | Compression | History advances | Cluster WAL | WAL bytes per advance | Image bytes per record carrying images | Image share of decoded WAL |
| ----------------- | ----------- | ---------------: | ----------: | --------------------: | -------------------------------------: | -------------------------: |
| 21:53:34–21:59:55 | Off         |           39,641 |   261.8 MiB |                 6,926 |                                  4,134 |                      39.6% |
| 22:08:30–22:15:23 | LZ4         |          116,819 |   500.7 MiB |                 4,494 |                                  3,219 |                      25.3% |

Keep LZ4 provisionally. Image bytes per image-bearing record fell 22%. Page contents and
images per record can vary. Sampler and History redeployed during the second window, which
also had nearly three times the cursor advances. The cluster-wide ratio includes unrelated
writers. These observations cannot isolate compression savings. The physical replica caught
up by the end and the archiver reported no new failures in either interval. Compare compressed
archive bytes, commit latency and CPU at comparable load over a backup cycle before revisiting
the setting.

#### WAL during historical cleanup

On December 15 UTC, the [PostgreSQL dashboard counters](../../cluster/cdk8s/monitoring/dashboards/agentplane_postgres.py)
showed different leading writers over two overlapping windows. Rates below use endpoint
deltas on one primary. No sampled counter decreased. The [collector](../../cluster/cdk8s/agentplane/sampler_wal_metrics.yaml)
groups top-level statements by database. History shares `sandbox_service`. The residual
includes WAL outside statement accounting and cannot be assigned to a writer from these data.

| UTC               | Cluster MiB/s | Sampler KiB/s | sandbox_service KiB/s | Notifications KiB/s | Residual KiB/s | Cluster images/s |
| ----------------- | ------------: | ------------: | --------------------: | ------------------: | -------------: | ---------------: |
| 02:45:41–04:44:41 |          0.95 |           324 |                   226 |                  68 |            341 |              112 |
| 04:15:41–04:44:41 |          1.27 |           340 |                   513 |                  96 |            333 |              120 |

The longer window recorded 426 successful archives and no increase in failures.
[Sampler backlog](../../cluster/cdk8s/monitoring/dashboards/agentplane.py) samples from
02:49:17 through 04:44:40 peaked at 1,120 entries and seven Sessions and returned to zero.
Use the maximum across replicas for each gauge. Missing samples provide no backlog evidence.
Over two hours ending around 21:05 UTC, the cluster generated 699 KiB/s of WAL.
Statement counters attributed 296 KiB/s to `sandbox_service`, 194 KiB/s to Sampler
and 35 KiB/s to Notifications. Sampler appends averaged 18.7 entries. The sampled
backlog peaked at 1,359 entries and six Sessions. The paused migration and failed
handoff still preclude a clean coalescing control.

A separate 68-second sample starting at 21:06:30 UTC compared `pg_stat_statements`
WAL counters for matching statement IDs among the top 100 by cumulative WAL in
each database. Grouped by the first table in each statement, `session_event`
accounted for 152 KiB/s, `session_history` 78, `thread_history_summary` 56 and
`session_event_block` 55. In Sampler, `sampler_event_block` and `sampler_event`
accounted for 68 and 66 KiB/s. These short-window rates include index writes
and do not isolate the effects of packing.

A longer sample from 21:07 to 22:52 UTC on December 15 showed higher write rates.
The cluster generated 1,139 KiB/s with no counter resets. Database statement counters
attributed 491 KiB/s to `sandbox_service`, 280 to Sampler, 55 to Notifications and 11 to
Egress. The same top-100 comparison over 6,268 seconds gave the following rates.
The rows are subsets of the database figures. They exclude cluster WAL that PostgreSQL
does not attribute to those statements.

| Database          | First table in statement | WAL KiB/s |
| ----------------- | ------------------------ | --------: |
| `sandbox_service` | `session_event`          |       192 |
| `sandbox_service` | `session_history`        |        74 |
| `sandbox_service` | `session_event_block`    |        70 |
| `sandbox_service` | `thread_history_summary` |        57 |
| `central_sampler` | `sampler_event`          |        86 |
| `central_sampler` | `sampler_event_block`    |        85 |
| `central_sampler` | `sampler_intent`         |        43 |

At that rate the cluster generates 3.91 GiB of raw WAL per hour before archive compression
and replication. Compare event and block writes together in the next controlled batching
trial. The two windows had different traffic and cannot establish a regression.

#### Why ordinary rows still churn

The [Sampler exporter](../sampler/historyexport/exporter.go) reads the available prefix for
one Session. It does not wait for 512 events. [History](../history_service/internal/ingress/ingress.go)
commits each explicit batch and acknowledges it after commit. Interleaving further reduces
the number of fresh events available to any one kind. At the measured density of 32 boundary
records per 83 cursor positions, a 13–20 event append brings roughly 5–8 boundary records.

[History packing](../history_service/internal/storage/pack.go) considers a partial block at
16 entries with at least eight fresh entries. Old input bytes cannot exceed fresh bytes and
total input cannot exceed 64 KiB. The encoded block including overhead must fit both 75% of
fresh bytes and 384 bytes per fresh entry. If the partial block fails, History writes the
new entries as ordinary rows. When a later append seals the block, it deletes the old rows.

| December 14 UTC                        | Advances per append | Ordinary inserts | Rows deleted by cursor array | Event WAL bytes per advance |
| -------------------------------------- | ------------------: | ---------------: | ---------------------------: | --------------------------: |
| 21:30:40–21:31:55, 64 entries          |                14.3 |   12,808 (44.2%) |                       12,486 |                       2,141 |
| 21:53:34–21:59:55, 512 entries         |                13.2 |   16,155 (40.8%) |                       15,594 |                       1,536 |
| 22:08:30–22:15:23, 512 entries and LZ4 |                19.9 |   42,456 (36.3%) |                       42,069 |                       1,370 |

The percentages divide inserts by cursor advances. Event WAL covers ordinary inserts and
deletes plus block inserts. The array delete can include explicit repacking. Aggregate
counts cannot identify which rows churned or which eligibility check dominated in staging.

A [disposable PostgreSQL 18.6 experiment](https://app.buildbuddy.io/invocation/0e25a123-2a66-403b-b5bf-ae57df752d9a)
replayed the same 2,048 events per arm, with 37.5% boundary records, 37.5% execution
progress and 25% native events. Boundary payloads shared a 4.5 KiB pseudorandom prefix
and varied the final 320 bytes. Each run started after a checkpoint with full-page writes
on and WAL compression off. Ordered readback and replay passed in every arm.

| Actual append entries | Partial seal rule | Ordinary inserts / deletes | Final blocks | Estimated retained bytes | Generated WAL |
| --------------------: | ----------------- | -------------------------: | -----------: | -----------------------: | ------------: |
|                    13 | Current           |              1,872 / 1,872 |           64 |                  411,278 |  5.59–5.90 MB |
|                    20 | Current           |              1,805 / 1,805 |           64 |                  411,278 |       5.36 MB |
|                    64 | Current           |                  768 / 768 |           80 |                  415,470 |       3.14 MB |
|                   512 | Current           |                      0 / 0 |           64 |                  411,278 |       0.52 MB |
|                    13 | Earlier           |              1,120 / 1,113 |          207 |                1,078,598 |       2.08 MB |
|                    20 | Earlier           |                  677 / 672 |          228 |                  830,732 |       1.58 MB |
|                    64 | Earlier           |                  824 / 808 |           87 |                  526,360 |       3.58 MB |

The earlier seal tried four fresh entries and a 75% size limit, retaining the input byte
bounds. It saved WAL for short appends but repeated the shared prefix in many more blocks.
At 64 entries it increased both ordinary inserts and WAL. Retained bytes include estimated
row and index overhead. The fixture excludes delta settlement.

#### History packing before export coalescing

**Staging, 2026-12-15 00:43:35–01:13:35 UTC.** The Sampler export page cap was 512 entries,
with four pages per turn and no collection window. The median Sampler append contained about
four new entries. History then split each append by kind. Too few entries explained most
unsuccessful packing attempts.

| Writer  | Appends | New cursors | Mean entries | Median / p95 entries | Mean wire bytes | Median / p95 wire bytes |
| ------- | ------: | ----------: | -----------: | -------------------: | --------------: | ----------------------: |
| Sampler |   8,846 |     161,933 |         18.3 |           4.4 / 59.1 |        45.4 KiB |         4.0 / 217.1 KiB |
| Runner  |   5,735 |      20,928 |          3.6 |                    — |         2.8 KiB |                       — |

Across both writers, about 104,187 fresh entries went straight into blocks and 78,339 became
ordinary rows (42.9% of those two outcomes). Packing also deleted 75,138 earlier ordinary rows.
Settlement rewrote another 1,881 survivors. These counts measure operations in the window.
They cannot tell us how long an individual row stayed unpacked.

| Packing decision                                              | Attempts | Share |
| ------------------------------------------------------------- | -------: | ----: |
| Below half the entry target                                   |   16,663 | 48.0% |
| Fewer than eight fresh entries after reaching half the target |   10,038 | 28.9% |
| Full block sealed                                             |    3,630 | 10.4% |
| Partial block sealed                                          |    3,245 |  9.3% |
| Old bytes exceeded fresh bytes                                |      964 |  2.8% |
| Encoded partial block too large                               |      151 |  0.4% |
| Partial input over the byte limit                             |       53 |  0.2% |

The [packer](../history_service/internal/storage/pack.go) records the first failed check.
Only about 0.4% of attempts reached and failed the partial block's encoded-size test.
Relaxing that test alone would leave the two dominant causes untouched.

| Event kind           | Mean fresh / old entries per attempt | Fresh packed | Ordinary inserts |
| -------------------- | -----------------------------------: | -----------: | ---------------: |
| Boundary record      |                            6.0 / 9.9 |       35,986 |           22,793 |
| Execution progress   |                            6.1 / 9.8 |       36,731 |           22,010 |
| Native               |                           2.0 / 13.6 |        1,167 |           10,685 |
| Tool arguments delta |                           11.4 / 7.3 |       27,021 |           12,121 |
| Text delta           |                           5.9 / 11.1 |        3,086 |            5,795 |

Boundary records and execution progress accounted for 57% of ordinary inserts. An old entry
can be reconsidered many times. Old input size describes candidate rows, including rows
whose payloads History never fetched. The export backlog peaked at 575 entries and three
Sessions, measured independently.

Cluster WAL averaged 1.56 MiB/s. Statement attribution averaged 628 KiB/s for
`central_sampler` and 328 KiB/s for `sandbox_service`, which also hosts History. The Sampler
HTTP cleanup was active. Neither database rate isolates the cost of History appends.

**Reproduction.** Use the [History panels](../../cluster/cdk8s/monitoring/dashboards/agentplane_history.py)
at the end of the window with `increase` over 30 minutes in place of five-minute rates.
Sum increases by writer before dividing histogram sums by counts. Use
`histogram_quantile` on bucket increases summed by `le` for Sampler. Group packing cuts by
`outcome` and committed storage operations by `operation` and `kind`. Cuts include attempts
that roll back. For WAL use the [PostgreSQL panels](../../cluster/cdk8s/monitoring/dashboards/agentplane_postgres.py)
with 30-minute rates. These are extrapolated counter estimates. The Sampler append series
had 27 samples in this window. Recheck coverage and collect a matched control after cleanup
before attributing a change to coalescing.

#### Compare WAL compression and checkpoint frequency

**Budget for the cleanup using the measured rewrite costs.** In a burst, LZ4 and a larger checkpoint budget
together reduced raw WAL by 10.5% and the gzip archive by 1.1%. Rewriting packed payloads
saved less than 0.5% with LZ4. Reserve archive space independently of any raw WAL savings.

**December 14 experiment.** The disposable PostgreSQL 18.6 instances used logical WAL,
full-page writes, fsync and synchronous commit. Each measurement started after a checkpoint.
We compared WAL insert positions around matched workloads. We compressed the measured WAL
ranges with gzip at 16 MiB segment boundaries to estimate the
[archive](../../cluster/cdk8s/cnpg/backup.py) cost. Transaction latency excludes archive
measurement. No staging setting changed.

At `max_wal_size=1GB`, switching `wal_compression` from `off` to `lz4` gave these medians.
The latency column gives the median of the runs' 95th percentiles. CPU covers the
PostgreSQL client backend only.

| Workload                                                                                     | Raw WAL (MiB) |    Gzip (MiB) | Backend CPU (ms) |      p95 (ms) |
| -------------------------------------------------------------------------------------------- | ------------: | ------------: | ---------------: | ------------: |
| Mixed writes                                                                                 | 49.59 → 41.25 | 29.56 → 29.51 |        647 → 546 |   4.20 → 3.64 |
| Packed payload rewrites                                                                      | 57.33 → 57.08 | 57.16 → 57.07 |        301 → 256 |   2.05 → 2.01 |
| [History appends](https://app.buildbuddy.io/invocation/fb4ea868-16fd-4aa9-9bf2-a8c8398101d1) |   5.61 → 5.03 | 2.213 → 2.211 |    2,345 → 2,359 | 70.30 → 66.92 |

The [SQL workloads](https://app.buildbuddy.io/invocation/1b05f561-624f-4d1f-ad7d-9452157032e6)
used three runs per setting, each measuring 192 commits. Mixed writes appended high-entropy
blocks and updated indexed metadata. Rewrites replaced eight high-entropy 24,948-byte values
with 11,602-byte values per transaction. These model packed data in TOAST.
With LZ4, `pg_walinspect` reported a drop in full-page image bytes from 10.89 to 2.56 MiB
for mixed writes and from 37.58 to 37.34 MiB for rewrites.

The [History writer](../history_service/internal/storage/store.go) appended 5,592 synthetic events
to 24 prefilled Sessions in 240 calls per run. The four trials per setting reused Session IDs
with autovacuum off to isolate append WAL. Its latency includes the whole append. In a
[separate run](https://app.buildbuddy.io/invocation/6d9c167c-1f13-4f10-b4b5-d4c28126a0d7)
with new IDs and cluster autovacuum enabled, median raw WAL fell 4.7% and gzip size rose 4.0%.
CPU and latency varied across runners and trial order. Use these measurements to compare
bytes. They do not establish a latency improvement.

For a [1,550-transaction burst](https://app.buildbuddy.io/invocation/0ac6980a-857a-407c-91fa-953cd4ff149e),
each transaction appended fourteen 32 KiB high-entropy values and updated 80 metadata rows.
We reversed the budget order for each codec on the second run. The repeats below include
gzip measurements. Each burst triggered one checkpoint at 1 GB and none at 4 GB.

| WAL compression                                                                  | `max_wal_size` | Raw WAL (MiB) | Gzip (MiB) |
| -------------------------------------------------------------------------------- | -------------: | ------------: | ---------: |
| [Off](https://app.buildbuddy.io/invocation/42de2e74-4fc9-4107-a48e-c8998f897724) |           1 GB |         948.1 |      738.0 |
| Off                                                                              |           4 GB |         893.5 |      730.2 |
| [LZ4](https://app.buildbuddy.io/invocation/62391d97-0e73-44a2-99ee-e6eeb2893a61) |           1 GB |         863.6 |      737.3 |
| LZ4                                                                              |           4 GB |         848.7 |      729.6 |

Staging logged 27 checkpoint starts from 19:16:50 to 21:16:55 UTC on December 14.
WAL triggered ten, four within ten seconds of the five-minute timer. The 26 intervals
spanned about 24 timer periods and 9.85 GiB of WAL. A larger WAL budget can delay a
volume-triggered checkpoint but leaves the timer in effect. It also allows more WAL
to accumulate locally and can increase crash recovery time. Neither setting reclaims
journal space.

**Keep the 1 GiB checkpoint budget.** Extending the log sample through
21:26:16 UTC gives 29 starts, 11 from WAL volume and 18 from the timer. The 28 intervals
spanned 129 minutes 27 seconds, about 26 timer periods. Only four intervals were shorter
than four minutes. If sustained load forces
frequent early checkpoints, test 4 GiB alone, comparing checkpoint distances, full-page
image bytes and write latency. Check free space on both shared data/WAL volumes and recovery
time before adopting it. The replication slot retention limit is a separate control.

#### Restore archive headroom

**Current state, December 17.** Agentplane backups have been disabled and deleted. The measurements
below are historical and do not establish current backup coverage, archive headroom or
recoverability. Do not re-enable backups as part of this work. The separate cleanup Job guard can
report safe current disk and replication readings without proving that a database backup can be
restored.

**Staging, December 15 at 22:17 UTC.** [Mimir disk measurements](../httpbody/maintenance/metrics.go)
show two volume servers below the [bulk Job's 88 GiB threshold](../httpbody/maintenance/README.md#run-the-staging-backlog-in-one-job).
The 8 GiB floor plus 80 GiB backup reserve applies to each archive volume and each backing pool.

| HDD node | SeaweedFS available above reserve (GiB) | LINSTOR pool free (GiB) |
| -------- | --------------------------------------: | ----------------------: |
| 102453   |                                   111.3 |                 1,157.4 |
| 103656   |                                    78.6 |                    89.6 |
| 103711   |                                    71.7 |                   228.4 |

**December 15 follow-up, 22:53 UTC.** Moving one replica each of two Langfuse volumes
to `102453` redistributed 31.25 GiB. All copies passed the post-move checks. The source
servers [temporarily left the topology during deletion](https://github.com/agentydragon/ducktape/issues/24930#issuecomment-7752353123).
Available space was then 90.3, 91.3 and 85.1 GiB in table order. The last disk still
blocked the Job. Moving data alone cannot keep up with growth.

SeaweedFS volume metrics at 22:53 UTC gave the following estimates across both copies.
Subtract `deleted_bytes` from `normal` before comparing snapshots. Summing all disks
cancels completed moves. A sample during a move can double-count the copy in transit.

| Collection                | Live GiB | Change over 8 h | Change over 24 h | Change over 7 d |
| ------------------------- | -------: | --------------: | ---------------: | --------------: |
| Agentplane staging backup |    667.4 |           +16.0 |           +266.3 |          +445.6 |
| Langfuse                  |  1,974.9 |           +14.4 |            +61.0 |          +352.8 |

The staging bucket held about 334 GiB before replication. Its 24-hour increase includes
a successful base backup. Do not extrapolate that burst as a steady WAL rate. At 22:52 UTC
the primary reported 13,816 archived segments and 141 failures, most recently at 10:33 UTC.

A filer listing at 23:02 UTC found 196.1 GiB in 20,633 WAL archive objects and completed
bases of 57.7 GiB (December 13) and 79.1 GiB (December 15). December 14 had only backup
metadata. Separately, 84 multipart parts totaling 1.68 GiB dated from that failed
upload window. Verify the upload ID and inactivity through S3 before considering an abort.
Keep recovery-window changes separate from multipart cleanup.

**Competing demand from Langfuse.** The bucket held about 987 GiB before replication.
Its only top-level prefix was `events/`. A metadata sample found objects from every month
from June through December in two directory layouts. The bucket size gauge read 510, 396
and 305 GiB at offsets of 30, 60 and 90 days. Those historical sizes show how much data
was present then. They cannot establish how many of those objects still exist today.
Only 0.11 GiB across replicas was already marked deleted, so vacuum alone offers little.

The single Langfuse project had no retention period. In the deployed version,
[the scheduler](https://github.com/langfuse/langfuse/blob/v4.91.0/worker/src/ee/dataRetention/handleDataRetentionSchedule.ts)
requires an enterprise license and [the worker](https://github.com/langfuse/langfuse/blob/v4.91.0/worker/src/ee/dataRetention/handleDataRetentionProcessingJob.ts)
coordinates deletion of logged ingestion objects and ClickHouse references. Before proposing
a cutoff, inventory bytes by object age across both layouts and check which objects still
support retries, replay and trace reads. Test retrieval on a disposable project after expiry.
Keep exports and media outside any ingestion policy.

If the operator changes direction on backups, budget each disk through the next daily base backup.
Include retained bases, live and
[rewrite WAL](#wal-during-historical-cleanup), compression, replica placement and temporary
space for volume moves. Measure how much expiry and SeaweedFS vacuum return before the next
backup. Check [thin-pool recovery](../../cluster/docs/piraeus.md#seaweedfs-hdd-space-reclamation)
separately from SeaweedFS free space.

If normal reclamation sustains the margin, keep the existing layout. Otherwise compare
moving replicas with expanding the claim on `102453` and placing replicas there. Expansion
alone leaves both constrained volumes below the threshold. Bring the required GiB, placement
constraints and expected WAL budget per hour for operator review before changing storage.
Keep the guard enabled. Verify fresh readings on all volumes and pools, writable archive
volumes and successful WAL archiving. Record the minimum headroom and backup outcome over a
full cycle. Check the running Job before scheduling another run. It resumes automatically
when its guards pass.

#### Verify archive recoverability

**Current state, December 17.** The operator has disabled and deleted Agentplane backups. The
dated checks below no longer establish a current recovery point or WAL continuity. This restore
gate is unmet, and no Sampler journal entries may be deleted. Do not re-enable backups as part of
this plan.

**December 14 observations.** Barman exhausted its multipart upload retries on the base backup.
SeaweedFS reported no writable or free volumes for the staging backup collection. The failed backup has
metadata only. The PostgreSQL archiver last failed at 03:18 UTC. It archived 271 additional
segments between the 18:43 and 19:02 samples with no new failures or queued segments at either
sample.

The Barman ObjectStore status then reported December 13 at 05:13:45 UTC as both the last successful
backup and the first recoverability point. The CNPG Cluster status left both fields empty.
SeaweedFS listed the 57.7 GiB compressed December 13 base and all 10,438 timeline-16 WAL segments
from the start of that backup through 18:45 UTC on December 14. Those WAL objects total 97.7 GiB
compressed, about 60% of the raw segment capacity. Object names and sizes establish continuity
in the listing.

**December 15 historical update.** Barman reported a successful base backup at 05:28 UTC. The archiver reported
a failure at 10:33 UTC and a subsequent successful archive at 22:19 UTC. This observation predates
the current backup disablement and is not restore evidence for the current state.

If the operator later changes direction on backups, establish fresh base and WAL continuity and
time isolated restores at both ends of the intended recovery window before changing reclamation
gates. The [November inventory](../debug/2026_11_25_staging_storage.md) has a historical size
breakdown.

#### Rollout checks

- Exercise both sampler choices with all three History policies. Include lost acknowledgements,
  concurrent exporters, partial batches, restart, expiry during an active Session, an outage
  longer than the retention period, independent restores and deletion. Verify each store separately.
- Cover the [shared transport](../sampler/internal/providerio/http.go), [overlapping reads](../sampler/internal/providerio/sse.go)
  and each adapter's HTTP error handling. Use a marker unique to the raw exchange, such as an
  SSE comment or unrecognized error field. Only authorized diagnostic reads in stores that still
  retain the body may return it. Check parsed events, intent results, projections, traces and
  proxy logs for extra copies. Exclude credentials and authentication headers in every mode.
- With no raw bytes available, verify context reconstruction, signed or encrypted items, partial
  tool calls, compaction, aggregate usage and crash recovery. Preserve effect outcomes, progress
  and source links. Exercise malformed streams and incomplete SSE tails.
- Check the [evidence contract](../sampler/SPEC.md#evidence-and-continuation) across a
  rolling deployment. Verify binary and older JSON records, pending bytes and oldest
  pending age, handoff after a restart, and expiry during continued use.

### Remove redundant response capture

#### Inventory completed provider attempts

The [adapters](../sampler/internal/residentruntime/session/protocol_adapter.go) produce separate
continuation records and an audit. On success [Sampler](../sampler/internal/sessionstore/intents.go)
writes the audit to `sampler_intent.result_json` and to the result event in its journal.
History receives that event too. Raw HTTP expiry leaves these copies and the parsed stream
evidence in place.

| API                                                                | Successful sampling audit                                              | Continuation                                    |
| ------------------------------------------------------------------ | ---------------------------------------------------------------------- | ----------------------------------------------- |
| [Responses](../sampler/providers/responses/responses.go)           | Terminal response, including echoed fields                             | Native output items                             |
| [Anthropic Messages](../sampler/providers/anthropic/anthropic.go)  | Assembled message, context tokens, HTTP status and provider request ID | Native message                                  |
| [Chat Completions](../sampler/providers/chatcompletions/stream.go) | ID, finish reason and optional usage                                   | Assistant record assembled from streamed chunks |

Chat Completions records individual frames as [provider evidence](../sampler/internal/sessionstore/provider_evidence.go).
Check what an operator can reconstruct from those frames after raw expiry, including a broken
stream. A smaller terminal audit can still leave the output in several places.

For each API, follow a single attempt by Session and correlation ID through the frozen request,
[wire capture](../sampler/protocol/evidence.go), parsed events, result event, intent row and native
context. Distinguish retries, failures and compactions from ordinary successes. Record who reads
each copy and for how long. Measure bytes per attempt before and after HTTP expiry in both
stores, separating logical bytes, compressed blocks and PostgreSQL storage. Report aggregates only.

Recommend which fields can refer to retained items, which need a diagnostic lifetime and which
must survive for continuation, retry and recovery. Include the completed intent row itself.
Today `result_json IS NULL` marks unresolved work. Clearing the result would change recovery behavior.
Take any change to retention or export to the [harness log review](service_and_storage_boundaries.md#who-retains-raw-events-for-each-harness).
No completed-intent expiry or additional History copy has been selected.

Preserve the rule that failed persistence of required evidence stops processing.
[RecordBatch](../sampler/internal/sessionstore/provider_evidence.go)
commits ordered evidence and its derived observations together. An unknown provider outcome
must not trigger replay.

Sampler exports result events unchanged. Check direct and exported reads before changing the
audit shape. Preserve the correlation and source links used to reconcile partial items.

#### Minimize completed results

In a staging sample, all 15 completed Responses attempts repeated the terminal object in
`response.completed` and the result event. The [successful audit](../sampler/providers/responses/responses.go)
also carries that object into the intent. Measure what remains after compression. Compare retaining
one body per store with recording only the outcome, usage and source references where those
satisfy readers. A reference must survive as long as its reader needs the body. An expiring
HTTP fragment or a reclaimed Sampler journal entry cannot back a durable result.

Test [commit readback](../sampler/internal/sessionstore/provider_recovery.go) after a lost
reply. A completed attempt must stay distinguishable from pending work even after its
diagnostics expire. Check sampling and compaction separately, including retry ancestry,
partial streams and tool results. Keep History reads independent of Sampler availability.

#### Previous reductions and follow-up measurements

A November 12 staging sample found 17 OpenAI responses retaining 370 KB of `instructions`
and 151 KB of `tools` already represented in request profiles. Successful sampling and
compaction audits also copied `Response.Events` into both `sampler_intent.result_json` and
result-phase boundary evidence. The investigation found no serving consumer that reads
those arrays for continuation or recovery. Compaction validates native output records.
Its audit is diagnostic and, for Anthropic, includes the replacement context.
Recovery checks unresolved intents and rejection metadata.

Successful sampling and compaction audits now omit `events`, retaining terminal content, usage and
HTTP metadata. Per-event evidence and transient failure diagnostics remain. The staging rewrite
verified and removed 1,623 History audit arrays and 38 sampler audit arrays without changing cursors
or source links; full vacuum reclaimed about 26.5 MB across both databases. Fresh provider/tool use,
compaction and continuation passed for OpenAI and Anthropic.
See the [staging cutover evidence](https://github.com/agentydragon/ducktape/blob/9860064cb82ba09a55442f3af8e7a9d8e629412a/agentplane/debug/2026_11_12_sampler_audit_dedup.md)
and the [current Sampler and History baselines](../postgres/migrate/README.md#sampler-and-history-baselines).

**TODO** After limited retention is in use, measure the space taken by `sampler_http_body` and
`session_http_body`. If it remains substantial, compare per-fragment zstd with
compressing bounded groups of fragments from the same HTTP response. Check the cost of reading
one fragment, releasing an acknowledged prefix and expiring old fragments independently.

#### Verify Codex response exclusions

A successful Responses call can carry the same `usage.attribution.items` breakdown
in the wire stream, parsed terminal event, sampling
result boundary and `sampler_intent.result_json`. The [context budget](../sampler/providers/responses/responses.go)
uses `usage.total_tokens`. [Codex](https://github.com/openai/codex/blob/9596d6e4c133bab37753d10b1595fc7c8d772d38/codex-rs/core/src/client.rs#L3193-L3204)
requests `x-codex-exclude: tools,usage.attribution` to omit echoed tools and detailed attribution.
The pinned [CLIProxyAPI header builder](https://github.com/router-for-me/CLIProxyAPI/blob/466d4c96b57575601b078317a09e5ee12a142f54/internal/runtime/executor/codex_executor_request.go#L553-L592)
forwards that header on the regular Codex path. The optional Sign in with ChatGPT
(`use_siwc`) path skips it by default.

[CLIProxyAPI v8.1.27](https://github.com/agentydragon/ducktape/pull/24789) and
[Sampler route headers](https://github.com/agentydragon/ducktape/pull/24777) shipped.
[Staging](../../cluster/cdk8s/agentplane/staging.py) requests both exclusions on five
ChatGPT subscription and four direct OpenAI Responses Lite routes.

- The [matched GPT-6 Luna subscription probe](https://github.com/agentydragon/ducktape/pull/24778)
  through LiteLLM and CLIProxyAPI cut the HTTP stream from 9,282 to 7,943 bytes (14.4%).
  All three snapshots went from one echoed tool to an empty list. Three attribution items
  disappeared. Both calls returned the requested text, 155 total tokens and 6 output tokens.
  This measured the proxy path before database compression.
- **December 15, 22:18 UTC.** A staging replica sample of completed GPT-6.3 Astra subscription
  calls grouped by the frozen request's `extra_headers` found empty tool lists and absent
  attribution in all 28 results requesting exclusions. All 150 without the header echoed
  tools and 141 included attribution. All 178 retained `usage.total_tokens`. Mean
  `pg_column_size(result_json)` was 17,980 bytes with the header and 43,881 without
  (`sampler_intent TABLESAMPLE SYSTEM (0.3) REPEATABLE (1512)`, sampling only).
  The requests and outputs differed. These means cannot isolate the header's storage savings.

Use the [matched probe](../sampler/README.md#model-contracts) on the remaining routes.
Record route, proxy path, echoed fields, output and aggregate usage. Compare stream bytes,
stored audit size and compressed journal bytes separately. Keep ignored or untested routes
explicit. If a provider ignores the hint, preserve continuation and aggregate usage and
evaluate removing repeated breakdowns under the [provider inventory](#inventory-completed-provider-attempts).

### Can we send less context on each Responses call?

The sampler [stores references](../sampler/internal/sessionstore/provider_request.go) to shared
items and a request profile. It [posts](../sampler/providers/responses/provider.go) the full
active context over HTTP. Measure request bytes separately from retained evidence. Asking the
provider to store a response does not by itself shorten the next request or remove a local copy.

**TODO — provider storage deferred.** Keep sending `store: false`. Revisit the
[per-route opt-in](https://github.com/agentydragon/ducktape/pull/24504) when the subscription
route supports stored Responses end to end. Confirm the deployment permits provider retention
of earlier turns before opting in.

Compare [Responses WebSocket mode](https://developers.openai.com/api/docs/guides/websocket-mode)
on direct and subscription routes. The pinned CLIProxyAPI Codex
[translator](https://github.com/agentydragon/CLIProxyAPI/blob/b47b28a6df58dd9528c64284c71430ac4f80b09b/internal/translator/codex/openai/responses/codex_openai-responses_request.go#L31-L32)
sets `store` to false and its [HTTP stream executor](https://github.com/agentydragon/CLIProxyAPI/blob/b47b28a6df58dd9528c64284c71430ac4f80b09b/internal/runtime/executor/codex_executor_stream.go#L90)
removes `previous_response_id`. The proxy's [WebSocket handler](https://github.com/agentydragon/CLIProxyAPI/blob/b47b28a6df58dd9528c64284c71430ac4f80b09b/sdk/api/handlers/openai/openai_responses_websocket_requests.go#L121-L147)
can forward incremental input on a compatible connection. Today [LLM ingress](../llm_ingress/internal/server/server.go)
removes `Upgrade`. In a two-call test with a mock upstream, LiteLLM 1.112.1 relayed the
incremental input but dropped the Responses Lite and exclusion headers during the WebSocket
handshake. Verify both headers, authorization and usage attribution for each turn before
relying on that path.

Test a tool round trip using only the new items and the last response ID. Compare the input
actually forwarded upstream, returned usage detail and retained bytes with a full replay.
Keep enough local state to send a complete request after a reconnect, compaction or route change.
Only retry an outstanding call if its outcome is known to permit replay.

### Anthropic Message Threads

[Sampler](../sampler/providers/anthropic/anthropic.go) sends the full `messages` array.
Its `diagnostics.previous_message_id` only explains prompt cache misses.
Anthropic's [Message Threads beta](https://github.com/anthropics/anthropic-sdk-python/blob/4bc3abba437360599a7e86dd275b05ab2ab59980/src/anthropic/types/beta/message_create_params.py#L290-L297)
holds conversation state on the server. With [`message-threads-2026-08-12`](https://github.com/anthropics/anthropic-sdk-python/blob/4bc3abba437360599a7e86dd275b05ab2ab59980/src/anthropic/lib/threads/_thread_state.py#L584-L587),
send `thread.type: create` with the initial history, system prompt and tools. Continue with
`thread.type: continue`, `thread.previous_message_id` and only new messages. Omit `system` and
`tools` on continuation.

Check the direct route's retention policy, supported models and compatibility with thinking
and compaction. Use synthetic messages to compare a streamed tool call and its result against
full replay. Keep enough local state to start a new thread after compaction or expiry.
Distinguish a missing thread from a continuation already in flight or accepted. Never retry an
uncertain effect just because the thread cannot continue.

### Share bodies across events and projections

Inventory the paths from native harness/provider observations to semantic completions,
[projection payloads](../history_service/internal/projection/payloads.go) and sampler continuation content.
Distinguish observation identity, body identity, derived display state and provider continuation
state. Store immutable body content once where ownership permits, with references from its
observations and views. Equal outputs from distinct calls share bytes without merging call identity.

One candidate is the `enabled_tools` catalog in `javascript/send` records. Compare exact catalog
bytes within a Session and count the compressed catalog, references and indexes in the cost.
Reconstruct the original event byte for byte, even when a later call changes one tool.

Evaluate content addressing at useful boundaries: whole provider items/messages, content blocks,
message text and tool-output bodies. Keep tool-call arguments and signed reasoning blocks together
with their owning item when appropriate; do not introduce indirection for every scalar. Hashing,
serialization and compression remain private storage details. Reuse standard serializers and
existing provider-native types; avoid a generic JSON graph or a new universal harness schema.

Choose service ownership, authorization scope, lifetime and garbage collection before introducing
references across central sampler and History. A content hash grants no read authority. Deleting
one Session must not delete content retained by another, and references must commit atomically
with their content. Start with sharing inside an existing owner; a cross-service store is an open
decision, not a prerequisite for every local saving.

### Reduce metadata and improve compression

Review [event-block storage](../history_service/internal/storage/blocks.go), small projection chunks,
manifest revisions, evidence/native-link keys and entity indexes. Consider smaller internal keys,
coalescing tiny chunks, avoiding redundant reference rows, and packing additional eligible event
kinds. Preserve the distinct meanings of an observation, its source links and an immutable revision.

Benchmark the relevant alternatives with existing benchmark/profiling tools: PostgreSQL column
compression, current grouped gzip and another block codec where justified. Measure allocated
heap/TOAST/index bytes, WAL, append/read latency, CPU, maximum decoded allocation and partial reads.
Choose block boundaries and size limits from those results; do not compress an entire live Session
into one object or mistake better compression for eliminating duplicate bodies.

### Reduce webhook repetition

Review raw-receipt capture and retention separately from normalized observations. Consider dropping
unused envelope fields or sharing repository/sender subobjects where full receipt fidelity remains
useful. In [normalized commit storage](../notification_service/internal/sources/github/state/commit.go),
evaluate having current state reference its immutable event instead of copying its payload.
Account for event expiry: a current-state reference must retain its target or materialize the
required current value before that target expires. Subscription/inbox lifetimes remain independent.

## Correctness and acceptance

- Specify which interfaces promise original event bytes and which promise equivalent structured
  content. Preserve unknown fields, ordering, numeric values, opaque signatures and provider/model
  compatibility. Arbitrary body sharing must not reorder signed reasoning or change requests.
- Preserve Session cursors, watermarks, replay conflict detection, source links, reconnect/follow
  behavior and read pages beginning inside compressed blocks. Represent intentional removal with
  the existing removal/settlement protocol; never silently turn it into missing history.
- Verify raw and projected consumers, immutable payload revisions, diagnostic evidence reads,
  deletion/retention and concurrent append/read/GC behavior. Update contracts where the public
  [History API](../history_service/api/history/history_service.proto) is described when they change.
- Use bounded and resumable historical conversion where needed. Keep schema changes in new
  migrations and make any loss of retained data an explicit operator decision. Control backfill
  WAL/archive pressure and physical replica lag; logical sync health alone is insufficient.
- Demonstrate physical savings and acceptable read/write costs on representative reasoning,
  tool-output and webhook workloads. Verify live rollout and existing-data conversion separately;
  ordinary vacuum makes space reusable, while returning relation space to disk needs a separately
  planned rewrite or full vacuum.

## Suggested order

1. Verify handoff and expiry on new traffic before scheduling any historical rewrite. Review
   redundant parsed response evidence independently of the conversation redesign.
2. Prototype shared message/tool-output bodies across History's native, semantic and projected
   representations; measure savings and specify their owner and read/retention behavior.
3. Evaluate projection key/chunk/revision compaction and webhook storage independently, using the
   measured physical costs to choose the next changes.

Each selected change should be a wired, independently reviewable PR with focused correctness
evidence. Track implementation and rollout outcomes separately; remove completed work from this
plan and graduate surviving contracts beside their owning API/code.
