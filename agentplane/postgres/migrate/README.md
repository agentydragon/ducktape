# Agentplane database migrations

Every PostgreSQL-backed service embeds its Goose migrations in the serving binary. Normal
startup calls `Run(ctx, databaseURL, migrations.Up)` before starting application workers or
handling requests. The context is cancelled by SIGINT/SIGTERM. Migration failure exits startup;
the process never serves against a partially initialized schema.

`Run` retries initial connections for at most two minutes, then allows two minutes by default for
migration, including advisory-lock waiting. A service may set its own migration timeout with
`WithMigrationTimeout`; its startup probe must cover both budgets. Migration connections have a five-second DDL lock timeout, so
schema changes fail instead of indefinitely blocking serving writers. Failed SQL is not blindly
replayed inside `Run`; Goose transactions/history and any registered Go migration define what
the next startup resumes. Log connection failures, migration start/completion and returned errors.

Each service owns embedded migration files, a stable Goose history table and a stable advisory
lock key, declared as a `Schema` whose `Up` builds Goose's `Provider` with its PostgreSQL session
locker and disabled global registry.
Every replica may initialize; the lock serializes migrators. It does not stop application writers.
Release migration resources before starting the runtime's pools, leases, workers and listeners.

Services use rolling updates. Schema changes must support old and new writers overlapping, or
provide an explicit writer cutover for the incompatible change. A startup probe allows five
minutes for initialization, covering both shared budgets and ordinary startup. Readiness stays
false until the service can handle requests. An init container or completed migration Job is not
the schema authority; the database's own Goose history is.

The same binary accepts `--migrate-only`, with the service's database URL environment variable.
[servicecmd.Command](../../servicecmd/command.go) calls `RunOnly` before loading serving settings
or starting telemetry. Its `Run` callback still migrates on normal startup. Binaries with custom
commands call `RunOnly` directly with their signal-aware context. History Service also reads
its configured migration timeout. Fixtures can prepare databases with the same binary and
migration provider used in production.

## Schema changes and baselines

- Add changes as new versioned Goose SQL files or explicitly registered Go migrations. Applied
  migrations are immutable unless the operator explicitly selects a squash. No unversioned
  startup data converters or recurring validation of a retired migration framework.
- A squash must preserve deployed Goose history, schema object identities and data. Test fresh
  creation and startup at the deployed version. A baseline at an already applied version is
  skipped. If the baseline also upgrades an older version, check that predecessor explicitly
  before changing it. Reject unknown or partial predecessors with an actionable error. Keep the
  check in the migration. `CREATE TABLE IF NOT EXISTS` does not validate a table's shape.
- Use transactional changes where possible. A Go backfill with several transactions must make
  interrupted progress safe to resume; store any required progress durably. Completed transforms
  are skipped by Goose history on later startups.
- Reverting a service binary does not imply downgrading its database. Use a compatible older
  binary or an explicitly reviewed forward repair/restore procedure; do not claim a comment-only
  `Down` block reverses retained state.

### Check rollback before a squash

Goose checks for missing lower versions registered by the binary. An older binary can
refuse to start even when the schema matches and the maximum version is unchanged.
This affects rolling updates if an old replica can open a database or journal created
by a new one. A successful restart on a long-lived staging database covers only that
database's history.

In the [2026-12-12 rollback probe](https://app.buildbuddy.io/invocation/36c3cfeb-5bbd-4a77-b670-4e1cd07cd880),
the pre-squash App provider rejected a fresh v8 database missing versions 3–7.
The Runtime v7 provider rejected a fresh v7 journal missing 4–6. A direct v4 to v7
upgrade also left gaps at 5 and 6. [Control runs](https://app.buildbuddy.io/invocation/3361ec76-5434-44e1-9ba8-a11aec741f2b)
confirmed that both providers reopened databases with complete histories.

1. Check the primary in `agentplane-staging` for each service. Read the latest row per
   version from its own Goose table. For example, connect to `app` and run

   ```sql
   SELECT version_id, is_applied
   FROM (
       SELECT DISTINCT ON (version_id) version_id, is_applied
       FROM agentplane_app_goose_version
       ORDER BY version_id, id DESC
   ) AS latest
   ORDER BY version_id;
   ```

2. Compare applied versions with the migrations in every serving and rollback binary.
   For Runtime, check `runner_goose_version` in each retained journal using a consistent
   read-only SQLite view. Account for stopped Sandboxes with unmounted state volumes.
   Image tags alone cannot establish on-disk history.
3. On disposable databases, run the candidate on both empty storage and copies of each
   supported predecessor. Then run the previous provider's `Up` against each result.
   Check application reads and writes separately. If Goose rejects a gap, keep older
   writers away from that storage and use a rollback build that understands the baseline.
   Never clear Goose history or mark skipped migrations applied by hand.
4. For [Environments v8](../../environments/README.md#template-uid-rollout), confirm a
   hold on template deletion and same-name reuse before migration, including changes
   from Crossplane and Flux pruning. Record missing template names. Before lifting the
   hold, verify every controller replica uses UIDs, check the stored pins, and confirm
   previously missing templates still report `TemplateNotFound`. Keep the pins on rollback.

### Sampler and History baselines

| Service | Bootstrap SQL                                                              | Goose history                   |
| ------- | -------------------------------------------------------------------------- | ------------------------------- |
| Sampler | [47](../../sampler/migrations/schema/0047_baseline.sql)                    | `central_sampler_goose_version` |
| History | [28](../../history_service/internal/migrations/history/00028_baseline.sql) | `history_service_goose_version` |

Each baseline keeps the service's advisory lock and uses the version already deployed at
the squash. On an empty database Goose creates the schema and records that version. When
the version is already applied, Goose skips the bootstrap and leaves the earlier ledger,
schema and evidence intact. Later migrations still run.

Neither bootstrap upgrades an older populated database. If startup reports that it expected
an empty database, check the configured database URL, Goose history and schema before retrying.
For an older installation, locate the migration chain that covers its recorded version through
the baseline. Preserve backups and follow that chain's writer cutovers, including the
[historical audit rewrite](https://github.com/agentydragon/ducktape/blob/6870a835469a7706b9d7f01ed143df3f7d1494fc/agentplane/postgres/migrate/README.md#sampler-and-history-audit-rewrite)
with writers stopped where applicable. Never clear the ledger
or mark a migration applied to bypass the check. An older binary may require intermediate
versions absent on a fresh installation. Verify both migration and writer compatibility before
rollback.

### Writer cutovers under Flux

For maintenance that requires a temporary writer hold, Flux can restore the Deployment's declared
settings. Annotate the owning Kustomization with `kustomize.toolkit.fluxcd.io/reconcile: disabled`
to keep its parent from overwriting the hold, then suspend that Kustomization before pausing or
scaling down the writers. Restore the writer settings, suspension state and original annotation
after maintenance. See [Flux suspension and resource reconciliation](https://fluxcd.io/flux/components/kustomize/kustomizations/#suspending-and-resuming).

## Other migration lifecycles

Runner's per-path SQLite journal applies its SQLite Goose migrations when opened, before journal
recovery; it does not use PostgreSQL advisory locks or a migration container.
