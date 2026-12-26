# Client-specific budgets and investigations

Historical captures retain the `chatgpt/` prefix used when recorded. Current
subscription routes use `chatgpt-sub/`.

Supporting evidence for the [model-roster design](design.md), using its
[shared token vocabulary](design.md#token-limit-vocabulary). Observations are dated
and version-scoped; they do not authorize configuration or client-budget changes.

The budget snapshots below start with [#9034](https://github.com/agentydragon/ducktape/pull/9034)
at `26862c4395`. Only direct Gemini had a documented provider pair in that draft
(1048576 input / 65536 output). GPT-5.6 accepted 370629 input and rejected 372194. That left output and joint capacity unknown. Astra's 872000 came from
Codex metadata, Sol/Luna inherited earlier budgets. The
[Antigravity check](antigravity_limits.md#bounded-serving-path-check) covered
3.1 Flash Lite only.

## Claude Code wrappers

[`nix.py`](nix.py) generates [wrapper selections and limits](claude-wrappers.json).
[`gateway.nix`](../nix/home/claude_code/gateway.nix) exports `maxContextTokens`
and `maxOutputTokens` as `CLAUDE_CODE_MAX_CONTEXT_TOKENS` and
`CLAUDE_CODE_MAX_OUTPUT_TOKENS` only when set. A generated selection alone
doesn't establish activation. `tana-claude` has no generated selection.

In the inspected Nix Claude Code **2.1.283**, the context override is an assumed
pre-reserve window for custom models; recognized model metadata can take precedence.
The normal observed compaction calculation subtracts an output reserve capped at
20000, then 13000 headroom. Other overrides and execution modes can alter this.
It is neither a plain max-input ceiling nor a universal backend context capacity.

`litellm-claude` also uses a `[1m]` name suffix as a **Claude client convention**.
The suffix is stripped before sending the model name upstream. Switching models
through gateway discovery can lose that convention. Do not create duplicate served
routes merely to encode a client's suffix convention.

Keep gateway overrides local to the wrapper. Claude Code Web, direct local use
and Agentplane can differ. The Agentplane test archive at audit time was 2.1.252.

## OpenClaw

Audited version: **2026.9.5**, source revision
`ec9c1a13db8938e5a3eaa51fca2e981cde2395a9`.
`contextWindow` is the pre-reserve client context budget; runtime `contextTokens`
can narrow it. Compaction uses `contextWindow - reserveTokens`, with additional
history/pending-input accounting. The core default reserve is 16384; agent policy
raises the floor to 20000, subject to a 25% window cap. It does **not** generally
reserve the full `model.maxTokens`. `maxTokens` is separate output/request metadata.

Public Coder budget snapshot at audit time

| Selection                         | `contextWindow` | `maxTokens` |
| --------------------------------- | --------------: | ----------: |
| GPT-6 Astra                       |          872000 |      128000 |
| GPT-6 Sol / Luna                  |          372000 |      128000 |
| Direct Google Gemini routes       |         1048576 |       65536 |
| Antigravity Claude Opus / Sonnet  |          200000 |       64000 |
| Antigravity Gemini 3.8 Flash      |         1048576 |       65536 |
| Antigravity Gemini 3 Flash        |         1048576 |       65536 |
| Antigravity Gemini 3.5 Flash-Lite |         1048576 |       65535 |
| Antigravity GPT-OSS 120B Medium   |          114000 |       32768 |

The upstream snapshot supplied GPT-OSS's 114000. [Google’s October response](antigravity_limits.md#fresh-google-metadata-2026-10-05-1201-utc)
reported 131072 and confirmed the 65535/65536 distinction. A metadata refresh
doesn't change client policy. [Public Coder was paused](design.md#approved-pauses-and-remaining-decisions).

## Codex and Agentplane

- Claude uses the [per-model budget](../agentplane/llm_ingress/README.md#per-model-client-configuration)
  from `ModelConfigService.GetModelConfig`. The session persists the resolved
  `total_context_budget_tokens` (input + output) for resume. When set, the runner
  exports it as `CLAUDE_CODE_MAX_CONTEXT_TOKENS`. Switching between different
  budgets, including set ↔ unset, requires a new thread.
- Codex uses the [ingress catalog](../agentplane/llm_ingress/README.md#codex-model-catalog)
  via `model_catalog_url`. Each turn follows the selected entry, including
  across model switches. Check effective window and compaction on the launched
  binary. Wrapper and OpenClaw values don't propagate.
- Compare Codex `thread/tokenUsage/updated.tokenUsage.modelContextWindow` and
  Claude `modelUsage[*].contextWindow` as harness observations only.

## Active Codex path audit, 2026-10-05

This is a deployment observation, not a new neutral-roster contract. Read-only checks
at approximately 05:34–05:40 UTC examined this audit's **running Agentplane session**,
its native state/usage, deployed LiteLLM configuration, and ready proxy Pods. This
proves one active session, not every agent's version or model selection.

```text
Agentplane runner → Codex app-server 0.157.0
  → central egress → Agentplane LLM ingress /v1/responses
  → shared LiteLLM → CLIProxyAPI /v1/responses → Codex subscription backend
```

The ingress authenticates/replaces credentials and streams the request body unchanged;
it did not translate route names or inject context budgets. This pass-through
is an observation, not a required architecture: the operator explicitly permits model
translation at this boundary when useful for native harness behavior. Neither it nor
the runner reads LiteLLM `/model/info` to configure Codex.

| Layer                     | Observed configuration / behavior                                                                                                   | What that means                                                                               |
| ------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| Native process and thread | Codex **0.157.0**, provider `agentplane`, model `chatgpt/oai-responses/gpt-6-astra`                                                 | A real launched binary/thread, not the native-test archive                                    |
| Launch configuration      | Responses wire to `http://agentplane-llm-ingress.agentplane-staging.svc.cluster.local:8080/v1`; no context/auto-compaction override | GPT budgets are not wired from the roster to this client                                      |
| Recognition               | Native log explicitly warns that the full Astra route uses fallback metadata                                                        | The hidden bare `gpt-6-astra` alias exists in LiteLLM but this session does **not** select it |
| Native telemetry          | Latest sampled `token_count.info.model_context_window`: **258400**; normal tool turns work                                          | Resolved client accounting, not a measured backend limit                                      |
| Deployed proxy config     | Astra: **872000 input / 128000 output**; Sol/Luna: **372000 / 128000**                                                              | Current explicit metadata overrides, with the mixed provenance described above                |
| Live Luna `/model/info`   | Both wires: **372000 / 128000**; legacy `max_tokens`: Responses **128000**, Messages **null**; custom `context_window` absent       | Removing our legacy/custom assignments did not eliminate adapter-dependent fallback           |

Live metadata was read with the substituted **cheap-experiments** key; its view includes
Luna, not Astra/Sol. The latter numbers above are from the deployed ConfigMap, not an
assertion about their `/model/info` responses. Ready LiteLLM Pods ran
`tana-litellm-proxy:devel-20261005030920-bde5d31` (that build pins **1.100.1**).
The deployment omitted `LITELLM_LOCAL_MODEL_COST_MAP`, so its package version
left the downloaded catalogue unpinned. The ready CLIProxyAPI Pod ran
`cli-proxy-api:devel-20260924021629-ce93c9e`, whose source pin is `7fac6b15bcfe`.

Codex 0.157.0 recognized only one namespace segment ([source](https://github.com/openai/codex/blob/00c972ed5d6ff6499317fd41b7f23605b8e6850d/codex-rs/models-manager/src/manager.rs)),
so this two-segment route used the **272000** fallback window (**258400** usable at
95%; automatic compaction defaults to 90% of the resolved window
([source](https://github.com/openai/codex/blob/00c972ed5d6ff6499317fd41b7f23605b8e6850d/codex-rs/protocol/src/openai_models.rs))).
These are client-accounting values: `context_window` is not a separate input/output
pair or evidence of backend capacity. The current per-route catalog supplies full
Codex `ModelInfo` entries; recognition also selects prompt, reasoning, and tool
behavior, and is not route authorization. In 0.157.0, the provider's
`supports_websockets` flag (default false) gates WebSockets; the catalogue's
`prefer_websockets` field is ignored by `ModelInfo`. Recognition alone does not
enable WebSockets. See the
[ingress contract](../agentplane/llm_ingress/README.md#codex-model-catalog) and
[versioned source/deployment audit](../agentplane/debug/codex_model_catalog.md).

### Output limits are not enforced by these metadata fields

The current native `ResponsesApiRequest` (`codex-api/src/common.rs`) has no
`max_output_tokens` member. Our runner does not copy the roster's 128000 output value
into requests. Shell-tool `max_output_tokens` controls tool-output truncation, not
model generation length.

More importantly, the deployed gateway's pinned
[Responses translator](https://github.com/router-for-me/CLIProxyAPI/blob/7fac6b15bcfe/internal/translator/codex/openai/responses/codex_openai-responses_request.go)
**deletes `max_output_tokens` and `max_completion_tokens`**, documenting that the
subscription backend rejects those request fields. Its executor defaults to
`https://chatgpt.com/backend-api/codex/responses`. This is source evidence for the
pinned gateway, not a capture of upstream request bodies or private configuration.

One tiny live Luna Responses request asking for `OK` succeeded: **307 input / 5 output
tokens**, status `completed`, response `max_output_tokens: null`. The request supplied
256, but this path must **not** be treated as enforcing that cap. The probe establishes
connectivity only, not input/output ceilings, long-context quality, or arbitrary-client
compatibility. No capacity stress test, alias launch, or live setting change was made.

The 258400 telemetry and LiteLLM's 872000/372000 declarations measured different
layers. [Publication](litellm_metadata.md#publication-ownership) cannot set a
client window or establish an independent 128000 output allowance.

## Codex local model catalogue, 2026-10-10

Codex `model_catalog_json` is a startup-only local file containing a full
`ModelsResponse` (`{"models": [ModelInfo, ...]}`), not a sparse limits map or URL.
In 0.157.0 it replaces the bundled catalogue; per-thread config does not reload it.
Unreadable, invalid or empty catalogues fail loading.
Deployment metadata comes directly from OpenAI's `codex-rs/models-manager/models.json`,
using the `codex_model_catalog` Bazel download pinned to an immutable source commit and
SHA-256 in `devinfra/bazel/artifacts.MODULE.bazel`. By default, select the same release
as `agentplane_codex_cli_linux_x64`. Divergence is allowed when newer model metadata
is needed without an app-server protocol upgrade; document the reason beside the pin
and run `//cluster/cdk8s/agentplane:test_codex_models` against the native CLI.
The source JSON is not the CLI-normalized `debug models --bundled` output: the CLI
adds defaults and transforms fields. Regenerate manifests when changing the source;
the compatibility test verifies that the pinned runtime accepts the served entries.
To update, resolve the release tag to its source commit, download that file, update
its URL and SHA-256, then follow the [manifest generation recipe](../cluster/docs/model_catalog.md).
Native tests retain their harness pin's own bundled catalog.
The generated deployment entries are parsed by the pinned harness in
[`test_codex_models.py`](../cluster/cdk8s/agentplane/test_codex_models.py) through
this setting. See the [pinned source](https://github.com/openai/codex/blob/00c972ed5d6ff6499317fd41b7f23605b8e6850d/codex-rs/core/src/config/mod.rs).

Full `ModelInfo` entries also carry instructions, reasoning/tool behavior, and
`truncation_policy`; context metadata alone is not a complete model entry. The catalog
is not route authorization: unknown names can receive fallback metadata, so access
stays with gateway/ingress policy. `context_window` is client accounting, not separate
provider input/output limits; a `model_context_window` override is clamped to
`max_context_window`, which also supplies the window when `context_window` is absent.
`effective_context_window_percent` defaults to 95% usable input.
`auto_compact_token_limit` defaults to 90% of the resolved window; an explicit value
is capped there. Startup window/compaction overrides apply before these clamps.
`truncation_policy` limits tool output, not generated model output.

The deployed path uses `model_catalog_url`, not the local-file setting. The ingress
serves generated per-route entries and Codex refetches after a changed `X-Models-Etag`;
see the [ingress contract](../agentplane/llm_ingress/README.md#codex-model-catalog) and
[versioned source/deployment audit](../agentplane/debug/codex_model_catalog.md).
The versioned audit records tools/reasoning, route changes, and restart/resume checks.
Smaller-window compaction, VM Sandbox fetching, and a multi-turn ETag/header mismatch
remain open.

## Subscription-path public evidence, 2026-10-05

**A Responses-shaped endpoint does not establish the public API's capacity contract.**
Public research supports that distinction but does not establish our account's backend
ceilings. Sources below are ranked by what they actually establish, not combined into
one supposedly authoritative number.

### Official API specifications and first-party Codex guidance

The public API model pages for
[Astra](https://developers.openai.com/api/docs/models/gpt-6-astra.md),
[Sol](https://developers.openai.com/api/docs/models/gpt-6-sol.md), and
[Luna](https://developers.openai.com/api/docs/models/gpt-6-luna.md) all list **1050000
combined context, 922000 maximum input, and 128000 maximum output**. Those are API
specifications, not an explicit entitlement for the ChatGPT subscription backend.
The API's 272K long-context pricing threshold is not its capacity ceiling either.

There is also contrary evidence to a blanket claim that subscription Codex cannot use
1M: [Tibo (Codex & ChatGPT at OpenAI), 2026-08-16](https://x.com/thsottiaux/status/2089082893804896524)
explicitly recommends `model_context_window=1000000` and
`model_auto_compact_token_limit=900000` for **GPT-5.6 Sol**, describing the smaller
default as tuned for performance/cost. This establishes advertised intent for that
model, not verified acceptance on our GPT-6 routes. Codex's
[override-bound change](https://github.com/openai/codex/pull/39102) and the inspected
0.157.0 source instead use **872000** as the relevant maximum client override.
Do not silently resolve this discrepancy in favor of either advertised number.

### Gateway-maintainer account of the subscription backend

[CLIProxyAPI collaborator luispater, 2026-09-15](https://github.com/router-for-me/CLIProxyAPI/issues/5835#issuecomment-5672721746)
says Astra's actual limit is **1M total: 872000 context + 128000 output**, and calls
the catalogue's `context_length: 272000` OpenAI's recommended display value. This is
a useful subscription-specific claim, but **not an OpenAI serving contract or our own
boundary measurement**. Preserve the source's word “context”: do not quietly recast
it as a proven independently attainable maximum input. “Display only” also cannot
be generalized to our client: Codex demonstrably uses metadata to constrain budgets.

The [CLIProxy public registry snapshot `18a3f4b749db`](https://github.com/router-for-me/models/blob/18a3f4b749dbba28f6d7d81ef5c34caecb03d0d8/models.json),
rechecked 2026-10-10 after removing GPT-5.6, declares **272000 `context_length` and
128000 `max_completion_tokens`** for Astra/Sol/Luna in `codex-team`, `codex-plus`
and `codex-pro`; `codex-free` includes Luna with the same numbers. This is shared
catalogue metadata, not an account entitlement or a measured capacity pair.

The repo-pinned [CLIProxyAPI projection](https://github.com/router-for-me/CLIProxyAPI/blob/7fac6b15bcfe5ea55c18c9eaec8e5b7e6457d974/internal/registry/model_registry.go#L1409-L1476)
exposes `ContextLength` as `context_length` for OpenAI discovery, but renames the
same value to `max_input_tokens` for Claude discovery; `MaxCompletionTokens`
becomes `max_completion_tokens` or `max_tokens`, respectively. That adapter rename
is **not independent evidence of a subscription input ceiling**. The registry
calls `ContextLength` a context window, and this snapshot supplies neither a
separate maximum-input field nor an explicit combined-context contract. Do not
sum the two values or subtract output from context to manufacture one.

The [updater](https://github.com/router-for-me/CLIProxyAPI/blob/7fac6b15bcfe5ea55c18c9eaec8e5b7e6457d974/internal/registry/model_updater.go#L17-L93)
loads an embedded fallback and refreshes remotely on startup/every three hours.
The inspected source and public snapshot do not prove the effective account
catalogue of the running gateway. Its pinned [Responses translator](https://github.com/router-for-me/CLIProxyAPI/blob/7fac6b15bcfe5ea55c18c9eaec8e5b7e6457d974/internal/translator/codex/openai/responses/codex_openai-responses_request.go#L24-L34)
also removes `max_output_tokens` and `max_completion_tokens` before forwarding;
the 128000 catalogue declaration is not evidence of request-cap enforcement.

### Reproductions and historical reports, not provider guarantees

- **Client clamping:** an [Astra ChatGPT-sign-in reproduction](https://github.com/openai/codex/issues/41325#issuecomment-5746583842)
  and a [Sol report](https://github.com/openai/codex/issues/47805) show default 272000,
  override maximum 872000, and 95% usable. Requesting 1000000/1050000 yields **828400**
  reported usable tokens; requesting 800000 yields 760000 in the Sol report. These
  corroborate client behavior, **not backend rejection above 872000**.
- **Catalogue variability:** [#40258](https://github.com/openai/codex/issues/40258)
  reports different Sol caps for the same account depending on client-identification
  headers; the reporter says that incident resolved on 2026-09-02.
  [#39144](https://github.com/openai/codex/issues/39144) reports account differences.
  Neither proves a current incident, and header spoofing is not our proposed fix.
- **Historical 372000:** gateway-maintainer explanations in
  [#4195](https://github.com/router-for-me/CLIProxyAPI/issues/4195#issuecomment-4937617812)
  and [#4476](https://github.com/router-for-me/CLIProxyAPI/issues/4476#issuecomment-5034688225)
  concern GPT-5.6 catalogue values and acceptance beyond its smaller advertised
  budget. They do not establish GPT-6 Sol/Luna input ceilings.
- **Inference lower bound:** [#43685](https://github.com/openai/codex/issues/43685)
  reports successful Astra subscription-backed requests with **260307 and 300307
  prompt tokens**. This is third-party evidence of acceptance, not a measured maximum
  or proof of long-context attention quality. Its reported short output cap does not
  establish cap enforcement through our pinned translator.

### Third-party endpoint measurements, rechecked 2026-10-10

There are concrete subscription-endpoint tests beyond catalogue/client observations:

- [Hermes #126483](https://github.com/NousResearch/hermes-agent/issues/126483)
  reports ChatGPT OAuth requests to `https://chatgpt.com/backend-api/codex/responses`
  on 2026-09-28, with streaming, `store: false`, low reasoning and generated records.
  Server-reported input: **Luna 689512 accepted; Sol 909312 accepted**. Sol rejected
  approximately 995K and 1.06M, with `context_length_exceeded` inside HTTP 200 SSE.
  The issue also cites an earlier Astra receipt: **920043 accepted / 1000043 rejected**.
  Its title groups Sol/Luna at ~909K, but its table only establishes 689512 for Luna.
  All three markers were retrieved in the successful rows; exact mid-record recall
  was inconsistent for Sol/Luna. Acceptance is not general long-context quality.
- [Jcode #1505](https://github.com/1jehuang/jcode/pull/1505) reports the live Codex
  catalogue at 272000 default / 872000 maximum client window for all three GPT-6
  models, and successful 403043/846043-input-token requests for **Sol**, GPT-5.6 Sol
  and a preview model. It does not report a Luna boundary test. Its assertion that
  the backend enforces 872K is not established by those below-872K successes and
  does not hold for the Luna request measured below.

These are third-party receipts, not a provider guarantee or measurements of our
account. They support investigating large subscription requests; they do not
establish a universal 922000 input / 128000 output / 1050000 combined contract.

### Decision and remaining evidence

On 2026-10-10 the six GPT-6 declarations remained provisional
(Astra 872000/128000, Sol/Luna 372000/128000). The API pair, a maintainer’s
Astra claim and a client budget minus an output allowance cannot establish
a subscription limit across accounts, models and wires.

A sanitized account catalogue would establish advertised values only.
Credential substitution needs separate authorization. So do boundary probes
and their quota budget. The gateway stripped output caps. The operator approved
exactly the two Luna requests below.

## Luna subscription-path probes, 2026-10-10

At the operator's explicit approval, two requests were sent at approximately
09:32 PDT through `chatgpt/oai-responses/gpt-6-luna` on the existing
LiteLLM → CLIProxyAPI → Codex subscription path. No direct OpenAI API key was
used, and no client budget, route, credential, or server configuration changed.

| Probe                   | Input                                               | Result                                                                                                                   | Wall time | Output                               |
| ----------------------- | --------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------ | --------- | ------------------------------------ |
| 300000 six-digit groups | **900419 server-reported input tokens**             | HTTP 200, `response.completed`, returned model `gpt-6-luna`, `truncation: disabled`                                      | 10.163s   | 23 tokens, all three markers correct |
| 330000 six-digit groups | **~990K estimated input**, 2310300 input characters | HTTP 200, created/in-progress events followed by LiteLLM `Response API in-stream error`, code `500`; no completion/usage | 3.732s    | No output text                       |

The successful response reports **900442 total tokens**, zero cached input and zero
reasoning output. The second request has **no authoritative token count or visible
`context_length_exceeded` code**. Both corresponding gateway access-log entries
record one upstream attempt. Matching LiteLLM logs confirm an in-stream error with
no model-group fallback; the gateway access logs do not reveal the underlying
rejection reason. Treat the larger request as a failed observation, **not a proven
upper capacity bound**. Neither request was retried; no third inference was sent.

Method: public synthetic data only, `random.Random(20261010)`, successive
`randrange(100000, 1000000)` integers separated by spaces, newline after every ten.
Distinct marker values were inserted at start/middle/end; the final question asked
for those three values only. Six-digit groups were estimated at three tokens each
(two digit groups plus whitespace); no local tokenizer was available. Accepted
request usage, not this estimate, establishes the 900419 lower bound. The client
requested `reasoning.effort: low`, streaming, `store: false` and 64 output tokens;
the output cap is stripped on this path and was **not** a guaranteed cost bound.
Both client requests had zero transport retries and a 300-second timeout.

Request-body SHA-256 (first/second), for matching the local receipts:

```text
aa1fcd51e95cbe62ebd205f10544d8fd9e1471a11feb8ae4e0e3e9d0470117dd
84bb3626086023f27ec5cdd57d023f46304612a6836a407a7fc76784943af76e
```

Keep response/account IDs and safety/cache identifiers private. The accepted
input exceeded both the 372000 declaration and 872000 client maximum. Output,
joint capacity, other routes and long-context quality remain unverified.

## Opt-in long-context experiment and costs

For a long-context trial the operator prefers a separate experimental option
such as “Astra — long context (experimental)” on a fresh Agentplane thread.
Keep the ordinary default. Use real work to accumulate context. The October
proposal grants no further probes.

- Reuse the same authorized route and offering machinery. Distinguish the
  selected option, native model ID and upstream route. Ingress translation
  is permitted if needed. A shared native name must never bypass authorization.
- Verify prompt and tool behavior, response model IDs, switching, resume,
  effective budget and compaction at launch. On the inspected version a
  recognized 872000 maximum yielded 828400 usable and a 784800 compaction
  threshold. Recheck the launch version before choosing a preset. Changing
  compaction would be a separate experiment.
- Record input, cache hits, output, reasoning, latency, quota before/after,
  compactions and errors. Stop on clamps, context rejection, quota exhaustion,
  timeouts or degraded recall. Avoid repeated large retries.

### How expensive is a long-context probe?

Historical estimates per Standard text request, **2026-10-05**.
[Purchased Codex credits](https://learn.chatgpt.com/docs/pricing#token-rates),
direct API prices and LiteLLM spend accounting are separate. Measure included
subscription usage on the serving account, allowing for concurrent activity,
retries and compaction. Increasing the configured window alone sends no tokens.

| Model       | Credits / 1M uncached input | Credits / 1M cached input | Credits / 1M output | 800K uncached input + 1K output |
| ----------- | --------------------------: | ------------------------: | ------------------: | ------------------------------: |
| GPT-6 Astra |                         250 |                        25 |                1250 |                  201.25 credits |
| GPT-6 Sol   |                          50 |                         5 |                 250 |                   40.25 credits |
| GPT-6 Luna  |                         2.5 |                      0.25 |                12.5 |                  2.0125 credits |

Credit prices depend on the plan. Legacy Enterprise rates may differ. The
published credit schedule had no separate cache-write charge. Only the API
comparison below applies the long-context multiplier above 272K input
(2× input/cache, 1.5× output for the whole request).

| Model       | 300K cold input | 800K cold input | 872K cold input | 800K fully cache-hit input | Additional 1K output |
| ----------- | --------------: | --------------: | --------------: | -------------------------: | -------------------: |
| GPT-6 Astra |           $6.00 |          $16.00 |          $17.44 |                      $1.60 |               $0.075 |
| GPT-6 Sol   |           $1.20 |           $3.20 |          $3.488 |                      $0.32 |               $0.015 |
| GPT-6 Luna  |           $0.06 |           $0.16 |         $0.1744 |                     $0.016 |             $0.00075 |

Excludes cache writes, tools, images, regional/speed premiums and tax. Output
includes billable reasoning. Ten 800K Astra requests cost $160 in cold input
or $30.40 with nine perfect cache hits. Cache retention is uncertain. At these
API rates 128K output would add $9.60/$1.92/$0.096 per request respectively.
[Stripped output caps](#output-limits-are-not-enforced-by-these-metadata-fields)
make a short-answer instruction an unreliable cost bound.
