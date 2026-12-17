# Backend API Access

The props backend provides HTTP REST APIs for agent orchestration. Critic-dev agents can call these endpoints directly.

## Connection

Agent containers receive `PROPS_BACKEND_URL` and per-run PostgreSQL credentials.

```python
import os
import httpx

backend_url = os.environ["PROPS_BACKEND_URL"]
auth = (os.environ["PGUSER"], os.environ["PGPASSWORD"])
```

Wait for `/readyz` before submitting runs. [Backend startup](../backend/app.py)
syncs model metadata, sets up the registry and starts any configured migrations,
specimen sync and grader supervisor.

## Running a Critic

For a manual run with PostgreSQL credentials, see [Run and grade one Props critic](evaluation.md).
`POST /api/runs/critic` accepts [`RunCriticRequest`](../core/eval_api_models.py) and
returns `StartCriticResponse.critic_run_id` while the critic runs asynchronously.
Use a registry tag such as `latest` or pin `definition_id` to an `image_digest` from
`GET /api/definitions?agent_type=critic`. The registry resolves tags. A definition's
`display_name` alone does not identify an image.

In the [critic-dev loop](../agents/critic_dev/loop.py), pass that ID from
`start_critic` to `wait_until_critic_completed`. After a successful exit, call
`wait_until_graded`. The [grading helper](../agents/critic_dev/grading.py) checks
that the critic is a finished child of the caller and polls `grading_pending`
directly in PostgreSQL.

## OpenAPI Schema

The full API schema is available at `/openapi.json`. Use this for detailed request/response formats:

```python
# Fetch schema
schema = httpx.get(f"{backend_url}/openapi.json").json()
```

## Available Endpoints

| Endpoint              | Method | Description                                                        |
| --------------------- | ------ | ------------------------------------------------------------------ |
| `/api/definitions`    | GET    | List registered agent image digests; filter with `agent_type`      |
| `/api/runs/critic`    | POST   | Run critic on an example                                           |
| `/api/runs/{id}`      | GET    | Status, exit code, costs and type-specific details                 | \n  | `/api/runs/{id}/llm_requests` | GET | A run's LLM transcript (request/response rows); RLS-scoped |
| `/api/runs/{id}/logs` | GET    | A run's container logs (from Loki); RLS-scoped to your descendants |

The LLM proxy (`/v1/responses`, `/v1/chat/completions`, and `/v1/messages`) is a
**separate service** (`props-llm-proxy`), reached via `OPENAI_BASE_URL`, not this
backend. The registry proxy (`/v2/*`) is also a **separate service**, reached via
`PROPS_REGISTRY_URL`, not this backend.
Read a launched agent's
**transcript** from `llm_requests` (DB, also exposed above) and its **container
logs** via `/api/runs/{id}/logs` — agents cannot query Loki directly.

`model_metadata.api_shape` is the compatibility gate for the proxy route:
`responses` models must call `/v1/responses`, `chat_completions` models must call
`/v1/chat/completions`, and `anthropic` models must call `/v1/messages`.
The proxy adds run, parent-run, agent-type, API-shape, and model correlation keys
under LiteLLM's `trace_metadata`. Whether these keys still reach Langfuse is unverified
([tracing](../../cluster/cdk8s/litellm/docs/langfuse_tracing.md#open-props-correlation-keys)). Responses and Anthropic requests carry this in `litellm_metadata`;
Chat Completions uses `metadata`. Caller-supplied provider metadata is preserved.

Request and response bodies are stored as raw JSON in `llm_requests` because each
shape has provider-specific extensions. The frontend keeps a raw JSON fallback
even when it has a richer renderer for a shape.

## Access Control

[Run submission](../backend/auth.py) accepts admins, evaluators and critic-dev
agents (optimize or improve). Localhost alone grants no access. Reads use the
caller's database permissions. The [registry proxy](agent_infrastructure.md#registry-proxy)
and [LLM proxy](../llm_proxy/routes.py) check access separately.
