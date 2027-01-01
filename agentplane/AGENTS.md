@README.md

## Session resilience

For Session lifecycle, transport and recovery changes, account for active work, retained History
and the user's next input through ordinary rolls and brief outages. Follow the
[resilience principles](docs/principles.md#components-roll-and-fail-independently).

## Service boundaries

The integration app is a client of the backend services, never their dependency
([dependency rule](docs/service_boundaries.md)).

- Backend code must not import `agentplane.app`, call its APIs, read its private tables, or need its
  process, browser session or app-issued identity — including for v1, startup, background recovery,
  provisioning and backend-required prompt/context construction. Extract what another service needs
  into its owning service or a neutral shared package, never a temporary app-owned backend API.
  Operator approval stays with its backend authority; the app only presents it.
- Backend responsibilities still inside the app are extraction work, not precedent. Distinguish
  planned boundaries from implemented ones.
- Acceptance for an extracted backend path runs with the app unavailable. Never add a command queue,
  event authority or credential issuer as an incidental refactor.

## Settings

Service settings reject unknown keys by default. Services may opt into ignoring unknown YAML keys
to support additive settings across overlapping image versions. Keep startup validation for known
fields, required values, types, and supported modes. Keep the rendered settings model strict so
manifest generation still catches typos.

Roll out support for a setting before relying on it. An older permissive reader can ignore a new
key, but cannot implement the behavior it enables. Keep existing settings files compatible with
strict binaries that can still restart; use a separate ConfigMap when necessary. Remove a setting
from the manifests before removing the field from strict readers.

Make operational limits such as timeouts, queue capacities and maximum buffer sizes required
fields in service configuration. Set their values in the deployment and test fixtures, validate
their ranges at startup, and pass them to the component that enforces them.

Don't hardcode magic behavior either. Anything that decides what is or is not passed, such as which
environment variables a process receives, is configured like the limits above. Never build in skips,
such as filters on tokens in variable names.

New or migrated deployment settings use a typed `Settings` model; `yaml_config` and `SettingsFile`
render static settings as a required, read-only YAML file. The config-file path is the only bootstrap
environment variable, with no generic per-setting environment or CLI override layer. A service may
declare narrow runtime Secret inputs separately when its contract needs them; keep rotating credential
material in its existing projected or Secret files. Startup validates the completed settings after the
file and those explicit runtime inputs are combined. SDK and infrastructure environment such as OTEL
and Downward API values are outside service-owned settings. This is the target for new and migrated
contracts; existing services retain their current sources until migrated.

When Python deployment and Go startup need the same settings contract, define it once in a Protobuf
schema and generate both bindings. Render the message with `yaml_config`; Go reads and validates the
YAML file with `protosettings.Load`. Shared Protovalidate rules run during rendering and startup.
Readers may log and discard unknown fields for additive rollout, while still rejecting invalid known
fields. Migrate services individually as their configuration contracts change.

## Database migrations

In services using [sqlc](../devinfra/go/sqlc.md), put application queries in named statements in the sqlcdb package's SQL files.

PostgreSQL services embed Goose migrations in their serving binary and run the shared
`postgres/migrate.Run` lifecycle during normal startup, before workers or request handling.
Use a stable per-database Goose history table and advisory lock. Use versioned SQL or registered
Go migrations; no unversioned startup converters, separate migrator images or migration init
containers. `--migrate-only` in the same binary is available for fixtures and explicit maintenance.
Deploy with rolling updates and a startup probe covering initialization; schema changes must
support overlapping old/new writers or have an explicitly reviewed writer cutover.
See the [migration contract](postgres/migrate/README.md) for timeouts, baseline adoption and
the Runner's SQLite journal.

A data change whose run time grows with a table's row count is a
[background migration](postgres/background/README.md), never a startup one. Startup migrations
change schema and small tables only. Changing every row of a table over about 1 GiB takes two
releases: expand and enqueue, then `RequireFinished` and contract.

### Rollout order

Services deploy independently and in any order, and one can stay blocked while the others move on.

- Work that needs a migrated schema, such as table grants, runs in the service that owns the
  migration, not in a separate Job. CNPG creates database roles; the owning service grants access to
  its tables.
- Nothing in a Flux Kustomization may wait for something that only a Kustomization depending on it
  creates. `agentplane-staging-delivery` deploys `sessions` and waits for `agentplane-staging` to be
  healthy, so a Job in `agentplane-staging` that waits for a new `sessions` table deadlocks both.
- To rename or replace an RPC the frontend calls, use separate PRs, each merged once the previous one
  is live: serve the old and new names from the backend; switch the frontend; remove the old name.
  For a pure rename, consider keeping the RPC name or batching several renames into one such sequence.

### Persisted data

Prefer typed columns for fields SQL uses. When storing a protobuf message, use binary protobuf
(`bytea` in PostgreSQL). ProtoJSON makes field names part of the storage schema: renaming a field
can break reads even if its number stays the same. Reserve retired numbers and names. Compare
messages with `proto.Equal`, not byte equality. Apply the same rule to checkpoints and browser
caches. Keep JSON conversion at JSON interfaces and in versioned migrations of old data.

### PostgreSQL payloads

Do not add or reintroduce `jsonb` columns in Agentplane. Use PostgreSQL `json` for opaque JSON
from agents, tools, providers, or callers. Store arbitrary bytes in `bytea`. Keep fields that
SQL must join, filter, order, or constrain in typed columns; derive them separately from the
retained payload.

PostgreSQL `jsonb` rejects `\u0000` and lone surrogate escapes. In staging, a tool printed
bytes that included NUL; the sampler failed to save the tool result after the command ran.
The turn failed with unresolved work, and the next owner had to abandon it without replay.
The fix required compatibility writes, backfills, and multiple rollout stages.
See the [sampler rollout notes](sampler/docs/effect_json_rollout.md). Test escaped NUL and lone
surrogates through storage and readback when changing an opaque JSON boundary. Serializing the
payload or switching to a PostgreSQL text column does not make literal NUL safe.

## gRPC services

Servicers, clients, auth, errors and server wiring follow [one pattern](docs/grpc_services.md).
Service-to-service RPC uses native gRPC; browser HTTP and direct-client facades follow the
[HTTP/gRPC boundary policy](docs/service_boundaries.md#http-and-grpc-boundaries).
Design calls on behalf of an Identity against the approved
[delegated authorization contract](docs/delegated_authorization.md); keep actor and effective caller
separate and reuse shared machinery instead of inventing forwarded-identity headers.

Where a proto is exposed to agents, say what agents need in its annotations: the method's `action`
description and each field's `agent_field_description`. Keep `//` comments for what would confuse agents
there, internal behavior and TODOs, never repeating an annotation. Declare limits and other bounds only as
protovalidate rules, and have the server check requests against those rules instead of restating the bound in
code. A rule the Action's JSON schema carries is not restated in a description or a comment.

## Identities

Read Identities through PolicyService: `policy/client/identitycache` for name lookups, `GetIdentity` or
`WatchIdentities` otherwise; write through `CreateIdentity`/`DeleteIdentity`. Identity records live in the
Policy Controller's PostgreSQL store. Do not add Kubernetes Identity types, readers, informers, GETs or
`identities` RBAC. Preserve PolicyService's UID fencing, claim checks, and deletion behavior.

## Tests

Pick the tier per [test tiers](docs/test_tiers.md). Never make a test sit out a production timer; cause the expiry
or make the duration a setting ([timers and leases](docs/test_tiers.md#timers-and-leases)). Before writing a new
fake, fixture or launcher, check the [shared helper index](testing/README.md) and extend it; shared helpers go in
`agentplane/testing/` or the owning service's `testing/`.

Keep real k3s cases in [separate Bazel targets](docs/test_tiers.md#k3s-targets).

## System overview diagram

A PR that adds, removes, splits or renames a service or Deployment, or changes traffic between them
(caller/callee, protocol, an edge going live), updates the [system overview and focused diagrams](docs/system_overview.md#system-overview)
in the same PR. Draw boundaries and traffic, not a
deployment or replica snapshot; dash runner-initiated platform routes.

## Deployed state is disposable

Agentplane has only a staging tier, so its deployed state is disposable (agentplane
only; another component's is not unless its own `AGENTS.md` says so). A schema, CRD or wire change
need not keep existing rows, custom resources or messages readable: change the shape and
delete/recreate whatever no longer parses. No migration, tolerant reader or compatibility field to
carry old data, and no staged rollout to avoid a disagreement window. **Exception:** RPCs the frontend
calls follow [rollout order](#rollout-order). **Exception:** to keep the rows
of a table over about 1 GiB through a shape change, follow the background migration
[release sequence](postgres/background/README.md#release-sequence); its first release reads both
shapes. The schema change itself is still a new migration; the migrate step fails the rollout when
schema and models differ. Root
`AGENTS.md` § Changes (user-authored data) and `STYLE.md` § General (roll-safety) still bind.

Check the actual stored data and live readers and writers, including Environments. Past the
[compatibility cut](README.md#compatibility), once no legacy data remains, delete the old format's readers,
writers, compatibility fields and obsolete columns. Use a new migration for schema changes. Do not retain
compatibility for hypothetical deployments or rollback images. If the inventory is unclear, ask before
discarding data.

## Preserve staging data during service extractions

Exception to the above: when state ownership moves between services, preserve data by default —
inventory state, retain identities/history and runner storage where feasible, and validate
backup/restore and the cutover before changing staging. Never drop/recreate staging databases,
Environments, volumes or session state as a shortcut; unavoidable loss needs the exact loss stated and
operator approval first. Procedure: [staging data preservation](docs/staging_data_preservation.md).

## Changes that can break staging

Staging runs the operator's agents. A change that can take it down (a CRD, policy, egress, RBAC or wire cutover, a
Pod or VM setup change, a database change) merges once the [system tests](system_tests/README.md) that exercise it pass,
and its PR states the rollback: what to revert, and what to check once Flux applies it. Agentplane's Flux, Cilium,
CNPG, External Secrets, cert-manager, Gateway API and Kyverno objects have no system test, so staging is the first
cluster they reach; the PR says so.

## Task DAG maintenance

Before editing `plans/task_dag.md` or `plans/task_freezer.md`, read
[task DAG maintenance](docs/task_dag_maintenance.md). Temporary rollout holds, migration sequencing
and task-specific exceptions go there or in component plans, never in this file.
