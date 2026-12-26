---
name: test_props
description: Run a live Props critic and check grading in an isolated evaluation stack. Use bbr test //props/... for automated tests.
allowed-tools: Bash, Read, Grep, Glob, Edit, Write, WebFetch, Task
---

# Test Props live

## Setup

1. Check the target database and Docker context. Use [local evaluation setup](../../../props/docs/evaluation_setup.md)
   for a fresh stack. For an existing stack, confirm the backend, registry proxy,
   LLM proxy, model routes and synced specimens before submitting. Avoid restarting
   a shared backend with a partial model list. Never run `db recreate` without
   explicit agreement. It destroys stored rollouts.
2. Confirm which specimen content can go to the selected provider and the authorized
   spend for critics and graders. See the [OpenAI](../../../props/docs/openai_evaluation/evaluation.md)
   and [local LLM](../../../props/docs/local_llm_evaluation/evaluation.md) configurations.
3. Keep credentials out of transcripts. Use the stack's `PG*` environment and
   `PROPS_BACKEND_URL`. Check `/readyz`. For missing images, verify the push reached
   the [registry proxy](../../../props/docs/agent_infrastructure.md#images-and-registry-access)
   and inspect backend and proxy logs.

## Running Critics

Follow [Run and grade one Props critic](../../../props/docs/evaluation.md).
Record the returned `critic_run_id`, check the critic exit code and wait for
that run's missing edge count to reach zero. Report the model, image digest,
scope, issue count and recall with its denominator.

## Transfer results

Follow [export and import](../../../props/docs/evaluation_results.md).
Keep transcripts and archives private, outside the checkout. The checked-in
archives require a historical schema.

## Older Podman sandbox

[`start_infra.sh`](start_infra.sh) and [its Compose file](compose.yaml) cover
only PostgreSQL (`5433`) and the upstream registry (`5050`). They use the same
project and container names as the main stack. Do not run them alongside it.
The script reads or creates `props/.devenv/state/pg_password`, distinct from the
direnv password. It generated hex to avoid older connection-string escaping bugs.

The older gVisor environment reported kernel `4.4.0`. When reproducing there,
check the hook-provided `DOCKER_HOST`, `PROPS_DOCKER_NETWORK=host` and Podman's
`run.oci.keep_original_groups=1` annotation. For HTTP pull errors, check the
exact loopback authority in `~/.cache/claude-hooks/podman/registries.conf`.
The [Podman](config.podman.toml) and [Ollama](config.ollama.toml) samples predate
the separate proxies. Supply agent-reachable service addresses and model routes
from the setup guide before using them.
