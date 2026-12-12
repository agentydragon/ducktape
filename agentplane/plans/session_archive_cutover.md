# Move Thread archive state to Dispatcher

This runbook is for the pending archive ownership cutover. The App's `thread.archived` column is
still authoritative until the App cutover is deployed. The Dispatcher archive RPC alone does not
migrate it. Preserve the App database, Session records, retained History and queued commands.

## Before the cutover

- Deploy the Dispatcher archive and historical Thread APIs to every replica and verify the deployed
  version. An older replica does not report archive state or support the historical catalog, even
  though the database constraint prevents reopening an archived Session.
- Prepare and test the App version that reads and writes Dispatcher archive state. Do not apply the
  migration until that version is ready to deploy and its system tests have passed.
- Back up the App metadata and Dispatcher database, and verify the backups. Record the exact App
  image and Dispatcher image needed for rollback. Inventory the App's archived Thread IDs, and each
  Session's activity, queued and delivering commands, inbox and subscriptions. The migration's
  activity check does not enumerate the Dispatcher command queue or prove an observed host has
  finished every in-flight operation.
- Inventory Threads without Dispatcher Sessions, including those without retained History. The
  migration preserves each as a separate historical Thread record; it never creates a runnable
  Session, deletes App metadata or deletes History.
- With operator authorization to interrupt active turns, run the App binary as the App service
  identity with `--close-legacy-archived-sessions`. It locks App Thread metadata against writers,
  calls Dispatcher CloseSession for each archived Thread and emits one JSON line per result. It
  reports missing Sessions for reconciliation without deleting metadata or History. Close is
  idempotent, so rerun after a partial failure; this command can temporarily block App metadata
  writes. Inspect and resolve active, unknown or in-flight work afterward. Closing requests an
  interrupt for an observed turn and holds queued commands; its response does not prove a turn
  stopped. The archive import itself refuses to initiate a close of an open Session.

## Maintenance window

1. Stop and drain **all** ordinary App replicas and fence their restart, including GitOps or other
   reconcilers. No old App writer may run again until the migration is either completed or rolled
   back. Fence other senders and wake sources and settle in-flight work. The migration's database
   lock alone does not provide these fences.
2. Run the new App image as a one-off maintenance workload with the App's service identity, its
   normal database and Dispatcher configuration, and no serving listener. Run the binary with
   `--plan-archive-migration` and retain its JSON output. Resolve every reported issue. An unknown
   activity on a real Session, an open Session, or a Dispatcher archive absent from the App set
   blocks apply. Missing Sessions are reported as historical Threads, including those without
   History. Report and investigate held Dispatcher commands separately.
   For a closed central-sampler Session with failed materialization, a deleted executor and unknown
   activity, do not infer that the sampler is stopped from the deleted executor. If the sampler's
   authoritative database shows no Session with that exact ID, and all in-flight placement requests
   are settled under the fences, the operator may attest to that single reviewed ID with
   `--reviewed-absent-central-session=<canonical-uuid>` on both the plan and apply commands. The
   output marks the reviewed row. Repeat the sampler check while fences remain held immediately
   before apply. The option is not evidence by itself and cannot waive other activity issues,
   open admission, mismatched materialization, or an absent App archive flag.
3. With all fences still held, run the same binary with `--apply-archive-migration`. It locks App
   Thread metadata against writers, rechecks its inventory, archives each eligible Session and
   imports each historical Thread, then compares the full union of Dispatcher archives to the
   locked App snapshot. Each Dispatcher call is
   idempotent. If it fails, keep the fences held and retry after resolving the error: an earlier
   subset may already be archived. Retain the output and verify success before continuing.
4. Start only the App version that uses Dispatcher archive state. Verify the migrated archived
   count and IDs, thread visibility and retained History, unarchive without reopening, and rejection
   of reopen while archived. Release the send and restart fences after those checks. Keep the old
   App column and backup until rollback is no longer needed; it is no longer authoritative after
   the switch.

The maintenance command is not a substitute for the deployment fences. In particular, it cannot
stop an old replica restarting after its table lock is released or stop a sender racing the activity
check. An archive result establishes the admission fence, not completion of execution cleanup,
subscription cancellation or Identity-claim release.

## Rollback

Before the read switch, keep the old App stopped until the import is either completed or a
reconciled rollback is prepared. After the switch, freeze archive and reopen writes, inventory
Dispatcher's current archive set, and copy those flags back into the retained App metadata before
starting old App writers. Verify both sets. Leave Sessions closed: automatically reopening them could
resume held commands. If a Dispatcher record cannot be reconciled to App metadata, stop and resolve
it without deleting either database or History. Keep the Dispatcher schema, ID reservation triggers
and historical records in place, and keep a Dispatcher version that understands archive state until
the rollback's admission and read semantics have been verified.
