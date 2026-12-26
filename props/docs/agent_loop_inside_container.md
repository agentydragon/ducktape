# Agent loop inside containers

Critic and critic-dev agents run in OCI containers. The host prepares the run,
starts the container or Pod, and records its final status; the agent writes its
own results through its Postgres role. Entry points are in
[`props/agents/`](../agents/) and host lifecycle code is in
[`agent_registry.py`](../orchestration/agent_registry.py).

## Run lifecycle

- Agent code cannot update `agent_runs.status`. The host records `EXITED` with
  the container exit code, `TIMED_OUT`, `CANCELLED`, or `STARTUP_FAILED`.
- Critic and critic-dev runs use `timeout_seconds`. Snapshot graders have no run
  timeout; the supervisor owns their Pod lifecycle ([grader](grader.md)).
- Each run is restricted to its configured model and `model_metadata.api_shape`.
  The separate LLM proxy rejects streaming and records request/response rows in
  `llm_requests` ([API](backend_api.md)).
- The agent's Postgres role enforces RLS. Parent budgets include child-run spend;
  child budgets are explicit and may overspend while requests are in flight
  ([budget enforcement](budget_enforcement.md)).
- Container logs go to Loki and are read through the backend. Agents cannot query
  Loki directly ([API](backend_api.md#available-endpoints)).

## Tools and child runs

`exec` starts subprocesses inside the agent container through
[`make_exec_tool`](../agents/af/exec_tool.py); there is no host-side
`docker exec` tool path. Critic-dev agents start critics through
[`POST /api/runs/critic`](backend_api.md#running-a-critic) and poll run/grading
state through the backend and database.

For deployment topology, image resolution and registry ACLs, see
[agent infrastructure](agent_infrastructure.md). The snapshot grader's pending
work, sleep and recovery contract lives in [grader.md](grader.md).
