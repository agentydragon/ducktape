# Run and grade one Props critic

Use a [configured stack](../README.md#setup) with synced specimens, critic and grader
images, and a `grader_model`. Use Bash with `jq`, `curl` and `psql`. Set the `PG*`
variables for an evaluator or admin on the backend's database. Keep shell tracing
off and use a trusted local endpoint or HTTPS. The API accepts PostgreSQL credentials.

## Pick an example

Start with a small file set. The [example view](../db/examples.py) gives the expected
number of true-positive occurrences for the specimens actually loaded. The runs API
rejects the test split. For a whole snapshot, omit `files_hash`.

```bash
psql -X -v ON_ERROR_STOP=1 <<'SQL'
SELECT snapshot_slug, example_kind, files_hash, recall_denominator
FROM examples JOIN snapshots ON snapshots.slug = examples.snapshot_slug
WHERE split = 'train' AND example_kind = 'file_set'
ORDER BY recall_denominator DESC, snapshot_slug, files_hash LIMIT 5;
SQL
```

These example rankings come from the [historical evaluation notes](evaluation_results.md#historical-archives).
Counts can change as ground truth changes.

| Rank | Snapshot                       | Files                                                        | `files_hash`                       | TPs | Occurrences |
| ---- | ------------------------------ | ------------------------------------------------------------ | ---------------------------------- | --- | ----------- |
| 1    | `ducktape/2025-09-03-00`       | `llm/.../git_commit_ai/cli.py`                               | `8e2209f20bd1df0c5bc4073dfff739fe` | 33  | 39          |
| 2    | `ducktape/2025-11-20-00`       | `adgn/.../persist/models.py`, `adgn/.../persist/sqlite.py`   | `bb8aff17944a6348a8089790457e3094` | 15  | 31          |
| 3    | `ducktape/2025-11-26-00`       | `adgn/.../git_commit_ai/cli.py`                              | `6e416fb1d095abc7fdc79131434c7dac` | 20  | 21          |
| 4    | `ducktape/2025-11-21-00`       | `adgn/.../mcp_bridge/servers/agents.py`                      | `15702f4d16234db852e973e31323fbdd` | 21  | 21          |
| 5    | `gmail-archiver/2025-12-17-00` | `gmail_archiver/cli/common.py`, `gmail_archiver/__main__.py` | `9e218584782810e5a65195da8f63931a` | 14  | 21          |

## Submit once

Set `MODEL_NAME` and `BUDGET_USD` for the [OpenAI](openai_evaluation/evaluation.md)
or [local LLM](local_llm_evaluation/evaluation.md) configuration. Confirm the cost
before sending. [Budget checks](budget_enforcement.md) use recorded spend and allow
a first request even at zero. Snapshot graders have separate budgets.

```bash
set -euo pipefail
: "${PGUSER:?}" "${PGPASSWORD:?}" "${MODEL_NAME:?}" "${BUDGET_USD:?}"
backend=${PROPS_BACKEND_URL:-http://127.0.0.1:8000}
props_api() {
  printf 'Authorization: Basic %s\n' "$(printf '%s:%s' "$PGUSER" "$PGPASSWORD" | base64 -w0)" |
    curl -fsS -H @- "$@"
}
curl -fsS "$backend/readyz"
example='{"kind":"file_set","snapshot_slug":"ducktape/2025-09-03-00","files_hash":"8e2209f20bd1df0c5bc4073dfff739fe"}'
# For a whole snapshot, replace the preceding assignment with e.g.
# example='{"kind":"whole_snapshot","snapshot_slug":"wt/2025-01-03-00"}'
request=$(jq -n --arg model "$MODEL_NAME" --argjson budget "$BUDGET_USD" --argjson example "$example" \
  '{definition_id:"latest", example:$example, critic_model:$model, timeout_seconds:1800, budget_usd:$budget}')
run_id=$(props_api --json "$request" "$backend/api/runs/critic" | jq -er '.critic_run_id')
printf 'Critic run %s\n' "$run_id"
```

The POST returns as soon as the backend starts the run. If the response is lost,
check recent runs before resubmitting. For reproducible comparisons, replace
`latest` with a registered [critic digest](backend_api.md#running-a-critic) and
record the model, scope and specimen revision. A larger training example is
`ducktape/2025-12-04-00`.

## Check the critic first

Repeat this GET in the same shell while the status is `in_progress`.

```bash
props_api "$backend/api/runs/$run_id" |
  jq -e '{status, container_exit_code, image_digest, model, issues: (.details.reported_issues | length)}'
```

Proceed only after `exited` with `container_exit_code` equal to `0`. For a nonzero
exit, `timed_out`, `cancelled` or `startup_failed`, inspect the
[run transcript and logs](backend_api.md#available-endpoints).

## Check grading for that run

```bash
psql -X -v ON_ERROR_STOP=1 -v run_id="$run_id" <<'SQL'
SELECT snapshot_slug, missing_grading_edges, total_credit, recall_denominator, recall
FROM recall_by_run WHERE critic_run_id = :'run_id';
SQL
```

Wait for **one row with zero missing edges**. This count comes from `grading_pending`
and can be zero before the critic reports anything. A successful critic with no
issues needs no edges. A missing row warrants checking the database, run ID and
synced example. The [snapshot grader](grader.md) stays alive for future work.
If the count stalls, check supervisor logs and whether the grader image went through
the [registry proxy](agent_infrastructure.md#registry-proxy).

Inspect individual matches by occurrence, including zero-credit reviews.

```bash
psql -X -v ON_ERROR_STOP=1 -v run_id="$run_id" <<'SQL'
SELECT grader_run_id, critique_issue_id, tp_id, tp_occurrence_id, fp_id, fp_occurrence_id, credit
FROM grading_edges WHERE critique_run_id = :'run_id';
SQL
```

For a completed batch, see [export and import](evaluation_results.md).
