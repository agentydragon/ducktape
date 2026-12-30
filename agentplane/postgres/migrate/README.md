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

Each service owns embedded migration files at the top of `<component>/migrations/`, a stable Goose
history table and a stable advisory lock key, declared as a `Schema` whose `Up` builds Goose's `Provider` with its PostgreSQL session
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
  migrations are immutable, except for a squash past the [compatibility cut](../../README.md#compatibility). No unversioned
  startup data converters or recurring validation of a retired migration framework.
- A squash must preserve deployed Goose history, schema object identities and data. Test fresh
  creation and startup at the deployed version. A baseline at an already applied version is
  skipped. If the baseline also upgrades an older version, check that predecessor explicitly
  before changing it. Reject unknown or partial predecessors with an actionable error. Keep the
  check in the migration. `CREATE TABLE IF NOT EXISTS` does not validate a table's shape.
- A startup migration's run time must not grow with the row count of a table that grows, such as
  journals, Thread projections and receipts. Row loops, `VALIDATE CONSTRAINT` and rewrites of such
  tables are [background migrations](../background/README.md).
- Use transactional changes where possible. Completed transforms are skipped by Goose history on
  later startups.
- Reverting a service binary does not imply downgrading its database. Use a compatible older
  binary or an explicitly reviewed forward repair/restore procedure; do not claim a comment-only
  `Down` block reverses retained state.

### PostgreSQL baselines

For older installations, first apply the [previous migration chains](https://github.com/agentydragon/ducktape/tree/fbc1585eddd42eaf2d14a9fdd8cd5b6fa6818a09/agentplane)
through these versions. Check the service's writer cutovers before upgrading.

A service squashed again since then needs its later chain next:

- environments: [47 through 55](https://github.com/agentydragon/ducktape/tree/dd00ab0bf6/agentplane/controlplane/environments/migrations)

| Service            | Bootstrap SQL                                                             | Goose history                             |
| ------------------ | ------------------------------------------------------------------------- | ----------------------------------------- |
| action_service     | [39](../../action_service/migrations/00039_baseline.sql)                  | `action_service_goose_version`            |
| app                | [19](../../app/migrations/00019_baseline.sql)                             | `agentplane_app_goose_version`            |
| egress             | [5](../../egress/migrations/00005_baseline.sql)                           | `egress_goose_version`                    |
| environments       | [55](../../controlplane/environments/migrations/00055_baseline.sql)       | `environments_goose_version`              |
| github_observer    | [63](../../github_observer/migrations/00063_baseline.sql)                 | `notification_service_goose_version`      |
| history_service    | [53](../../history_service/migrations/00053_baseline.sql)                 | `history_service_goose_version`           |
| mcp_edge           | [10](../../mcp_edge/migrations/00010_baseline.sql)                        | `mcp_edge_goose_version`                  |
| policy_controller  | [47](../../policy/migrations/00047_baseline.sql)                          | `policy_controller_goose_version`         |
| sampler            | [85](../../sampler/migrations/00085_baseline.sql)                         | `central_sampler_goose_version`           |
| session_dispatcher | [77](../../controlplane/session_dispatcher/migrations/00077_baseline.sql) | `runner_gateway_dispatcher_goose_version` |
| thread_service     | [3](../../thread_service/migrations/00003_baseline.sql)                   | `thread_service_goose_version`            |

Each baseline keeps the service's advisory lock and uses the version already deployed at
the squash. On an empty database Goose creates the schema and records that version. When
the version is already applied, Goose skips the bootstrap and leaves the earlier ledger,
schema and evidence intact. Later migrations still run.

No bootstrap upgrades an older populated database. If startup reports that it expected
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
