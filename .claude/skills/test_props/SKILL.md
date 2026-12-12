---
name: test_props
description: Manual live props deployment testing — sets up Podman infrastructure (postgres, registry, backend) and runs real agent containers. NOT for standard Bazel tests (use `bazel test //props/...` for those).
allowed-tools: Bash, Read, Grep, Glob, Edit, Write, WebFetch, Task
---

# Test Props Live Deployment

Knowledge base for manually running the props critic and grader evaluation stack.
Covers infrastructure setup, database lifecycle, agent image push, running critics,
grading, and exporting results.

**Not for standard tests** — use `bazel test //props/...` for unit, integration, and
e2e Bazel tests. This skill is for manual live deployment and evaluation runs.

For evaluation workflow background:

- @props/docs/openai_evaluation/evaluation.md
- @props/docs/local_llm_evaluation/evaluation.md

## Environment Detection

Detect gVisor (Claude Code on the Web) by kernel version:

```bash
if [[ "$(uname -r)" == "4.4.0" ]]; then
  IS_GVISOR=true
else
  IS_GVISOR=false
fi
```

gVisor requires:

- `PROPS_DOCKER_NETWORK=host` (agent containers must use host networking)
- `--annotation run.oci.keep_original_groups=1` on all podman containers
- Verify `$DOCKER_HOST` is set (the session hook sets this)

## Infrastructure Setup

Start Postgres (port 5433) and the OCI registry (port 5050):

```bash
bash .claude/skills/test_props/start_infra.sh
```

Set PG environment variables for subsequent commands:

```bash
export PGHOST=127.0.0.1
export PGPORT=5433
export PGUSER=postgres
export PGPASSWORD=$(cat props/.devenv/state/pg_password)
export PGDATABASE=eval_results
```

## Database Lifecycle

### Fresh schema

`db recreate` drops all schema objects (tables, views, functions, policies), then
runs Alembic migrations to recreate the schema from scratch and syncs model
metadata. **Does not sync specimens.**

```bash
PGHOST=127.0.0.1 PGPORT=5433 PGUSER=postgres \
PGPASSWORD=$(cat props/.devenv/state/pg_password) \
PGDATABASE=eval_results \
bazel run //props/cli:cli -- db recreate --yes
```

### Migrations and specimen sync via backend lifespan

When `auto_migrate = true` is set in the config file, the backend runs
`alembic upgrade head` on startup (idempotent — only applies pending migrations).

When `auto_sync_specimens = true` is set, the backend scans `/specimens` and syncs
all specimens on startup. Before starting the backend, symlink the repo's specimens
directory:

```bash
ln -sf "$(git rev-parse --show-toplevel)/props/specimens" /specimens
```

The `config.ollama.toml` in this skill directory enables both flags.

### Importing an existing dump

Follow [Import](../../../props/docs/evaluation_results.md#import) in a fresh, isolated
database with matching metadata and specimens. The two checked-in archives require
a [historical schema](../../../props/docs/evaluation_results.md#historical-archives).

## Backend Startup

### With remote Ollama (gpt-oss:20b)

Retrieve the Ollama API key from k8s:

```bash
export OLLAMA_API_KEY=$(kubectl get secret ollama-api-key -n claude-sandbox \
  -o jsonpath='{.data.api-key}' | base64 -d)
```

Symlink specimens and build:

```bash
ln -sf "$(git rev-parse --show-toplevel)/props/specimens" /specimens
bazel build //props/backend:backend_bin
```

Start in background:

```bash
PROPS_CONFIG_FILE=.claude/skills/test_props/config.ollama.toml \
PGHOST=127.0.0.1 PGPORT=5433 PGUSER=postgres \
PGPASSWORD=$(cat props/.devenv/state/pg_password) \
PGDATABASE=eval_results \
PROPS_REGISTRY_UPSTREAM_URL=http://127.0.0.1:5050 \
PROPS_DOCKER_NETWORK=host \
DOCKER_HOST=$DOCKER_HOST \
OLLAMA_API_KEY=$OLLAMA_API_KEY \
bazel-bin/props/backend/backend_bin serve > /tmp/backend.log 2>&1 &
```

The backend logs the admin token on startup:

```bash
grep "Admin token" /tmp/backend.log
```

Check health: `curl -s http://127.0.0.1:8000/health`

### With OpenAI

Use `config.podman.toml` and set `OPENAI_API_KEY` + `OPENAI_BASE_URL`:

```bash
PROPS_CONFIG_FILE=.claude/skills/test_props/config.podman.toml \
OPENAI_API_KEY=$OPENAI_API_KEY \
OPENAI_BASE_URL=https://api.openai.com/v1 \
PGHOST=127.0.0.1 PGPORT=5433 PGUSER=postgres \
PGPASSWORD=$(cat props/.devenv/state/pg_password) \
PGDATABASE=eval_results \
PROPS_REGISTRY_UPSTREAM_URL=http://127.0.0.1:5050 \
PROPS_DOCKER_NETWORK=host \
DOCKER_HOST=$DOCKER_HOST \
bazel-bin/props/backend/backend_bin serve > /tmp/backend.log 2>&1 &
```

## Push Agent Images

Push images to the **registry proxy** (port 8000), not the upstream registry
(port 5050). The proxy records agent definitions; the grader supervisor
listens for grader tag changes.

Set up Docker auth for the registry proxy:

```bash
PG_PASSWORD=$(cat props/.devenv/state/pg_password)
AUTH_B64=$(echo -n "postgres:$PG_PASSWORD" | base64)
mkdir -p ~/.docker
cat > ~/.docker/config.json <<EOF
{
  "auths": {
    "localhost:8000": { "auth": "$AUTH_B64" }
  }
}
EOF
```

Push both agent types:

```bash
bazel run //props/agents/critic:push
bazel run //props/agents/grader:push
```

These push to `localhost:8000/<type>:latest`. The grader supervisor starts grader
containers automatically when the grader image is pushed.

## Running Critics

Follow [Run and grade one Props critic](../../../props/docs/evaluation.md).
Record the returned `critic_run_id`, check the critic exit code and wait for
that run's missing edge count to reach zero. Report the model, image digest,
scope, issue count and recall with its denominator.

## Exporting Results

Use the [shared export procedure](../../../props/docs/evaluation_results.md#export).
Keep transcripts and the resulting archive outside the checkout.

## Troubleshooting

### Image resolution errors

Add insecure registry entries to `~/.cache/claude-hooks/podman/registries.conf`:

```toml
[[registry]]
prefix = "127.0.0.1:5050"
location = "127.0.0.1:5050"
insecure = true

[[registry]]
prefix = "127.0.0.1:8000"
location = "127.0.0.1:8000"
insecure = true
```

### Password issues

Use hex-only passwords in `props/.devenv/state/pg_password` (no `/`, `+`, `=`
characters that break asyncpg DSN parsing).

### Ollama API key

Retrieve fresh from k8s if the current key doesn't work:

```bash
kubectl get secret ollama-api-key -n claude-sandbox \
  -o jsonpath='{.data.api-key}' | base64 -d
```

## Key Architecture Points

- **Registry proxy**: Integrated into the backend. Push images to port 8000
  (backend), which proxies to port 5050 (upstream registry) and records agent
  definitions.
- **Grader supervisor**: Listens for `grader_definition_changed` pg_notify.
  When a grader tag is pushed, all grader containers are (re)started.
- **Agent containers**: Run with host networking, per-agent PostgreSQL roles,
  and RLS-scoped database access.
- **Model config**: `config.ollama.toml` (this skill directory) configures
  `gpt-oss:20b` via the remote LiteLLM cluster at `litellm.allegedly.works`.
  The cluster serves the model with 131072-token context (`OLLAMA_NUM_CTX=131072`).
