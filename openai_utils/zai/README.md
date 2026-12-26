# Z.ai API observations

Probe notes for Z.ai's GLM endpoints. Dated findings below are observations from
the listed runs, not guarantees about current model availability or account behavior.
The live tool-schema canary, including its exact schemas and prompt, is
[`test_zai_provider_live.py`](test_zai_provider_live.py). Canonical API docs:
<https://open.bigmodel.cn/dev/api>.

## Endpoints

| API                     | URL                                   | Observed use                                                                                        |
| ----------------------- | ------------------------------------- | --------------------------------------------------------------------------------------------------- |
| OpenAI Chat Completions | `https://api.z.ai/api/paas/v4`        | General, pay-per-token lane. `POST /chat/completions`; models at `/models`.                         |
| OpenAI Chat Completions | `https://api.z.ai/api/coding/paas/v4` | Coding Plan lane. Use this base URL to draw on the plan quota; the general endpoint does not.       |
| Anthropic Messages      | `https://api.z.ai/api/anthropic`      | Anthropic-compatible `POST /v1/messages`; models at `/v1/models`.                                   |
| Async Chat Completions  | `https://api.z.ai/api/paas/v4`        | `POST /async/chat/completions`, then poll the task ID.                                              |
| Embeddings              | `https://api.z.ai/api/paas/v4`        | `POST /embeddings` returned 429, “Insufficient balance or no resource package,” on the probed plan. |

Inference endpoints in these probes used `ZAI_API_KEY`. Some reverse-engineered
account endpoints accept that API key; account-management and billing calls may
require a browser session JWT.

## Tool-schema findings

The coding endpoint accepted OpenAI function tools, `tool_choice: "auto"`, and
strict-schema metadata in June 2026. That did not guarantee valid arguments: a
live Props run returned malformed tool calls despite the strict metadata. Treat
that result as model output evidence, not proof that the endpoint ignores all
schema constraints.

On 2026-06-07, `glm-4.6` stringified nested object parameters under `anyOf` and
`oneOf` as JSON strings. Both combinators did so in 3/3 probes; a concrete object
schema and flat top-level scalar parameters each returned objects in 3/3. The
same union returned a nested object over the Anthropic Messages endpoint in 3/3
probes. A Props `critic_dev_optimize` run (`a4cb7710`) hit the chat-completions
case and failed validation on every `start_critic` call.

The current canary tests the concrete-object recipe and both union shapes. The
Anthropic-shaped success is also canaried. Keep per-variant required fields in
server validation when using a single object schema with a `kind` enum. The
canary owns the exact prompt, schemas, and expected fields.

Other `glm-4.6` observations:

- Required nullable string and array fields under strict schemas sometimes came
  back as the string `"null"`; a nullable array also came back as a JSON-encoded
  string. Non-null fields and an optional field omitted from `required` worked
  in the tested shapes.
- Forced named tool choice in the OpenAI object form returned HTTP 400, code
  `1210`. `tool_choice: "auto"` worked.
- A system-only message plus tools returned HTTP 400, code `1214`; putting the
  task in a user message after the system message worked.
- A proposed GLM-level explanation is XML-to-JSON conversion preserving
  ambiguous union values as strings. This is not established by the probes; a
  related [GLM discussion](https://huggingface.co/zai-org/GLM-4.7/discussions/18)
  has similar reports.

## Other observed API behavior

- The general and coding Chat Completions endpoints returned 404 for
  `/v1/responses` in the probe. Codex CLI needs that API shape, so this evidence
  did not support routing Codex through Z.ai.
- Probed OpenAPI/Swagger paths (`/openapi.json`, `/swagger.json`,
  `/.well-known/openapi.json`, `/docs`, `/api-docs`) returned 404. Other tested
  gateway prefixes returned HTTP 200 with `{"code":500,"msg":"404 NOT_FOUND"}`;
  `paas`, `coding/paas`, and `anthropic` were the working adapters in that run.
- `max_completion_tokens` and `max_tokens` were accepted by Chat Completions.
  `thinking: {"type":"disabled"}` disabled reasoning. `response_format` and
  temperature support varied by model; probe a candidate with the actual
  generation parameters before relying on it.

The model-list response captured 2026-06-19 included `glm-4.5`, `glm-4.5-air`,
`glm-4.6`, `glm-4.7`, `glm-5`, `glm-5-turbo`, `glm-5.1`, and `glm-5.2`. This is a
dated snapshot, not an allowlist. The [2026-07-30 plan revision](https://docs.z.ai/devpack/notice/usage-revision)
later changed Coding Plan metering from prompt counts to credits and described a
3x peak-hour coefficient for GLM-5.3 and GLM-5-Turbo (14:00–18:00 SGT, Monday–Friday).

## Prompt caching and rate limits

On the coding endpoint in June 2026, `glm-4.7` reported `cached_tokens: 0` on a
cold call, then `12544` for a follow-up sharing a roughly 12.5k-token prefix
within the first message while changing its suffix. This is a dated observation;
see also [the subscription comparison](../../x/ai_sub_value/subscription_comparison.md).

Coding-plan keys reached both the coding and general endpoints in the probes.
Free general-endpoint models frequently returned 429 codes `1302` or `1305`;
coding-endpoint `glm-4.7` and `glm-4.6` were observed to have higher rate limits.
Transient 503 responses with `{"error":"DNS resolution failure"}` also occurred.
These are June 2026 observations, not current limits or an operational retry
policy.

## Account and usage endpoints

These endpoints are reverse-engineered and were not in the public developer
reference when probed.

- `GET /api/monitor/usage/quota/limit` worked with the API key. `TOKENS_LIMIT`
  entries exposed integer `percentage` values rather than raw token totals;
  `TIME_LIMIT` entries included `currentValue`, `usage`, `remaining`, and
  `usageDetails`. Window IDs and reset times were decoded from the response and
  frontend bundle.
- `GET /api/monitor/usage/model-usage` worked with the API key and accepted
  `startTime`/`endTime` as `yyyy-MM-dd HH:mm:ss`; ISO 8601 was rejected. The
  2026-05-07 through 2026-05-10 sample is retained because the
  [subscription comparison](../../x/ai_sub_value/subscription_comparison.md)
  explicitly audits its mixed-model totals:

  ```json
  {
    "x_time": ["2026-05-07", "2026-05-08", "2026-05-09", "2026-05-10"],
    "modelCallCount": [290, 2813, 916, 1746],
    "tokensUsage": [29516565, 299752372, 106248228, 229514568],
    "totalUsage": {
      "totalModelCallCount": 5765,
      "totalTokensUsage": 665031733,
      "modelSummaryList": [{ "modelName": "GLM-5.1", "totalTokens": 333868066, "sortOrder": 1 }]
    }
  }
  ```

- `GET /api/monitor/usage/model-performance-day` returned daily decode speed by
  tier. `GET /api/biz/subscription/list` returned subscription details, and
  `GET /api/biz/customer/speed/config/queryCustomerRpm?customerId=...` returned
  per-model RPM limits. Both used the API key.
- `GET /api/biz/customer/getCustomerInfo` required a session JWT. Several
  guessed account/balance paths returned HTTP 200 with `code: 500`; their
  required parameters or support were not determined.

Quota endpoints exposed no raw token counts for token windows. Fine-grained burn
therefore came from account usage totals, not the quota percentage field.

## Client notes

- Claude Code's `z-claude` alias used `ANTHROPIC_BASE_URL=https://api.z.ai/api/anthropic`,
  `ANTHROPIC_AUTH_TOKEN=$ZAI_API_KEY`, and `ANTHROPIC_MODEL=glm-5.2` in the
  recorded config.
- Codex CLI's `wire_api = "chat"` mode was deprecated in 2026-04; its Responses
  API requirement and the probed 404 prevented that route in the recorded
  configuration.
- `open.bigmodel.cn` is Zhipu's developer platform. `api.z.ai` and
  `open.bigmodel.cn/api/paas/v4` were observed as international and developer
  hostnames for the same API.
