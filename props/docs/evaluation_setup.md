# Local Props evaluation setup

Use a **fresh, isolated Docker environment** for a manual evaluation. The backend
controls the Docker daemon and synchronizes [model metadata](../db/sync/model_metadata.py)
on startup, deleting entries absent from its config. The [grader supervisor](grader.md)
can start a grader for every synced snapshot. Confirm the upstream, data sharing and
spending authorization for critics and graders before starting.

[Base Compose](../compose.yaml) provides PostgreSQL, an upstream OCI registry, the
backend and the LLM proxy. It lacks the [registry proxy](agent_infrastructure.md#registry-proxy).
This example keeps `localhost:8000` for the agent `:push` targets and moves the
host dashboard/API to `8001`. Keep the internal backend port at `8000`.

## Configure

From `props/` with direnv loaded, create a private working directory for this run.

```bash
umask 077
root="${TMPDIR:-/tmp}/agents/$(date +%Y_%m_%d)"
mkdir -p "$root"
work=$(mktemp -d "$root/props-evaluation.XXXXXX")
export PROPS_EVAL_CONFIG="$work/config.toml"
export PROPS_BACKEND_URL=http://127.0.0.1:8001
export COMPOSE_FILE="$PWD/compose.yaml:$work/evaluation.yaml"
cp config.toml "$PROPS_EVAL_CONFIG"
```

Edit the copy. Set `grader_model` to a configured model and set `auto_migrate = true`
and `auto_sync_specimens = true` at the top level for a new database. The backend image
bundles `specimen_data.yaml` and `specimen_code.tar` under `/specimens`. A source checkout
alone lacks these artifacts. To load just one bundle, leave auto-sync off and use
[`db sync-specimen`](../cli/cmd_db.py) after migration. Preserve the Compose service
addresses in `backend_url`, `llm_proxy_url` and `[agent_env]`.

Append the [OpenAI](openai_evaluation/evaluation.md) or
[local LLM](local_llm_evaluation/evaluation.md) upstream and model sections.
Set the upstream's `api_key_env` to `PROPS_EVAL_KEY` and supply that variable privately
to Compose. Only the LLM proxy needs the provider credential.

Save this override as `$work/evaluation.yaml`. It requires Compose support for
`!override`. The [two registry addresses](../core/oci_utils.py) let the backend
resolve tags via service DNS while Docker pulls via the host port.

```yaml
services:
  postgres:
    ports: !override ["127.0.0.1:5433:5432"]
  registry:
    ports: !override ["127.0.0.1:5000:5000"]
  registry-proxy:
    image: props-registry-proxy:latest
    networks: [props-internal, props-agents]
    ports: ["127.0.0.1:8000:8000"]
    environment:
      PGHOST: props-postgres
      PGPORT: "5432"
      PGUSER: postgres
      PGPASSWORD: ${PGPASSWORD:?}
      PGDATABASE: eval_results
      PROPS_REGISTRY_UPSTREAM_URL: http://props-registry:5000
    depends_on:
      postgres: { condition: service_healthy }
      registry: { condition: service_started }
  backend:
    ports: !override ["127.0.0.1:8001:8000"]
    volumes: ["${PROPS_EVAL_CONFIG:?}:/etc/props/config.toml:ro"]
    environment:
      PROPS_REGISTRY_HOST: registry-proxy
      PROPS_REGISTRY_PORT: "8000"
      PROPS_REGISTRY_PULL_HOST: localhost
      PROPS_REGISTRY_PULL_PORT: "8000"
  llm-proxy:
    volumes: ["${PROPS_EVAL_CONFIG:?}:/etc/props/config.toml:ro"]
    environment:
      PROPS_EVAL_KEY: ${PROPS_EVAL_KEY:?}
```

## Start and publish

Keep the same shell and working directory. Use `config --quiet` to avoid printing
expanded credentials. Wait for readiness before pushing. Registry pushes record
definitions and moving the grader tag can restart graders.

```bash
set -euo pipefail
docker compose config --quiet
for service in backend llm_proxy registry_proxy; do
  bb run "//props/$service:load"
done
docker compose up -d --wait
curl -fsS "$PROPS_BACKEND_URL/readyz"
curl -fsS http://127.0.0.1:8000/readyz
(
  export DOCKER_CONFIG="$work/docker"
  mkdir -m 700 "$DOCKER_CONFIG"
  printf '%s' "$PGPASSWORD" | docker login localhost:8000 -u "$PGUSER" --password-stdin
  trap 'docker logout localhost:8000' EXIT
  for agent in critic grader; do
    bb run "//props/agents/$agent:push"
  done
)
```

For critic development also push `critic_dev/improve` and `critic_dev/optimize`
before logout. Check `docker compose logs backend registry-proxy llm-proxy` for
startup, image resolution and upstream errors. Keep logs private.
[Run and grade one critic](evaluation.md), then [export results](evaluation_results.md#export)
before teardown. `docker compose stop` stops services and retains their volumes.
