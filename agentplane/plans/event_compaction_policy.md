# Compare PostgreSQL journal layouts

For [`JOURNAL_STORAGE_DESIGN`](task_dag.md#journal_storage_design--choose-how-to-store-retained-event-values), find the cheapest layout that preserves exact events and meets read, append and recovery budgets. Measure both services on one exported range. Compare separate layouts, shared encoding and reuse of sealed blocks on export. Count both stored copies, encode/decode CPU and WAL. Preserve idempotent import, independent retention and Sampler recovery during a History outage.

## Controls and candidates

Use [APB v1](../journal/eventblock/block.go) with the deployed profiles as the control. Record overrides to [Sampler](../sampler/config.proto) and [History](../history_service/config.proto) defaults. Recheck the [November experiments](../debug/storage/2026_11_25_event_compaction.md) with the [post-cleanup mix](../debug/storage/README.md#december-25). Staging no longer journals the [large tool catalogs](../sampler/README.md#code-mode-host-frames) that drove the boundary results.

| Question                                                                           | Vary                                                                                          | Include in the comparison                                                                                                                                    |
| ---------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| [Sampler](../sampler/README.md#apb-v1-journal-repacking-and-verification) ordering | Contiguous sequences vs streams split by kind                                                 | Break at gaps. Charge the split for locators, merge and restoring an ordered continuation.                                                                   |
| [History](../history_service/README.md#incremental-storage-compaction) ordering    | Per-kind vs mixed vs separating large boundary records                                        | Store actual cursors and sizes. Charge overlapping streams for predecessor seeks and a discriminator. Merge references before loading selected TOAST values. |
| Where to seal                                                                      | 64, 128, 256, 512, 1,024 and 2,048 KiB framed input, independently of 32, 128 and 256 entries | Include threshold crossings, incompressible frames, partial tails and oversized singletons. Test 8 MiB for large scans against point-read amplification.     |
| Codec                                                                              | Zstd 1 vs 3 on identical groups, gzip best speed and level 6 as historical controls           | Separate codec CPU and read memory from stored size. Include cold rewriting and its WAL before considering a profile by age.                                 |
| When to seal                                                                       | In the append vs sealing immutable prefixes in the background                                 | Measure Session lock duration, tail reads, insert/delete churn and append latency.                                                                           |

Keep Sessions separate for authorization and deletion. Every block must decode from its bytes and version alone. Test malformed lengths, truncation and high expansion at the reader's hard limits, independent of writer targets. Budget concurrent decoders, compressed input, indexes and output objects.

### PostgreSQL alternatives

Repeat the [physical trial](../debug/storage/2026_11_25_event_compaction.md#physical-postgresql-layouts) on an idle disposable instance matching staging. For each arm use fresh tables and set storage and compression **before** inserting plain values through the service driver. Existing TOAST values can retain their old encoding. Verify with `pg_column_compression` and `pg_column_size`, then compare `pg_total_relation_size` including auxiliary tables and indexes.

- **Ordinary rows.** One `bytea` per event, `EXTENDED`, PGLZ vs LZ4. Key by Session and cursor, index History by Session, kind and cursor too. Price the extra rows against eliminating block locators, sparse merge, decoding and repacking.
- **Same groups.** Uncompressed framed blocks with `EXTENDED` and PGLZ or LZ4 vs application-compressed blocks with `EXTERNAL`. Include heap, TOAST, chunk indexes, database CPU and the cost of fetching one event.
- **TimescaleDB.** Verify columnstore availability and licensing in the [OSS image](../../cluster/cdk8s/cdviz/timescale.py) before testing. On disposable CNPG, check [extension](../../cluster/cdk8s/cdviz/database.py) compatibility, upgrades, standby replay and restore. Compare hot rows and closed chunks segmented by Session, optionally kind, ordered by cursor. Test sparse Sessions, opaque payloads, point pruning and range deletion. Preserve global (Session, cursor) uniqueness across time partitions. Charge any global locator to this arm.

### History point-read cache

Measure same-replica reuse and decode CPU by read shape before sharing a cache across requests. Replay traces within a byte budget that leaves room for concurrent decoders. Admit only if a canary justifies the resident memory in latency or CPU saved.

Skip scans, exports and repacks. Charge decoded bytes plus offsets. Resolve authorization and cursor in the current snapshot before cache lookup. Key immutable block versions separately even at the same first cursor. With a warm cache, verify repack replacement and deletion from new snapshots.

## Workload and measurements

1. Freeze ordered Session windows across days, volumes, providers, models, tail vs sealed and evidence subtypes. Include ordinary rows and blocks through recorded end cursors. Stratify by visible reasoning and delta counts. Keep a held-out day.
2. Start with purpose-built Sessions. Keep any real captures under source access and retention rules. Record format, checksum, capture point, frame bytes, order, turn boundaries and arrival times. Count turns, calls, events and bytes by kind. Mark missing usage unknown. Publish only aggregate results and reproduction steps.
3. Screen grouping and targets in memory at a fixed codec. Replay identical frames, seeds and query traces through each finalist's ingestion path into disposable databases. No model or tool calls. Alternate arm order and report variation by Session and day.
4. Exercise point reads, forward and reverse pages, filters, sequential recovery/export and concurrent range removal. Test byte-limited pages beginning inside blocks, live follow, reconnect and exact ordered readback after restart. Preserve unknown fields, logical counts, source links, settlement and projections.

Report per service and combined, counting each turn once.

- Allocated heap, TOAST and index growth per MiB of serialized input, per million events and per turn. Estimate daily growth using turns by workload, expiry and page reuse. Keep WAL per append and per repacked event separate.
- Per read shape, blocks fetched, compressed bytes read, decoded bytes per returned byte and hot/cold p50, p95 and p99. Include lock time, throughput, service vs database CPU and peak memory. Weight by observed frequency while reporting rare recovery paths separately.
- Reject any replay mismatch or budget violation. Report winner, runner-up, affected paths and code retired. Prefer the smaller footprint, then simpler representation and smaller read unit within measurement uncertainty. Bring the comparison for review before changing defaults.

### Optional end-to-end replay

Drive the real App and harness with recorded commands, steering, approvals and cancellations. Record responses where the harness consumes them, including LLM ingress for Codex. Preserve chunk timing, errors and completion order. Map fresh process and call IDs to the recording. Stop on an unexpected call. Let the exporter or runner feed History exactly once. Compare frames and bytes by kind. Use frozen journal input for byte-identical comparisons.

Start with a command that yields a handle, produces output in two parts and exits.

- **Sampler.** Wrap the [executor client](../env/runtime/execution/executor.proto). Record requests, responses, RPC errors, `OpenSession` wakeups, frames and closure. For `ReadProcess`, retain cursor, chunk sequence and bytes, next cursor and exit status, including empty reads. Replay through real polling and result formatting without an executor. Record Actions separately.
- **Codex.** In an isolated runtime, relay [exec-server WebSocket](../env/runtime/execution/docs/codex_executor.md) via `CODEX_EXEC_SERVER_URL`. Preserve connections, JSON-RPC correlations, unsolicited notifications and delivery times both ways. Replay without an upstream. Check app-server output deltas before completion and the resulting History events. Record tools bypassing exec-server separately.

## Before changing a writer

- Track available bytes per claim and the smaller reserve. Compare six- and 24-hour slopes. If the short slope crosses 20% free within 24 hours, verify backing capacity and prepare declarative expansion. Budget replacement blocks, WAL, rollback and operating reserve before repacking. Projected savings buy no headroom.
- Roll out compatible readers first. [Verify new writes](../journal/eventblock/rollout.md) before historical repacking. Keep stored data readable on writer rollback. Pause on low headroom, lag, WAL or latency regressions.
- Compare dry runs with bounded [History](../history_service/README.md#online-historical-repack) and [Sampler](../sampler/README.md#apb-v1-journal-repacking-and-verification) repacks in both size directions. Cover whole intersecting source blocks, busy Sessions, mixed versions, concurrent append/read/delete, crash between batches, a no-write rerun and restore through the opening cursor. A reader must see one atomic generation. Never advance past an unprocessed overlapping block.
