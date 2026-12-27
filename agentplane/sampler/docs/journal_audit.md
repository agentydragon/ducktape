# Sampler journal eligibility audit

[Staging hold](../../plans/task_dag.md#sampler_journal_prune_trial--test-one-protected-prefix). Both previews are read-only. Independent repeatable-read snapshots can diverge during inspection. Neither preview authorizes protection or deletion. [Historical tail comparison and blockers](../../debug/storage/2026_12_19_cleanup.md#same-snapshot-tail-comparison).

## Inventory complete physical prefixes

Start [the SQL preview](journal_reclamation_preview.sql) on History with a read-only login that can reconnect to `central_sampler` on the same server. Use the Sampler's configured `history_target` as destination. Select the History connection by `pg_service.conf` name. The [proposed trial](../../plans/sampler_journal_retention.md#implementation-and-validation-gates) keeps 4,096 entries. Both previews default to 256.

```bash
PGSERVICE="$HISTORY_READ_ONLY_SERVICE" psql -X \
  -v destination="$SAMPLER_HISTORY_TARGET" -v recent_tail=4096 \
  -f agentplane/sampler/docs/journal_reclamation_preview.sql
```

- The inventory assumes complete local coverage from cursor 1. For a reclaimed prefix use the floor-aware exact audit below.
- Bounds accumulate across whole rows and APB blocks. A block crossing the tail, export checkpoint, matching History cursor, settlement or removal boundary stays local.
- Quiescence exclusions can overlap. The quiescent total bounds candidates by metadata. The final stage adds observed History protection, without validating Sampler's proof or store binding.

## Exact comparison

From a trusted operator shell, provide read-only database URLs via `AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL` and `AGENTPLANE_HISTORY_DATABASE_URL`. Even a zero floor requires read access to `sampler_journal_protection`, absent from the [staging diagnostic reader](../../../cluster/cdk8s/agentplane/reader_tables.py).

```bash
bb run //agentplane/sampler/cmd:main_bin -- audit-journal \
  --config /path/to/central-sampler-settings.json \
  --all --recent-tail 4096 --max-sessions 200 \
  --max-entries-per-session 10000 \
  --max-encoded-bytes-per-session 268435456
```

For one Session replace `--all` with `--session SESSION_ID`. Record inspection bounds, `session_list_truncated` and `inspection_truncated`. Raise limits deliberately for a longer prefix.

Up to the earlier of the completed-export checkpoint and tail boundary, the [audit](../internal/sessionstore/journal_audit.go) checks the source, Sampler writer SPIFFE ID, execution Identity name and UID, executor UID and any name supplied by both sides, seal, cursors and every protobuf field including opaque payload and unknown fields. Gaps, unsupported rows, inline diagnostics and missing, settled, removed, corrupt or mismatched History entries stop the prefix. A live owner, setup, active turn or command, recovery block, queued command, unresolved intent, live cell or process, or pending interrupt prevents quiescence.

`exact_matched_encoded_bytes` counts local payload in matching complete records. `reclaimable_*` stays zero because this comparison does not verify durable protection. Measure heap, TOAST, indexes, WAL and physical space separately.

## Regression coverage

- [Audit](../internal/sessionstore/journal_audit_test.go) checks the retained suffix, binding, packed entries, truncation and duplicate storage.
- [Proof](../internal/sessionstore/protect_journal_test.go) and [reclamation](../internal/sessionstore/reclaim_journal_test.go) exercise lost replies, concurrent changes and rollback after physical deletion. With History offline, `TestReclaimedSessionContinuesWithHistoryOffline` checks duplicate admission, prepared request readback, retry and unfinished sampling.
- [Export](../internal/sessionstore/exporter_test.go) reannounces after a concurrent reclaim. [History](../../history_service/internal/storage/protection_integration_test.go) rejects later settlement and removal of protected frames.
- [Cross-service PostgreSQL tests](../../history_service/internal/ingress/sampler_export_test.go) drop a committed proof reply, retry and check History pagination after reclamation. `TestRestoredHistoryReconcilesReclaimedSamplerJournal` distinguishes lost protection (block export even with complete data), missing suffix (resend) and stale snapshot alone (reannounce).
