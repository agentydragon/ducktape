# Running Props Evaluation with the OpenAI API

End-to-end procedure for running the props critic and grader against committed
specimen snapshots using the OpenAI Responses API (e.g., `gpt-5-mini`).

See <../local_llm_evaluation/evaluation.md> for the local LLM variant.

## Prerequisites

- A running props stack: PostgreSQL, OCI registry, backend with agent images
  pushed. The `/test_props setup` skill automates this.
- `OPENAI_API_KEY` environment variable set with a valid OpenAI key

## OpenAI-Specific Configuration

Declare both the OpenAI upstream and every model that may use it in the config
file. Props has no implicit direct-OpenAI fallback:

```toml
[upstreams.openai]
url = "https://api.openai.com/v1"
api_key_env = "OPENAI_API_KEY"

[[models]]
name = "gpt-5-mini"
upstream = "openai"
upstream_model = "gpt-5-mini"
input_usd_per_1m_tokens = 0.25
cached_input_usd_per_1m_tokens = 0.025
output_usd_per_1m_tokens = 2.0
context_window_tokens = 400000
max_output_tokens = 128000
```

The upstream URL must include `/v1`: the LLM proxy appends `/responses`.

## Running Critics

Start with file-set examples — they are faster and cheaper than whole-snapshot
runs. These examples have the most TP occurrences directly in scope (counted
via `critic_scopes_expected_to_recall` subset join):

| Rank | Snapshot                       | Files                                                        | `files_hash`                       | TPs | Occurrences |
| ---- | ------------------------------ | ------------------------------------------------------------ | ---------------------------------- | --- | ----------- |
| 1    | `ducktape/2025-09-03-00`       | `llm/.../git_commit_ai/cli.py`                               | `8e2209f20bd1df0c5bc4073dfff739fe` | 33  | 39          |
| 2    | `ducktape/2025-11-20-00`       | `adgn/.../persist/models.py`, `adgn/.../persist/sqlite.py`   | `bb8aff17944a6348a8089790457e3094` | 15  | 31          |
| 3    | `ducktape/2025-11-26-00`       | `adgn/.../git_commit_ai/cli.py`                              | `6e416fb1d095abc7fdc79131434c7dac` | 20  | 21          |
| 4    | `ducktape/2025-11-21-00`       | `adgn/.../mcp_bridge/servers/agents.py`                      | `15702f4d16234db852e973e31323fbdd` | 21  | 21          |
| 5    | `gmail-archiver/2025-12-17-00` | `gmail_archiver/cli/common.py`, `gmail_archiver/__main__.py` | `9e218584782810e5a65195da8f63931a` | 14  | 21          |

```bash
ADMIN_TOKEN="$(printf '%s:%s' "$PGUSER" "$PGPASSWORD" | base64 -w0)"

# File-set example (fast, cheap)
curl -s -X POST 'http://localhost:8000/api/runs/critic' \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "definition_id": "latest",
    "example": {
      "kind": "file_set",
      "snapshot_slug": "ducktape/2025-09-03-00",
      "files_hash": "8e2209f20bd1df0c5bc4073dfff739fe"
    },
    "critic_model": "gpt-5-mini",
    "timeout_seconds": 1800,
    "budget_usd": 5.0
  }'

# Whole-snapshot run (264 TPs, slower)
curl -s -X POST 'http://localhost:8000/api/runs/critic' \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "definition_id": "latest",
    "example": {"kind": "whole_snapshot", "snapshot_slug": "ducktape/2025-12-04-00"},
    "critic_model": "gpt-5-mini",
    "timeout_seconds": 1800,
    "budget_usd": 5.0
  }'
```

The `GraderSupervisor` (enabled by `grader_model` in the config) automatically
grades each critic's output after it finishes. Monitor with:

```bash
psql -c "SELECT agent_run_id, type_config->>'agent_type' AS type, model, status,
         container_exit_code FROM agent_runs ORDER BY created_at"
```

Wait until both critic and grader runs show `status = 'exited'` with
`container_exit_code = 0`.

## Exporting Results

Use the [shared export procedure](../evaluation_results.md#export) for completed runs.

## Importing Results

Use the [shared import procedure](../evaluation_results.md#import) for matching schemas.
The [checked-in OpenAI archive](../evaluation_results.md#historical-archives) predates
the removal of the container log columns.
