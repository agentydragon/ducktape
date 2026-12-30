# Background migrations

A background migration changes existing rows after the service is serving, in short batches that resume
after a restart. Use one for any data change whose run time grows with the row count of a table that grows,
such as journals, Thread projections and receipts. [Startup migrations](../migrate/README.md) then stay
size-independent: they add or drop columns, tables, triggers and `NOT VALID` constraints, and change small
tables. A row loop at startup holds its locks for the whole attempt and loses all progress when it hits the
deadline.

## How it runs

- A service declares one `Set` per database: its table and its migrations, each made with
  `background.New(name, batch)`. Migrations run one at a time, in registration order, across all replicas.
  Append new ones at the end. A name is stored in the database; never reuse one for different work.
- Goose migrations create the table once with `Set.CreateTable` and enqueue each migration with
  `Set.Enqueue(name)`.
- The serving binary starts `Set.Runner(db, options).Run(ctx)` once it serves, on every replica, on a pool
  of its own. The migration row's lease lets one replica run batches at a time. `Options` are required
  service settings: a required [`Runner`](runner.proto) field read with `OptionsFromConfig`.
- Each batch renews the lease, then commits its changes and its new cursor in one transaction. A restart
  resumes after the last commit.
- A pass ends when a batch returns no next cursor. If the pass skipped rows, for example locked ones,
  another pass starts after `PassDelay`. Otherwise the migration is finished.
- The Runner waits `BatchDelay` between batches. It pauses while any replication slot retains more than
  `MaxRetainedWAL` bytes, so a backfill can't invalidate a logical or replica slot. It
  also pauses while any slot's `wal_status` is `unreserved` or `lost`, until the slot catches up or its
  consumer is rebuilt: a lost replica slot leaves the primary as the only current copy. A
  failed batch records `last_error` and is retried after `Poll`.

```go
var Background = background.Set{
	Table:      "<service>_background_migration",
	Migrations: []background.Migration{background.New("<name>", batch)},
}

// Release N:
goose.NewGoMigration(41, &goose.GoFunc{RunTx: Background.CreateTable}, nil)
goose.NewGoMigration(42, &goose.GoFunc{RunTx: Background.Enqueue("<name>")}, nil)
// A later release, before relying on the result. Pass the serving Runner's options.
goose.NewGoMigration(45, &goose.GoFunc{RunDB: Background.RequireFinished("<name>", options)}, nil)
```

## Writing a batch

- **Cursor.** Use a unique, ordered key, usually the primary key. Composite keys and random UUIDs work:
  insertion order doesn't matter. Advance strictly on each page. Returning the same non-null JSON cursor
  rolls back the batch and records an error. The batch must enforce ordering itself; the runner can't detect
  backward moves or longer cycles. Every Agentplane table has a primary key
  except `session_dispatcher.session_activity_watch`.
- **Page by key first, then filter.** Select the next keys after the cursor, then change the rows among them
  that still need it. Filtering inside the keyset query can scan far past one batch when few rows remain.
  **Gotcha:** pass the page's keys to later statements as arrays (`unnest`), not as a range between the first
  and last key. PostgreSQL estimates a composite-key range from its first column alone, and on a big table it
  can plan a full scan for every batch.
- **Never carry a `ctid` across transactions.** An update moves the row.
- **Don't wait on serving writers.** Lock with `FOR UPDATE SKIP LOCKED` and report the skipped rows, which
  makes the Runner take another pass. Every other lock wait is bounded by `LockTimeout`.
- **Bound each batch** to about 1,000 rows or a few MB.
- **Make repeats harmless.** Later passes revisit rows that earlier passes changed.
- **Take the service's own locks** where its serving code needs them for these rows, such as a per-Session
  writer lock.

## Release sequence

A change to every row of a big table takes two releases.

1. **Expand, release N.** Goose adds the new column or table, adds any trigger that covers older writers,
   and enqueues the migration. Release N's writers fill both shapes, and its readers accept both.
2. **Backfill.** The Runner fills the remaining rows while release N serves.
3. **Contract, release N+1.** Goose runs `Set.RequireFinished(name, options)`, then the steps that rely on the result:
   constraints that trust the backfill, drops and renames.

- **Older writers.** A trigger must populate the new representation on every old-format insert or update,
  including writes behind the cursor. Clearing a value alone is unsafe: the pass may never revisit the row.
  If the trigger cannot keep both representations correct, wait until the old writers are gone to enqueue
  the migration. If an earlier pass already ran, enqueue a separate repair pass before contracting.
- **`RequireFinished`** returns immediately for a completed migration. Otherwise startup uses the same
  replication checks and batch and pass delays as the serving Runner, within the migration deadline.
  A replication pause, competing lease or timeout blocks the contract step. Committed batches remain
  available for the previous release to resume. A fresh database normally finishes in one empty batch.
- **Hold the schema still.** Between enqueuing a migration and `RequireFinished`, don't alter the tables its
  batch reads or writes.
- **Ordering.** Goose always runs first, because it enqueues. Background migrations run in registration
  order. A Goose step that must wait for background work goes in the next release, after `RequireFinished`.

Only the runner should set `finished_at` after a complete pass with no skipped rows.
Never set it to pause a job: both `RequireFinished` and retirement treat it as proof
that the backfill succeeded.

## Squashes

A service can squash its startup migrations once each of its background migrations is finished and the
release that requires it is deployed. The squash removes those migrations' registrations and
`RequireFinished` calls. To remove the corresponding progress rows from System, add a new transactional
Goose migration using `Set.Retire(sourceTables, names...)`. List every table the jobs backfilled.
Retirement requires a completion record for each named job unless every source table is empty, as on
a fresh database whose baseline registered the jobs. It preserves Goose history and other jobs' progress.

Before upgrading a populated database across the first retirement, run the
[previous release](https://github.com/agentydragon/ducktape/tree/f8735fb8/agentplane)
until System shows all jobs finished: Actions through Goose 29, Dispatcher 64, History 50 and Sampler 77.
Goose version alone does not prove that the background work finished.

## Observing

- The `Set.Table` row has `pass`, `rows_done`, `pass_skipped`, `cursor`, `finished_at`, `last_error` and the
  lease columns.
- Logs carry `background_migration`: progress once a minute, pass ends, completion, pauses and failures.
- In `pg_stat_activity`, a batch's `application_name` is `background_migration.<name>`.
- [`migrationstatus`](../migrationstatus/service.go) serves `agentplane.migrations.MigrationService`
  ([`migrations.proto`](../migrationstatus/migrations.proto)): the Goose schema version and each row's state from
  `Set.Status`, with the pause the Runner would apply now. A watch rereads every `status_interval` and sends
  only changes. Register it beside the Runner, with the same `Runner` settings.
