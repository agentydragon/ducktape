# OpenAI evaluation configuration

For [local evaluation setup](../evaluation_setup.md), set `grader_model = "gpt-5-mini"`
at the top level and append this example to the config copy. Check authorization,
prices and token limits for the intended model before use. These are example values
from the original evaluation. Props uses them for accounting.

Supply the OpenAI key as `PROPS_EVAL_KEY` to the LLM proxy. For another deployment,
set `api_key_env` to the variable it provides (for example, `OPENAI_API_KEY`).
The [proxy](../../llm_proxy/routes.py) appends `/responses` to the upstream URL.

```toml
[upstreams.openai]
url = "https://api.openai.com/v1"
api_key_env = "PROPS_EVAL_KEY"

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

## Running Critics

Use [Run and grade one Props critic](../evaluation.md) with `MODEL_NAME=gpt-5-mini`
and an approved budget (for example, `BUDGET_USD=5`).

## Exporting Results

Use the [shared export procedure](../evaluation_results.md#export) for completed runs.

## Importing Results

Use the [shared import procedure](../evaluation_results.md#import) for matching schemas.
The [checked-in OpenAI archive](../evaluation_results.md#historical-archives) predates
the removal of the container log columns.
