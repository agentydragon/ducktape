# Storage representations, content sharing and compression

**Storage design follow-up, requested 2026-11-12.** Reduce the physical cost of retaining
Agentplane activity, including the several representations of the same content in central sampler,
History and hosted harnesses. The broader content ownership and sharing work remains a design
follow-up. The historical HTTP body migration and ongoing WAL investigation below are active work.
This plan does not select a shared storage service or authorize a data reset.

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
[sampler](https://github.com/agentydragon/ducktape/pull/19827)). Record activation times and any
historical backfill separately. The [CNPG table graphs](https://github.com/agentydragon/ducktape/pull/19816)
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
leaves long-term journal ownership open. The append experiment preserves today's event contract.

### Avoid writing History events twice

[Append](../history_service/internal/storage/store.go) inserts each event, then
[seals the tail](../history_service/internal/storage/pack.go) by writing a compressed block and
deleting its input rows. Start with `BOUNDARY_RECORD`. It carries most of the sampler evidence
and is outside the native delta kinds that History settles.

1. Under the existing Session lock, validate source, duplicate bytes and cursor order as today.
   Combine the eligible persisted tail with the new frames of that kind in cursor order. Keep
   actual cursors and sizes since other kinds can be interleaved. Check repeats within the same
   append against the pending frames too.
2. Insert complete, beneficial blocks directly in the current format. Delete only the old rows
   they consumed. Persist new leftovers, oversized frames and poor compression candidates as
   ordinary rows. A size comparison for unwritten rows needs an estimate of PostgreSQL compression.
   Check that estimate against real table sizes. Never wait for another RPC to fill a block.
3. Keep settlement, cursor advancement and notification in the append transaction. Test a partial
   tail spanning batches, conflicting replay, a failed commit and a lost acknowledgement. Verify
   filtered reads inside a block and the rebuilt Thread. Compare WAL per event, relation bytes,
   lock time and append latency on identical input before extending to other kinds.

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

#### Complete the historical HTTP body migration

This is active work. It removes old inline HTTP bodies already present in the Sampler and History
journals, then retires the migration-only commands and compatibility code. Keep the agreed capture,
handoff and retention settings for new traffic in service. A bulk migration is not authorized by
this plan; each run needs a scoped canary and a measured storage budget.

**Unblock Sampler cleanup of retired Sessions.** Normal export connects as Sampler and delegates to
the Session's recorded execution Identity. That authorization correctly rejects a retired
Identity, even when History already has the Session's complete durable prefix. Add a narrowly
scoped, read-only History RPC for Sampler maintenance to retrieve that prefix. Authenticate the
Sampler service identity directly and verify the exact Session and recorded Sampler writer. The
RPC must not create or bind Sessions, accept events, advance cursors, or provide any write
capability. It must not impersonate a retired Identity. Leave normal ingress and its delegated
authorization unchanged. Test active and retired identities, a different writer, a missing or
partial prefix, retained and expired bodies, and an unauthorized service caller.

**Migrate one bounded scope at a time.** Use the [guarded cleanup](../httpbody/maintenance/README.md)
separately from service deployment.

1. Preview one idle Session in both stores. Apply Sampler cleanup only through History's durable
   handoff prefix. Then apply History expiry only to captures older than its configured window.
   For each store, verify cursors, non-HTTP events, body metadata and SHA-256 digests. Repeat both
   previews and record changed rows, compressed source and replacement sizes, WAL, replication,
   archive use, database free space and vacuum progress.
2. Include a genuinely old Session whose execution Identity has been retired. Verify that the new
   read-only proof lets Sampler release only bodies covered by History's durable prefix. Verify
   History expiry separately and confirm that Sampler retains its copy until its handoff check
   succeeds. Keep malformed, oversized, changed, busy, pending and otherwise unexplained skips
   visible for investigation.
3. Before expanding, establish a cumulative WAL budget for ordinary traffic plus maintenance.
   Confirm a successful recent backup, room for database and WAL growth, and headroom on every
   archive replica after reserves. Pace small batches and stop when replica lag, archive queue,
   backup progress or free-space thresholds approach their operational limits. Re-estimate after
   each batch. WAL and a smaller SQL payload alone do not establish filesystem space reclaimed.
4. Continue Sampler scans until all eligible acknowledged inline bodies are removed. In History,
   retain recent inline bodies through the configured window. After the last legacy capture has
   aged out, repeat a complete scan and independently audit both journals. Account for still-valid
   bodies, pending exports, malformed data, detached HTTP-body rows and backups containing older
   formats rather than counting them as migrated.

**Retire the migration machinery only after the data is clear.** Exit criteria are a complete
Sampler scan with no unexplained eligible or pending fragments, a complete History scan with no
eligible expired inline bodies, and an independent repeat scan confirming the same result. The
seven-day window begins at the last legacy capture, not when a retention setting changes. Confirm
that supported backups and restore procedures no longer require the old readers, or keep the
corresponding restore tooling until those backups expire.

Then inventory references and remove the migration-only Sampler and History CLI handlers, the
manual Job renderer, guard publisher and guard flags, migration-only History RPC, conversion code,
tests and docs. Remove legacy format readers and schema support only after verifying that no live
row or supported restore path uses them. Use forward schema migrations to remove obsolete database
support; do not edit migrations that have already landed. Preserve new HTTP capture, the normal
delegated export and acknowledgement path, current body retention and digest reads, event replay,
and support for the formats still written by current services. No migration-only code should remain
after the completion checklist is empty.

#### Measure steady-state WAL production

The rewrite is a one-time cost. Reducing ongoing storage growth also requires finding which normal
Agentplane writes produce the most WAL per unit of useful activity.

- Measure `pg_stat_wal` over representative windows and attribute statement WAL to the large
  journal and evidence tables. Check counter reset, server restart and statement-stat eviction
  before comparing snapshots. Separate Sampler and History writes from other Agentplane databases,
  checkpoints and background maintenance.
- Report both WAL per hour and WAL per newly stored byte or event. Compare table and TOAST growth,
  inserts, updates, full-page images, archive compression, replication, backup traffic and physical
  free space. Use workload activity counts to distinguish growth per agent request from a change in
  total traffic.
- Identify the largest ongoing contributors and propose targeted changes with measured expected
  storage and WAL effects. Validate those changes against event replay, export, recovery and the
  configured retention guarantees before broad rollout.

If History is restored behind the released prefix, replay the immutable events and report
unavailable diagnostics explicitly. A missing body must never cause a provider or tool call
to run again. Define backup retention and check expiry on restore. A change of destination
cannot inherit another receiver's acknowledgement.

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

Trace [transport capture](../sampler/protocol/evidence.go),
[provider evidence](../sampler/internal/sessionstore/provider_evidence.go), provider stream readers and the
[final intent audit](../sampler/internal/sessionstore/intents.go). Decide which representation each
consumer actually needs. Reference retained native items from the completed operation.
Keep final response content only where it supplies information that cannot be referenced
or derived from retained items. A 2026-11-12 staging sample found 17
OpenAI responses retaining 370 KB of `instructions` and 151 KB of `tools`, which request profiles
already represent.

Preserve the rule that failed persistence of required evidence stops processing.
[RecordBatch](../sampler/internal/sessionstore/provider_evidence.go)
commits ordered evidence and its derived observations together. An unknown provider outcome
must not trigger replay.

The bounded source probe found a narrower first change: successful sampling and compaction audits
copy `Response.Events` into both `sampler_intent.result` and result-phase boundary evidence. No
serving consumer was found that deserializes those successful audit arrays for continuation or
recovery. Compaction validates native output records; its audit is diagnostic, with Anthropic also
recording the replacement context. Recovery checks unresolved intents and rejection metadata.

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

A successful Responses call can carry the same `usage.attribution.items` breakdown
in the wire stream, parsed terminal event, sampling
result boundary and `sampler_intent.result_json`. The [context budget](../sampler/providers/responses/responses.go)
uses `usage.total_tokens`. [Codex](https://github.com/openai/codex/blob/9596d6e4c133bab37753d10b1595fc7c8d772d38/codex-rs/core/src/client.rs#L3193-L3204)
requests `x-codex-exclude: tools,usage.attribution` to omit echoed tools and detailed attribution.
The pinned [CLIProxyAPI header builder](https://github.com/agentydragon/CLIProxyAPI/blob/4122f254516d2acfa56f044bfc45f6a1eb44ebfd/internal/runtime/executor/codex_executor_request.go#L513-L583)
does not forward that header by default. Verify the upstream request and returned fields on
each route, including that aggregate usage survives. A server that ignores exclusions must
still work without storing the breakdown in each audit.

`FollowEvents` and History export expose the result boundary records unchanged, so the new summary
shape is an externally visible evidence-contract change even without a serving decoder for its
`events` field. Preserve the correlated provider boundaries and source links used by partial-item
reconciliation, and cover both export and direct event reads in the consumer checks.

### Can we send less context on each Responses call?

The sampler [stores references](../sampler/internal/sessionstore/provider_request.go) to shared
items and a request profile. It [posts](../sampler/providers/responses/provider.go) the full
active context over HTTP. Measure request bytes separately from retained evidence. Asking the
provider to store a response does not by itself shorten the next request or remove a local copy.

**TODO — provider storage deferred.** Keep sending `store: false`. Revisit the
[per-route opt-in](https://github.com/agentydragon/ducktape/pull/24504) when the subscription
route supports stored Responses end to end. Confirm the deployment permits provider retention
of earlier turns before opting in.

The subscription route has two constraints. The pinned CLIProxyAPI Codex
[translator](https://github.com/agentydragon/CLIProxyAPI/blob/4122f254516d2acfa56f044bfc45f6a1eb44ebfd/internal/translator/codex/openai/responses/codex_openai-responses_request.go#L31-L32)
sets `store` to false and its [HTTP stream executor](https://github.com/agentydragon/CLIProxyAPI/blob/4122f254516d2acfa56f044bfc45f6a1eb44ebfd/internal/runtime/executor/codex_executor_stream.go#L73)
removes `previous_response_id`. The proxy's [WebSocket handler](https://github.com/agentydragon/CLIProxyAPI/blob/4122f254516d2acfa56f044bfc45f6a1eb44ebfd/sdk/api/handlers/openai/openai_responses_websocket_requests.go#L121-L147)
can forward incremental input on a compatible connection. Today [LLM ingress](../llm_ingress/internal/server/server.go)
removes `Upgrade`. Verify support through ingress and LiteLLM, including authorization and usage
attribution for each turn, before relying on that path.

Test a tool round trip using only the new items and the last response ID. Compare the input
actually forwarded upstream, returned usage detail and retained bytes with a full replay.
Keep enough local state to send a complete request after a reconnect, compaction or route change.
Only retry an outstanding call if its outcome is known to permit replay.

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
