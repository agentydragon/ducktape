# Move Thread archive state to Dispatcher

This runbook is for the pending archive ownership cutover. The App's `thread.archived` column is
still authoritative until the App cutover is deployed. The Dispatcher archive RPC alone does not
migrate it. Preserve the App database, Session records, retained History and queued commands.

## Before the cutover

- Deploy the Dispatcher archive RPC to every replica and verify the deployed version. An older
  replica does not report archive state, even though the database constraint prevents reopening an
  archived Session.
- Prepare and test the App version that reads and writes Dispatcher archive state. Do not apply the
  migration until that version is ready to deploy and its system tests have passed.
- Back up the App metadata and Dispatcher database, and verify the backups. Record the exact App
  image and Dispatcher image needed for rollback. Inventory the App's archived Thread IDs, and each
  Session's activity, queued and delivering commands, inbox and subscriptions. The migration's
  activity check does not enumerate the Dispatcher command queue or prove an observed host has
  finished every in-flight operation.
- Resolve missing Dispatcher Sessions and retained-History-only Threads explicitly. The migration
  refuses missing Sessions; it never deletes their App metadata or History.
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
   activity, an open Session, a missing Session, or a Dispatcher archive absent from the App set
   blocks apply. Report and investigate held Dispatcher commands separately.
3. With all fences still held, run the same binary with `--apply-archive-migration`. It locks App
   Thread metadata against writers, rechecks its inventory, archives each eligible Session, then
   compares the full Dispatcher archive set to the locked App snapshot. Each Dispatcher call is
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
it without deleting either database or History. Keep a Dispatcher version that understands archive
state until the rollback's admission and read semantics have been verified.
