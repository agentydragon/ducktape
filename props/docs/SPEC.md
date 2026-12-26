# Props System Specification

Current user-visible contracts across agents, backend and frontend. Keep each
contract aligned with its implementation; open work belongs in component TODOs.

---

## Agent prompt and tool contracts

- Put tool argument semantics and constraints in Pydantic `Field` descriptions;
  tool purpose and return behavior belong in function docstrings. Prompts cover
  goals, workflow and constraints that schemas or source do not expose.
- Point agents to bundled source for implementation detail instead of copying
  tool signatures, schema or container paths into prompts. Keep orientation and
  constraints such as RLS, budgets and network access in the prompt.
- Agent containers expose `python3` with `props` importable. The critic E2E test
  checks imports and source inspection through `exec`.
- Database access is scoped by each agent's Postgres role and RLS. Convenience
  tools do not grant access beyond that role.

---

## Dashboard

- **Overview:** critic definitions, split/example-kind metrics, recall and TP
  count distributions, and a definition/example coverage heatmap. The split
  selector scopes the analysis charts.
- **Definition detail:** image digest, type, age, recall summary by split and
  example kind, and runs for that definition.
- **Runs:** paginated run search, run details, reported issues and grading edges,
  snapshot context, LLM requests, Loki logs, and the validation/optimize/improve
  launch modal.
- **Examples:** per-example and per-definition metrics for a snapshot/example
  kind, including resolved files for file-set examples.
- **Snapshots:** TP/FP lists, a file tree with issue-occurrence counts, file
  contents, clusters, and TP occurrence credit statistics. Stats show mean,
  minimum and maximum credit and run count; they do not include per-file recall.

## API

The OpenAPI schema and route implementations are the field-level reference.

- `GET /api/stats/overview`, `GET /api/stats/definitions/{image_digest}`,
  `GET /api/stats/examples`, `GET /api/stats/occurrences`, and
  `GET /api/stats/coverage` provide definition, example, occurrence and split
  coverage statistics.
- `GET /api/runs/active`, `GET /api/runs/jobs`, `GET /api/runs`,
  `GET /api/runs/{run_id}`, `GET /api/runs/{run_id}/llm_requests`, and
  `GET /api/runs/{run_id}/logs` serve run state and details.
- `POST /api/runs/validation`, `POST /api/runs/critic`,
  `POST /api/runs/optimize`, and `POST /api/runs/improve` launch validation jobs
  or agents.
- `/api/gt/snapshots` and `/api/gt/snapshots/{org}/{snapshot_date}` expose
  snapshots. The same snapshot path supports `/tree`, `/files` (POST batch or
  GET one file), and `/clusters`.
- `/api/definitions` and `/api/model_metadata` provide launch-modal choices.

### Authentication

Two parallel auth paths share the backend:

- **Machine clients** (agents, CI `docker login`/crane, evaluator scripts) send
  base64 Postgres credentials as a Bearer/Basic token. Identity and Row-Level
  Security derive from the Postgres role (`auth.py`).
- **Browser users** sign in via Authentik OIDC (`GET /auth/login` →
  `/auth/callback`), establishing a signed session cookie. A successful SSO login
  maps to admin access only; evaluator/agent roles stay token-based. Enabled when
  `PROPS_OIDC_ISSUER` is set — otherwise the dashboard is token-only.
- `GET /auth/me` — current SSO user (`{email}`) or 401; `GET /auth/logout` — clear session.

---

## Non-functional Requirements

- Structured logging to file and stdout
- IN_PROGRESS runs not counted in completed stats
- "X runs in progress" indicator when applicable
- Typed API client (OpenAPI generated)

## Agent Status Model

Agent status is opaque from the dashboard's perspective:

- The host owns run status; agents cannot update it.
- LLM requests are stored in `llm_requests`; container logs are shipped to Loki
  and read through `GET /api/runs/{id}/logs`.
- There is no live introspection into agent internals.

The host sets terminal status from the run lifecycle:

- Container exit -> `EXITED`, with `container_exit_code` (zero means success).
- Timeout -> `TIMED_OUT`; host cancellation -> `CANCELLED`.
- Failure to start a container -> `STARTUP_FAILED`.

---

## Open work

See [Props TODO](../TODO.md), [docs TODO](TODO.md), and component TODOs for
unfinished dashboard and ground-truth work. These are not current contracts.

## Backend Startup

The backend completes database setup, specimen and model metadata sync, registry
construction, and grader supervisor startup before it accepts HTTP requests.
Startup errors fail the ASGI lifespan. The server schedules the initial grader
reconcile after its socket is bound, so graders can call back into the backend.
