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

Use [Run and grade one Props critic](../evaluation.md) with `MODEL_NAME=gpt-5-mini`
and an approved budget (for example, `BUDGET_USD=5`).

## Exporting Results

Use the [shared export procedure](../evaluation_results.md#export) for completed runs.

## Importing Results

Use the [shared import procedure](../evaluation_results.md#import) for matching schemas.
The [checked-in OpenAI archive](../evaluation_results.md#historical-archives) predates
the removal of the container log columns.
