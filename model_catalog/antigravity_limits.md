# Antigravity limits: source and bounded live check

Supporting evidence for the [model-roster design](design.md), using its
[shared token vocabulary](design.md#token-limit-vocabulary). Observations are dated
and version-scoped; they do not authorize configuration or client-budget changes.

At CLIProxyAPI
pin `7fac6b15bcfe5ea55c18c9eaec8e5b7e6457d974`, the
[fetcher](https://github.com/router-for-me/CLIProxyAPI/blob/7fac6b15bcfe5ea55c18c9eaec8e5b7e6457d974/cmd/fetch_antigravity_models/main.go#L293-L298)
reads Google's `fetchAvailableModels` response and maps `maxTokens` to
`ContextLength`, and `maxOutputTokens` to `MaxCompletionTokens`. The
[shipped snapshot](https://github.com/router-for-me/CLIProxyAPI/blob/7fac6b15bcfe5ea55c18c9eaec8e5b7e6457d974/internal/registry/models/models.json)
records **1048576 / 65535** for Antigravity `gemini-3.1-flash-lite`,
**200000 / 64000** for its Claude Opus/Sonnet, and **114000 / 32768** for GPT-OSS
120B Medium. This is the historical pinned snapshot; the fresh authenticated
response below differs. The fetcher's renaming alone does not define input versus
combined capacity.

Existing online material helps interpret these fields:

- Google's [Model API reference](https://ai.google.dev/api/models#Model) defines
  `inputTokenLimit` as maximum input tokens and `outputTokenLimit` as maximum
  output tokens. This documents Gemini's vocabulary, not the private Antigravity
  field name by itself.
- [claude-proxy's Antigravity mapping](https://github.com/aeroxy/claude-proxy/blob/09deb1de3c14e1f9e67b2ec2ba91956a1e098e83/src/gemini/models.rs#L300-L335)
  maps `maxTokens` to `inputTokenLimit` and `maxOutputTokens` to `outputTokenLimit`.
  [Jaato's merged #1447](https://github.com/Jaato-framework-and-examples/jaato/pull/1447)
  explicitly treats Gemini output as a separate budget, while reserving output
  within the window for Antigravity Claude. These are third-party interpretations;
  the live check below corroborates the Gemini distinction on our route.
- [Upstream catalogue PR #59](https://github.com/router-for-me/models/pull/59)
  reports fresh production/sandbox `fetchAvailableModels` values of **250000** for
  Claude Opus/Sonnet and **131072** for GPT-OSS, replacing 200000/114000, with output
  fields unchanged. It was open when checked; our own authenticated fetch below
  now corroborates those reported values.

## Fresh Google metadata, 2026-10-05 12:01 UTC

Through AIQuota's existing management integration, CLIProxyAPI queried
`/v1internal:fetchAvailableModels` on `cloudcode-pa.googleapis.com`,
`daily-cloudcode-pa.googleapis.com` and `daily-cloudcode-pa.sandbox.googleapis.com`.
All three returned HTTP 200 and identical model IDs/display names/token fields for
**33 models**. OAuth substitution/refresh stayed inside CLIProxyAPI; only the
selected metadata fields were returned, not credentials or auth-file contents.

| Model / group in the response                  | `maxTokens` | `maxOutputTokens` |
| ---------------------------------------------- | ----------: | ----------------: |
| Claude Opus 4.6 Thinking / Sonnet 4.6          |      250000 |             64000 |
| GPT-OSS 120B Medium                            |      131072 |             32768 |
| Gemini 3.1 / 3.5 Flash Lite                    |     1048576 |             65535 |
| Gemini Pro agent / 3.1 Pro High / Low          |     1048576 |             65535 |
| Gemini 3 Flash; 3.6 / 3.7 / 3.8 Flash variants |     1048576 |             65536 |
| Gemini 3.1 Flash Image                         |      absent |            absent |

Our snapshot's 200000 and 114000 are therefore stale relative to our account's
current response; 3.5 Flash Lite now has a declared pair too. The 65535/65536
output-field distinction is present in Google's response, not just our handwritten
configuration. These are **raw provider-reported fields**, not a claim that every
family's `maxTokens` means maximum input or that both maxima are jointly attainable.
The Flash Lite probe below supplies separate evidence about Gemini semantics.
Do not change consumer budgets, authorize new models, or expose internal entries
merely because they appear in this response.

## Adopted publication, 2026-10-05

Eight Gemini text routes adopted the Google pairs above, including the missing
3.5 Flash Lite pair. Preserve 65535 vs 65536 even where the direct-Gemini slug
matches. [LiteLLM publication](litellm_metadata.md#publication-ownership) derives
both output fields from one declaration.

Claude Opus/Sonnet used **250000 / 64000**, GPT-OSS **131072 / 32768**, following
[CLIProxyAPI’s mapping](https://github.com/router-for-me/CLIProxyAPI/blob/7fac6b15bcfe5ea55c18c9eaec8e5b7e6457d974/internal/registry/model_registry.go#L1451-L1476)
of `ContextLength` to `max_input_tokens`.
[LiteLLM Anthropic discovery](https://github.com/BerriAI/litellm/blob/v1.100.1/litellm/llms/anthropic/common_utils.py#L847-L875)
kept only IDs. The image route lacked a pair. Boundaries and simultaneous maxima
remain unverified. The pinned executor dropped non-Claude request output caps,
including GPT-OSS, independently of publication.

## Bounded serving-path check

On **2026-10-05**, the cheap-experiments key admitted Antigravity's 3.1/3.5 Flash
Lite routes, not its Claude or GPT-OSS routes. Bounded live requests through
`/v1/chat/completions` used only
`antigravity/ant-messages/gemini-3.1-flash-lite`:

| Observation                                           | Result                                                                                              |
| ----------------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| Small output-cap control, request `max_tokens=1`      | 13 output tokens, normal stop                                                                       |
| 10000 filler units, five checkpoints                  | 10105 input / 36 output; all five recovered                                                         |
| 1020000 filler units, five checkpoints                | 1020106 input / 38 output; all five recovered                                                       |
| 1048000 filler units, checkpoints plus integers 1–200 | **1048133 input / 727 output / 1048860 total**; all checkpoints and integers recovered, normal stop |
| 1048450 and 1049000 filler units                      | Both HTTP 400: **“The input token count exceeds the maximum number of tokens allowed 1048576.”**    |

Each filler unit was ` a`. Five independently random eight-hex-digit checkpoints
were placed before, between and after four near-equal filler blocks; the final
instruction requested them in order. The last successful request additionally
asked for integers 1–200 to cross the candidate _combined_ boundary with bounded
requested output, not a 64K-output stress test. Usage reported no cached input.
Rejected requests supplied no actual input counts: do not derive an exact
client-visible token ceiling from filler counts or assume no framing overhead.

**For this route, the evidence supports `maxTokens` as an input allowance, not an
input-plus-output ceiling:** the successful total exceeds 1048576, and the error
explicitly calls the limit an input-token limit. Checkpoint recovery is evidence
against simple prefix/tail truncation, not proof of arbitrary-task fidelity over
all tokens. The 65535 output value remains an upstream declaration, not a measured
output maximum; these results do not establish Claude/GPT-OSS semantics or a
universal combined capacity. Preserve the distinction between sourced metadata,
client policy and measured behavior.

The output-cap control agrees with the pinned
[executor](https://github.com/router-for-me/CLIProxyAPI/blob/7fac6b15bcfe5ea55c18c9eaec8e5b7e6457d974/internal/runtime/executor/antigravity_executor_request.go#L61-L96):
it removes `maxOutputTokens` for non-Claude Antigravity requests. Upstream
[PR #4598](https://github.com/router-for-me/CLIProxyAPI/pull/4598) proposes preserving
it (open when checked). This is separate from interpreting the model metadata;
request caps are not a hard cost bound on our current Gemini path.

The investigation stopped after five successful generations (**2078373 input /
816 output tokens total**) and two rejections, plus one tiny count-token call.
The key's published zero prices do not establish free upstream usage; shared
subscription quota and any billing of rejected requests were not measured.
No configuration, authorization, client budget or paused integration was changed.

## Live model-availability recheck, 2026-10-15

The deployed CLIProxyAPI pod had one Antigravity auth record. Its management
`api-call` to `POST cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels`
returned 25 entries, including `gemini-3.8-flash-tiered` (1048576 / 65536),
`gemini-3.6-flash-high`, `gemini-3-flash` and both 3.1 and 3.5 Flash Lite.
The configured 3.7 and 3.8 Flash High IDs were absent.

- The deployed pin lacked `gemini-3.5-flash-lite`. Upstream v8.0.30 and the
  [later registry](https://github.com/agentydragon/CLIProxyAPI/blob/0f5c54cd6a1393447484eee02149bf7fab2e4784/internal/registry/models/models.json)
  included it. That registry listed 1048576 input for both `gemini-3-flash` and
  `gemini-3.5-flash-lite`, with 65536 and 65535 output respectively.
- Both the deployed registry and v8.0.30 knew `gemini-3.8-flash-high` only.
  `-tiered` failed provider lookup before generation. [#10667](https://github.com/agentydragon/ducktape/pull/10667)
  removed the unroutable entry.
- **2026-10-19** — the account listed `gemini-3.8-flash-high` by its exact ID.
  [#11087](https://github.com/agentydragon/ducktape/pull/11087) recorded HTTP 200
  on CLIProxyAPI `/v1/messages` at low, medium and high effort and restored High.
  This check covered neither `-tiered` nor token boundaries.
- **2027-01-02** — through LiteLLM, `gemini-3-flash`, `gemini-3.5-flash-lite`,
  `gemini-3.1-flash-image` and `claude-sonnet-4-6` answered.
  `gemini-3.8-flash-high`, `claude-opus-4-6-thinking` and `gpt-oss-120b-medium`
  got HTTP 400 "unknown provider", as the first two did on
  [2026-12-04](../agentplane/sampler/x/context_compatibility/README.md#antigravity-through-the-responses-bridge).
  Their routes were removed.

See [`ANTIGRAVITY_ROUTES`](catalog.py) for the roster. Before adding
`gemini-pro-agent`, `gemini-3.1-pro-low` or `-tiered`, match the exact ID in the
account and deployed registry, then verify the Messages path. Direct Gemini
uses a separate account and wire.
