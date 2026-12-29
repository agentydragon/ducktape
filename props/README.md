# Props Ecosystem

Evaluation system for LLM code critics: critic agents report issues in frozen code
**specimens**, grader agents match the reports against human-labeled canonical issues
(recall/precision), and agents are ranked by fitness. Details: <docs/training_strategy.md>.

## Layout

- `core/`: agent types (`TypeConfig` union), eval API models, data models
- `cli/`: `props` CLI (`db` subcommands)
- `db/`: ORM models, Alembic migrations, specimen sync
- `orchestration/`: container lifecycle, image pull, per-agent Postgres roles
- `backend/`: FastAPI server — auth (Postgres creds → RLS), stats, runs, ground truth
- `llm_proxy/`, `registry_proxy/`: LLM and OCI registry proxies, separate services from the backend
- `frontend/`: React + Mantine dashboard
- `agents/`: in-container code — `critic/`, `grader/`, `critic_dev/{improve,optimize}`
- `specimens/`: frozen code snapshots with labeled issues
- `standards/`: property definitions (issue taxonomies)
- `testing/`: shared test fixtures

## More docs

- [Run and grade one critic](docs/evaluation.md) and [transfer results](docs/evaluation_results.md)
- <docs/agent_infrastructure.md>: Kubernetes agent runtime, agent images, registry proxy ACLs
- <docs/budget_enforcement.md>: how the LLM proxy enforces `budget_usd`; child budgets, overspend
- <docs/agent_credential_passthrough.md>: backend DB connections that use agent credentials, so RLS filters results
- <docs/grader.md>: snapshot grader reconciliation loop (drift, notifications, context)

## Container E2E image reuse

Tests using `e2e_stack` use the image profiles in
[`testing/exec_properties.bzl`](testing/exec_properties.bzl). A normal RBE test
seeds PostgreSQL, registry and Ryuk images; later compatible actions can reuse
them on the same executor. PostgreSQL, the registry, application servers and test
databases still follow their normal fixture setup and cleanup. Registry pushes
still go through the authenticated proxy.

No separate warmup job is required. To exercise preparation and reuse without a
test-result cache hit, run:

```bash
bbr test //props/agents/critic:test_e2e --nocache_test_results
bbr test //props/agents/critic:test_e2e --nocache_test_results
bbr test //props/agents/grader:test_e2e --nocache_test_results
```

Check BuildBuddy's execution metadata for actual snapshot reuse; another host or
VM configuration may still be cold. Infrastructure image repins change the key
automatically. Bump its recipe version when changing incompatible preparation;
application image changes use the existing digest checks. Keep
`remote-snapshot-save-policy` unset and leave remote snapshot eligibility at the
platform default. Cold execution remains supported by the same fixtures.

Optimize E2E additionally opts into a registry blob cache through its RBE
properties. The fixture leases a volume identified by the registry image and
storage recipe, clears manifests and unfinished uploads, then starts a fresh
registry. Release stops the registry and clears that metadata again. Blobs and
repository layer links survive; authenticated pushes still publish manifests
and record image definitions for each fresh test database.

The nonblocking `filelock` lease uses the same persistent lock path across runs.
On contention the fixture starts a fresh registry without the cache volume.
Storage still attached to another container is refused, even when registry
shutdown fails.

The volume must use one filesystem: registry uploads commit by renaming into
the blob store. `REGISTRY_CACHE_RECIPE` in `testing/exec_properties.bzl` feeds
both the BuildBuddy family and generated runtime configuration. Bump its version
for incompatible storage/reset changes; infrastructure repins and budget changes
invalidate both automatically. Application image changes remain action inputs.

At attach and release, the stopped registry's cache is cleared completely if its
allocated storage exceeds 2 GiB after metadata cleanup. It then repopulates from
current action inputs. This bounds retention at those boundaries, not peak test
disk use or total VM storage. Per-test HTTP cleanup deletes tagged manifests;
offline cleanup also removes untagged manifests and interrupted uploads. Registry
garbage collection would remove the unreferenced blobs we want to retain.
Local fixtures keep retention off unless `PROPS_E2E_REGISTRY_BLOB_CACHE=1` is
explicitly set. No BuildBuddy API or warm cache is needed for correctness.

## Setup

For a live evaluation, follow [local evaluation setup](docs/evaluation_setup.md).
The base [Compose file](compose.yaml) has no registry proxy and [config.toml](config.toml)
has no model routes. The evaluation override supplies the proxy on `localhost:8000`
and publishes the dashboard on `localhost:8001`.

For frontend development, start the database and upstream registry in `props/` with direnv
loaded. The [development server](frontend/BUILD.bazel) uses `:5173` and backend `:8000`.

```bash
docker compose up -d postgres registry
bb run //props/frontend:dev
```

[API reference](docs/backend_api.md) · [Database commands](cli/cmd_db.py).
`psql` uses the `PG*` variables from direnv (host port `5433`). Port `5000` is for
debugging the upstream registry. Direct pushes bypass agent definition tracking.
`db recreate` drops all data and requires explicit approval.

## Specimens

`props/specimens/` (formerly a [separate repository](https://github.com/agentydragon/specimens)):
per-snapshot directories whose `BUILD.bazel` (`specimen_targets()`) sets slug, code source and
train/valid/test split, plus issue YAMLs (true and false positives). Direnv sets
`ADGN_PROPS_SPECIMENS_ROOT`. Format: <specimens/docs/authoring_guide.md>.

## Cluster deployment

`props/deploy/` is the one Kustomize package (namespace, CNPG database, secrets, RBAC, app). It
is parked: Flux registers it via `props/deploy/flux-kustomization.yaml` (`suspend: true`); to
revive, restore that declaration to the root Flux bundle with `suspend: false`.

The backend image (`//props/backend:image`) bundles backend, frontend assets and every specimen
artifact at `/specimens/{slug}/`. `config.toml` (ConfigMap) enables `auto_migrate` and
`auto_sync_specimens` on boot.

Before reviving with an existing database, check whether `llm_requests` still references
`gpt-oss-20b-128k`. The Wyrm2 Ollama route is retired. If history exists, first update
[metadata sync](db/sync/model_metadata.py) to preserve referenced pricing rows while
excluding retired models from routing and selection. Otherwise the foreign key blocks
startup when sync deletes the unconfigured model.

The registry proxy manifests are revival scaffolding only: the Forgejo registry tenant's
content and upstream credential wiring were retired and must be restored deliberately. The
`props-registry-pull` Secret derives from the CNPG `props-db-app` credentials.
