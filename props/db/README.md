# Properties Evaluation Database

PostgreSQL-based storage for properties evaluation results.

## Database Separation: Production vs Test

Tests never touch production data: they run against their own databases.

### Persistent Database: `eval_results`

- Stores persistent evaluation results. The name alone does not mean the database is disposable.
- Connection uses standard `PG*` environment variables (set by `props/.envrc`). Check `PGDATABASE` before database commands.

### Test Databases: `props_test_<test id>`

- **Purpose**: Integration tests only
- **FREELY DROP/RECREATE**: Each test gets its own database inside a session-scoped Testcontainers PostgreSQL container (`props/testing/fixtures/db.py`)
- **Connection**: Provided by the fixtures, not environment variables

## Schema and specimen setup

The `examples` materialized view derives whole-snapshot and file-set training examples from
synced issues and their `critic_scopes_expected_to_recall`. `sync-specimen` invokes
[`refresh_examples_matview`](sync/sync.py).
[`examples.py`](examples.py) loads examples by split, and
[`examples_and_scopes.py`](../agents/critic_dev/recipes/examples_and_scopes.py) exposes them to
critic-dev agents.

Backend startup applies pending Alembic migrations only when `auto_migrate = true`;
the checked-in local `config.toml` leaves this off. The deployed config enables it.
See [local evaluation setup](../docs/evaluation_setup.md) for a fresh isolated stack
and [migration notes](migrations/README) for compatibility constraints.

`props db recreate` drops every table, view, policy and function before migrating.
Use it only for an explicitly disposable database after checking `PGDATABASE`; never
use `--yes` against persistent evaluation data. Do not use database recreation as a
substitute for an ordinary schema upgrade.

To load or update one specimen without dropping tables, use
`props db sync-specimen --code-tar <specimen_code.tar> --data-yaml <specimen_data.yaml>`.

## Run startup status

`startup_failed` means the host could not start a container and hand it to a run
collector. Cancellation remains `cancelled`; a container that exits is `exited`
with its exit code. The status is stored in `agent_run_status_enum` and returned
through the run API, including status filters and aggregate counts.

## Database Users

### postgres (admin)

- **Full access**: Create/drop tables, write data, read all data
- **Purpose**: Migrations, data loading, test setup
- **Bypasses RLS**: Can see all splits (train/valid/test)
- **Connection**: Via PGUSER/PGPASSWORD environment variables

### Agent Roles (persistent)

- **Username pattern**: `agent_{agent_run_id}` (unified for all agent types)
- **Role membership**: Inherit from `agent_base` role
- **Permissions**: SELECT on reference tables, INSERT/UPDATE/DELETE on agent-specific tables
- **RLS-restricted**: Access filtered by `current_agent_run_id()` and `current_agent_type()`
- **Purpose**: Enforce data isolation (e.g., TRAIN-only for critic-dev agents, own-run for critics)
- **Lifecycle**: Created on first use, never deleted (allows reconnection)
- **Passwords**: Deterministic (HMAC-SHA256 of salt + agent_run_id)
- **Implementation**: See `ensure_agent_role()` in `orchestration/agent_credentials.py`

Type-specific access is controlled entirely by RLS policies based on `agent_runs.type_config`,
not by different roles or username patterns.

## Running Tests

Tests use fixtures that **only affect their own per-test databases**. Production data is never touched.
