# Agentplane staging storage

- [November 11 exhaustion](2026_11_11_exhaustion.md) · [Repeated bodies and settlement](2026_11_12_history.md) · [First packing and vacuum](2026_11_13_packing.md) · [Subsequent growth](2026_11_13_growth.md)
- [November capacity and encoding estimates](2026_11_25_census.md) · [PostgreSQL compression trials](2026_11_25_event_compaction.md)
- [Append sizes, WAL and checkpoints](2026_12_14_wal.md) · [Archive pressure](2026_12_15_archive.md)
- [HTTP cleanup and response exclusions](2026_12_19_cleanup.md) · [Sampler migration, WAL and recovery](2026_12_18_sampler.md) · [Repeat the census](#repeating-the-census)

**Backup hold.** Staging backups disabled and deleted December 17, 2026 ([#25426](https://github.com/agentydragon/ducktape/pull/25426)). Repack WAL (~170 GiB/day) filled the OVH HDD pools even at one day of retention. [Staging config](../../../cluster/cdk8s/agentplane/staging.py) sets `wal_archive=False`. No re-enable or Sampler journal deletion under the [operator hold](../../plans/task_dag.md#backup_restore_hold--respect-the-current-backup-disablement).

## December 25

Staging, 22:31 UTC, following the operator-reported vacuum. Read-only `postgres-3` replica, replay timestamp within 0.2 s of each sample. `pg_total_relation_size` includes indexes and TOAST. Compare with [December 20](#after-the-journal-rewrites-december-20).

| Database          | Block table           | Dec 20 GiB | Dec 25 GiB | Database GiB, Dec 25 |
| ----------------- | --------------------- | ---------: | ---------: | -------------------: |
| `central_sampler` | `sampler_event_block` |       58.9 |      13.37 |                24.32 |
| `sandbox_service` | `session_event_block` |       63.3 |      21.10 |                59.66 |

Available on `/var/lib/postgresql/data` — 145.4 GiB primary, 149.0 GiB replica (`df -B1`). These snapshots include intervening writes and migrations. Both `squeeze.log` tables were empty.

**Response summaries.** [Migration counters](../../postgres/background/README.md#observing), pass 1, `pass_skipped = 0` throughout. [Sampler](https://github.com/agentydragon/ducktape/blob/55ed5dc51fab42336da3f250f1d46dc7b195d8c3/agentplane/sampler/migrations/background.go) reported `rows_done` of 96 events, 764,546 blocks and 290,710 intents, last finish December 24 03:29 UTC. [History](https://github.com/agentydragon/ducktape/blob/55ed5dc51fab42336da3f250f1d46dc7b195d8c3/agentplane/history_service/migrations/background.go) reported 182 rows and 555,155 blocks, last finish December 24 08:21 UTC. These counters cannot count [fragmented objects deliberately left whole](../../sampler/README.md#provider-http-diagnostics).

## December 22

Staging block census — all APB v1 with sizes, 6,891,901 History and 2,682,717 Sampler. [Writer and repack checks](../../journal/eventblock/rollout.md).

Sampled Sampler journal blocks — final Responses objects accounted for 35% of bytes, `response.created` and `response.in_progress` echoes another 21.5%. The [November audit deduplication](https://github.com/agentydragon/ducktape/blob/9860064cb82ba09a55442f3af8e7a9d8e629412a/agentplane/debug/2026_11_12_sampler_audit_dedup.md) removed duplicate event arrays.

In the staging sample, central Session stream deltas accounted for about 15% of compressed
Sampler journal blocks and 20% of History's by size. [Settlement decision](../../plans/task_dag.md#central_delta_settlement--consider-dropping-central-sessions-streamed-deltas)

## After the journal rewrites, December 20

19:42 UTC, primary. Emptying [Code Mode host frames](../../sampler/README.md#code-mode-host-frames) cut stored journal payload from 38.4 to 5.2 GiB in Sampler (2,334,768 frames) and 42.9 to 9.9 GiB in History (2,345,128). File sizes below still included reusable space. See [December 25](#december-25) for sizes after vacuum.

| Table                                 | GiB, with TOAST and indexes | TOAST | Heap | Indexes |
| ------------------------------------- | --------------------------: | ----: | ---: | ------: |
| `central_sampler.sampler_event_block` |                        58.9 |  56.8 | 0.85 |    0.33 |
| `sandbox_service.session_event_block` |                        63.3 |  54.3 | 6.51 |    1.56 |

`central_sampler` occupied 76.7 GiB and `sandbox_service` 102.0 GiB. Free space per 251.9 GiB volume was 56.5 GiB.

## Inside PostgreSQL, December 19

10:55–11:40 UTC, replica before frame cleanup. Of 182 GiB used on one volume, databases held 181 GiB. History (`sandbox_service`) 99.9 GiB, `central_sampler` 75.6, `notifications` 4.2, others 1.4. [Sample attribution](#repeating-the-census) for journals, relation sizes elsewhere.

| Component                                  |   GiB | Share | What it is                                                                                                                                                                            |
| ------------------------------------------ | ----: | ----: | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Code-mode exec frames                      | ~69.1 |   38% | `javascript/send` `operation/request` boundaries: History 33.5, Sampler 35.6. See below.                                                                                              |
| History Thread projections                 |  31.9 |   18% | `thread_native_link` 10.3, `thread_evidence` 9.3, `thread_payload_chunk` 4.7, `thread_entity` 4.4, `thread_payload_manifest` 3.2. Indexes are 19.2 GiB of it.                         |
| Full Responses objects                     | ~19.4 |   11% | `response.completed` event plus result boundary in each journal (History 5.1, Sampler 7.9) and `sampler_intent.result_json` (6.3 for sampling, 0.1 for compaction).                   |
| Other journal entries                      | ~12.7 |    7% | Non-boundary observations 7.0; executor, tool and cell boundaries 2.9; other provider evidence 2.2 (Chat Completions, Anthropic, HTTP heads, wire digests); other code-mode 0.6.      |
| History block heap and indexes             |   7.7 |    4% | `session_event_block` rows outside TOAST, which hold the `cursors` and `sizes` arrays (6.2 GiB heap), and 1.5 GiB of indexes.                                                         |
| Responses streaming events                 |  ~7.1 |    4% | Deltas and item added/done events: History 3.7, Sampler 3.4.                                                                                                                          |
| Other intent data                          |  ~6.6 |    4% | Executor, tool and cell request/result JSON (~3.2 GiB) and the heap rows of 3.2M intents.                                                                                             |
| Responses `created` / `in_progress` events |  ~6.5 |    4% | Echo instructions and tools without output: History 2.4, Sampler 4.1.                                                                                                                 |
| History loose `session_event`              |   5.7 |    3% | ~0.4 GiB live payload in 565,749 rows; most of the 4.9 GiB TOAST is space freed by packing, reusable but not returned to the filesystem.                                              |
| Other Sampler tables                       |  ~4.5 |    2% | `sampler_content` 2.2, `sampler_context` 0.8, `sampler_request_recipe` 0.8, then tables under 0.2 each.                                                                               |
| Notifications                              |   4.2 |    2% | `github_delivery` 3.6.                                                                                                                                                                |
| Everything else                            |  ~2.8 |    2% | Egress decisions 0.7, Sampler block heap and indexes 1.0, empty `session_http_body` 0.3 ([#25748](https://github.com/agentydragon/ducktape/pull/25748)), Actions 0.3, Dispatcher 0.2. |

The remaining ~2.8 GiB is journal compression shared between categories, which leave-one-out costs do not assign.

**Journal composition.** Each cell is the compressed bytes the category costs: the drop when the sampled blocks are recompressed without it. GiB applies that share to the table's TOAST (History 54.2, Sampler 57.1 GiB). Raw is the share of decoded bytes.

| Entry category                      | History GiB (share) | Sampler GiB (share) | Raw share, History / Sampler |
| ----------------------------------- | ------------------: | ------------------: | ---------------------------: |
| Code-mode exec frames               |        33.5 (61.8%) |        35.6 (62.4%) |                62.5% / 66.3% |
| Full Responses objects              |          5.1 (9.5%) |         7.9 (13.8%) |                12.7% / 13.0% |
| Non-boundary observations           |          4.9 (9.1%) |          2.1 (3.7%) |                  9.1% / 5.1% |
| Responses streaming events          |          3.7 (6.9%) |          3.4 (6.0%) |                  6.6% / 6.2% |
| Responses `created` / `in_progress` |          2.4 (4.5%) |          4.1 (7.1%) |                  4.2% / 4.5% |
| Executor, tool and cell boundaries  |          1.4 (2.6%) |          1.5 (2.6%) |                  2.1% / 2.3% |
| Other provider evidence             |          1.2 (2.1%) |          1.0 (1.7%) |                  1.9% / 1.6% |
| Other code-mode frames              |          0.3 (0.5%) |          0.3 (0.6%) |                  0.9% / 0.9% |

**Code Mode.** `request.request.enabled_tools` accounted for 99.9% of each [historical execute request](https://github.com/agentydragon/ducktape/blob/ffa15dd1cc867a4b3f504b8eb3f2bc94a7153581/agentplane/sampler/internal/codemode/wire.go) by bytes (~0.83 MiB/frame). History sampled 26 distinct catalogs in 242 frames, Sampler 19 in 485. Substituting a 64-character digest cut compressed bytes 61.7% and 62.3% (~69 GiB before dictionary costs). The [December 20 rewrite](#after-the-journal-rewrites-december-20) emptied the frames.

**Responses.** Both journals stored the terminal object twice, in `response.completed` and the sampling result. Dropping only the event saved 1.4% in History, 5.2% in Sampler. The intent copy took 6.3 GiB for ~19 GiB of sampling JSON. `provider_wire` held digests only and both detached HTTP body tables were empty. [New writes use summaries](../../sampler/README.md#provider-http-diagnostics).

## Repeating the census

- `agentplane-staging` PVCs — maximum `kubelet_volume_stats_used_bytes` per claim. Missing gauges mean unknown use. Keep replicas separate. For off-volume logical backup bytes use `SeaweedFS_s3_bucket_size_bytes`.
- Read-only replica, statement timeout, bounded `work_mem`. Avoid spills on a full disk. Reconcile `pg_database_size` per database plus `pg_ls_waldir()` against that filesystem.
- Rank `pg_stat_user_tables` by `pg_total_relation_size(relid)` including heap, indexes and TOAST. Separately sum `pg_column_size` on stored datums before extracting fields. Output totals only.

For the December 19 journal attribution, pipe `encode(payload,'hex')` from a SYSTEM page sample on the replica (seed 11: 0.1% of History blocks, 6,604 blocks; 0.2% of Sampler blocks, 4,852 blocks) into Python inside the `postgres` container. The CNPG `system` image ships `python3` with `zstandard`. Decode each APB block, then classify each `EventEntry` by observation, `BoundaryRecord` boundary and direction, and the trailing `type` of Responses evidence: canonical JSON sorts keys, so `type` comes last. Recompress each block at zstd level 3 without one category at a time; recompressed totals came within 1.1% of stored bytes. Intent figures are `pg_column_size` sums by `effect_kind` over a 1% sample (seed 7). Print totals only.
