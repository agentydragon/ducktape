# Thread sync over History events

**Accepted 2026-12-23 22:53 UTC.** Replace Electric with History's event stream, filtered per item,
and fold the thread view in the frontend. The browser now reads History's Events
([thread view synchronization](../../docs/thread_view_sync.md)); the App and its tests no longer
know Electric, and staging's Electric objects go with #27589. What remains is Electric's footprint
in History's database.

## Remaining steps

The [task DAG](../task_dag.md#electric_removal--remove-electric) node `ELECTRIC_REMOVAL` tracks both.

1. **Drop the replication slot** `electric_slot_agentplane_history` once Flux has pruned the Electric
   Deployment, which would otherwise recreate it. An orphaned slot retains WAL up to
   `max_slot_wal_keep_size`, and History's background migrations pause while any slot retains more
   than their `MaxRetainedWAL` (`postgres/background/status.go`). History's own role cannot drop it, so
   it is an operator SQL request through the `kubernetes_admin` Action on the primary PostgreSQL Pod.
   Rollback: none needed; a restored Electric creates its slot again and resyncs.
2. **A History migration** drops `electric_publication_agentplane_history` and revokes the
   `electric` role's grants from History's baseline. The `electric` role stays until the baseline
   stops granting it.

## Open questions

- **Default budgets.** The client's constants (`sessions/history_sync/view.ts`) await a staging
  measurement of open and reload cost on a phone, per model family: visible reasoning (Qwen) and
  hidden reasoning (GPT) differ in size.
- **Folded tool-call line.** A 2 KiB argument budget covers most calls (p90 1.1 KB for GPT and
  1.5 KB for Qwen; p99 4.0 and 4.6 KB). A large argument such as a file write shows the tool name and
  size until opened.
- **Reopening for `follow_items`.** Opening a still-running body costs one stream reopen; the same
  measurement shows whether that is noticeable on a phone.
