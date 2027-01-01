# Agentplane storage work

Reduce physical bytes per retained event and per turn. Bring the operator a measured comparison before changing storage ownership. No data reset. Keep harness-specific evidence independent of the [authored conversation](task_dag.md#agent_authored_conversations_design--conversations-agents-act-on-through-tools).

**[Backup hold](task_dag.md#backup_restore_hold--respect-the-current-backup-disablement).** No backup re-enable, journal protection, Sampler journal deletion or retirement of its rollback path. Historical [archive checks](../debug/storage/2026_12_15_archive.md) cannot establish recovery.

## Journal storage decision

1. Measure daily growth and bytes per retained event against the [November baseline](../debug/storage/2026_11_13_growth.md#november-24-recurrence). Separate new traffic, rewrites and space reused after vacuum. Use the [CNPG table graphs](https://github.com/agentydragon/ducktape/pull/19816) and [staging census procedure](../debug/storage/README.md#repeating-the-census).
2. Compare the [service packers and engine-managed compression](event_compaction_policy.md) on identical streams of repeated schemas, shared prefixes and many small distinct events. Include ordinary PostgreSQL rows, a separate transactional locator for cold payloads and alternative backends. Prefer engine or segment-owned metadata. A trained dictionary needs versioning and its decoder for the lifetime of every dependent record.
3. For cold data compare bounded blocks with Parquet/Zstandard row groups or ClickHouse MergeTree ordered by Session, kind and cursor. Include locators, tombstones, replicas, temporary parts and any retained source. Time one old tool result lookup, filtered replay, Session expiry and restore to a common watermark. Keep live projections, inbox, deduplication keys, leases and transactional outbox in PostgreSQL for this comparison.
4. Evaluate [immutable references](#share-bodies-across-events-and-projections) independently. Report the simplest acceptable option, measured advantage and code it retires. Keeping the current format is an option. Coordinate retention with [journal ownership](service_and_storage_boundaries.md#who-retains-raw-events-for-each-harness).

### Packing on both sides of export

Measure the same staging event range as Sampler packs it, reads it back for export and
History packs it again for filtered reads. Compare independent layouts, shared packer code
and reusing sealed data across export. Shared code alone still compresses and stores twice.
Preserve Sampler recovery with History offline, idempotent import, filtered replay and
independent retention.

Commit dated aggregates and a repeatable procedure without event payloads. Report encode
and decode CPU, I/O, WAL and retained bytes per writer by block target, codec and level.
Recommend which work to remove, if any, at the
[storage review](task_dag.md#journal_storage_design--choose-how-to-store-retained-event-values).

## Journal operations

- Check [SeaweedFS reclamation](../../cluster/docs/piraeus.md#seaweedfs-hdd-space-reclamation) separately for deleted archive objects.
- Use the [exact prefix audit](sampler_journal_retention.md#decision-and-preview) to assess retention. Keep the backup hold in force.
- Extend the [25-minute WAL control](../debug/storage/2026_12_18_sampler.md#between-the-history-scan-and-its-retry) over representative traffic and checkpoints, excluding migrations. Check `pg_stat_wal` and `pg_stat_statements` deltas, resets and evictions. Attribute WAL by database, operation and relation per hour and event. Report residuals, full-page images, replication, table and TOAST growth separately.
- For [short appends](../debug/storage/2026_12_14_wal.md#why-ordinary-rows-still-churn), stratify by size, kind and partial seal outcome. Include ordinary inserts, packing deletes, block writes, Session lock time, append latency and actual stored size of compressible frames. Use [matched controls](task_dag.md#sampler_export_coalescing_trial--deferred-staging-experiment) before tuning batching. Watch exporter memory, acknowledgements and quiet Session delay.
- Keep the 1 GiB checkpoint budget unless [early checkpoints](../debug/storage/2026_12_14_wal.md#compare-wal-compression-and-checkpoint-frequency) recur under sustained load. Then test 4 GiB alone. Check intervals, image bytes, write latency, free space on both data/WAL volumes and recovery time. Measure CPU, commit latency and compressed archive bytes over a comparable backup cycle before revisiting LZ4.

### Verify archive recoverability

**Held pending new operator direction.** Keep the [Job guard](../journal/maintenance/README.md) enabled. Check for an existing Job before scheduling another. Guard success cannot prove restore.

- Budget every disk through the next base backup. Include retained bases, [rewrite and live WAL](../debug/storage/2026_12_14_wal.md#wal-during-historical-cleanup), compression, replica placement and move scratch space. Measure expiry, vacuum and backing thin-pool recovery separately.
- If headroom still falls short, compare replica moves with expanding and placing replicas on `102453`. Expansion alone missed the [constrained disks](../debug/storage/2026_12_15_archive.md#capacity). Bring required GiB, placement and hourly WAL budget for review before changes.
- Verify writable volumes, pool headroom, fresh base and WAL continuity through a full cycle. Time isolated restores at both ends of the intended window before revisiting reclamation gates.
- Before any Langfuse cutoff proposal, inventory both object layouts by age, check retry, replay and trace dependencies, and test retrieval after expiry on a disposable project. Exclude exports and media.

## Verify provider evidence

The [response summary passes](../debug/storage/README.md#december-25) finished in Sampler and History on December 24 with zero skipped rows. Count multi-fragment records separately because the counters do not identify objects deliberately left whole. Measure their compressed block and intent costs against the [provider inventory](../debug/storage/2026_12_18_sampler.md#evidence-by-api). Keep failed, interrupted and unknown outcomes distinct.

- Test [commit readback](../sampler/internal/sessionstore/provider_recovery.go) after a lost reply. Distinguish settled and pending work. Check sampling and compaction separately, including retry ancestry, signed or encrypted items, crash recovery, partial streams, tool outcomes, aggregate usage and source links.
- Check [transport](../sampler/internal/providerio/http.go), [overlapping reads](../sampler/internal/providerio/sse.go) and adapter errors with a credential-free raw-only marker, malformed streams and incomplete SSE tails. Verify marker absence from journals, results and projections under the [recording policy](../docs/adr_provider_recording.md). Replay a historical fragment against its digest and reject changed bytes at the same cursor.

### Verify Codex response exclusions

Extend the [matched probe](../sampler/README.md#model-contracts) beyond the [sampled subscription routes](../debug/storage/2026_12_19_cleanup.md#response-exclusions). Track ignored and untested routes. Check [`x-codex-exclude: tools,usage.attribution`](https://github.com/openai/codex/blob/9596d6e4c133bab37753d10b1595fc7c8d772d38/codex-rs/core/src/client.rs#L3193-L3204) on each proxy path, including any [`use_siwc` exception](https://github.com/router-for-me/CLIProxyAPI/blob/466d4c96b57575601b078317a09e5ee12a142f54/internal/runtime/executor/codex_executor_request.go#L553-L592). Record echoes, output and [aggregate usage](../sampler/providers/responses/responses.go). Measure stream, stored audit and compressed journal bytes separately. If ignored, evaluate removing repeated breakdowns while preserving continuation and aggregate usage.

### Incremental input

Follow the [route-specific evidence and gaps](../sampler/docs/provider_continuation.md#continuation-checks--2027-01-01). Confirm acceptable provider retention before enabling `responses.store` elsewhere. Compare upstream bytes, reported usage and retained bytes for a tool round trip with incremental input vs full replay. Preserve complete local fallback after reconnect, compaction or route change. Retry only when the outcome allows replay.

## Share bodies across events and projections

Start with the [repeated tool output](../debug/storage/2026_11_13_growth.md#measured-targets). Trace each copy from native or provider observation through semantic completion, [projection](../history_service/internal/projection/payloads.go) and continuation. Compare sharing whole provider items, content blocks, message text or tool-output bodies. Keep signatures and arguments with their owning item. Distinct calls must retain separate identity even with identical content.

For [oversized spans](../debug/storage/2026_11_12_history.md#oversized-spans), compare incremental settlement proof with keeping the individual deltas. Preserve identity, exact native templates, anomaly checks and external source references. Review any change to delta identity with [evidence ownership](task_dag.md#agent_authored_conversations_design--conversations-agents-act-on-through-tools).

Start within one owner. Before any cross-service reference, decide ownership, authorization scope, lifetime and collection. A digest conveys no authority. Publish references atomically with content and protect shared values across Session deletion. Reuse native types and serializers.

Staging preview (2027-01-01 18:02 UTC, read-only Action
`bc93f88e-530b-47c5-8c98-fcfdd073f2ef`, Goose 65, History image `740425a`):

- The first 12,000 projection chunks by key fell within one Session; six were larger than
  the 256 KiB comparison cap. Comparing equal bytes within each field found 1,186,892 bytes
  of repeated stored chunk values, 1,093,988 of them in output chunks. Keeping one copy per
  group and charging 64 bytes per reference gave a modeled 1,082,749 bytes of savings in
  this sample. It did not measure page reclamation or represent the full deployment.
- A separate scan of 16,000 manifests reconstructed 160 selected output revisions (3.89 MiB
  of logical output). None had a linked loose native or semantic completion event to compare;
  114 had a linked packed semantic completion. The query did not decode packed blocks, so
  it did not measure how much output is shared with either event stream.
- Total relation sizes including indexes and TOAST were 7.41 GiB for projection chunks,
  3.79 GiB for manifests, 13.67 GiB for evidence links, 15.32 GiB for native links, 26.01 GiB
  for packed events and 0.66 GiB for loose events. These sizes do not quantify duplication.

Measure actual packed event bodies and projection bytes across multiple Sessions before
choosing a sharing unit. Account separately for link and index costs and verify that every
call and revision keeps its identity.

## Reduce metadata and webhook repetition

- Review [event blocks](../history_service/internal/storage/blocks.go), small chunks, revisions, link keys and entity indexes. Compare smaller keys, chunk coalescing, redundant link removal and additional packable kinds. Preserve observation identity, source links and immutable revisions. Measure sparse indexes over sorted immutable segments against [projection costs](../debug/storage/README.md#inside-postgresql-december-19).
- Reprice [webhook compression](../debug/storage/2026_11_25_census.md#webhooks) after body expiry. Preserve raw replay fidelity. In [normalized commit storage](../github_observer/internal/sources/github/state/commit.go), evaluate referencing immutable events from current state. Retain the target or materialize current values before expiry. Keep subscriptions and inbox lifetimes independent.

## Correctness and acceptance

- Specify which interfaces promise original event bytes and which promise equivalent structured
  content. Preserve unknown fields, ordering, numeric values, opaque signatures and provider/model
  compatibility. Arbitrary body sharing must not reorder signed reasoning or change requests.
- Preserve Session cursors, watermarks, replay conflict detection, source links, reconnect/follow
  behavior and read pages beginning inside compressed blocks. Represent intentional removal with
  the existing removal/settlement protocol; never silently turn it into missing history.
- Verify raw and projected consumers, immutable payload revisions, diagnostic evidence reads,
  deletion/retention and concurrent append/read/GC behavior. Update contracts where the public
  [History API](../history_service/api/history_service.proto) is described when they change.
- Use bounded and resumable historical conversion where needed. Keep schema changes in new
  migrations and make any loss of retained data an explicit operator decision. Control backfill
  WAL/archive pressure and physical replica lag; logical sync health alone is insufficient.
- Demonstrate physical savings and acceptable read/write costs on representative reasoning,
  tool-output and webhook workloads. Verify live rollout and existing-data conversion separately;
  distinguish reusable pages from space returned to the filesystem.
