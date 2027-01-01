# Haiku canary acceptance

Staging offers the central Sampler route `anthropic-api/ant-messages/claude-haiku-5-5`
through LLM ingress. A separate route grant limits access to `public-coder`.
Direct Sampler access remains disabled.

## Beta bundle gate

On 2026-12-31, the live LiteLLM 1.114.2 deployment accepted the same five betas on
all requests to the exact Haiku route (operator approved the bounded provider check
at 17:39 UTC). The probe used the experiment key before changing Sampler settings;
it did not exercise Agentplane ingress authorization or Sampler delegation.
The [pinned mock](https://github.com/agentydragon/ducktape/pull/29643) checks that
the proxy sends the same upstream beta header with and without the inline effort control.

| Request                                                            | Stop         | Signed thinking | Uncached input | Cache write | Cache read | Output |
| ------------------------------------------------------------------ | ------------ | --------------: | -------------: | ----------: | ---------: | -----: |
| Initial create; arithmetic prompt hit the cap                      | `max_tokens` |               1 |              4 |        5896 |          0 |    512 |
| Fresh thread with shorter prompt                                   | `end_turn`   |               1 |              4 |        5075 |          0 |    206 |
| Continue with an inline effort change, omitting history and system | `end_turn`   |               0 |              4 |         223 |       5075 |      8 |
| Full replay without threading, including unchanged signed thinking | `end_turn`   |               0 |              4 |          18 |       5298 |      8 |

The continuation recalled a unique label present only in the first user message.
The full replay recalled it too. This checks acceptance of the effort control and
cache reuse, not a bound on how much thinking the model does.

## Before offering the route

- Check the running and rendered Sampler image pins for native Messages ingress
  support, including delegated compaction. Check LiteLLM's deployed single-attempt
  override and make sure the ingress key admits only Haiku among organization API routes.
- Check that the canary grant is effective in PolicyService and ingress enforces it.
  The staging model picker is shared: it lists Haiku for every Identity, but the canary
  is intended only for `public-coder`. The Dispatcher refuses explicit Session creation
  and model changes for ungranted execution Identities; ingress also refuses their
  inference calls. See the [rollout plan](../../plans/anthropic_messages_via_litellm.md#remaining-staging-canary-checks)
  for the live acceptance gates.
- Leave the direct flag off. If the canary fails after rollout, stop offering the
  route, drain or switch affected Sessions, and restore the previous settings.
  Check Flux health, Sampler readiness and an existing route.

## Bounded staging check

Use an existing disposable Environment acting as `public-coder`, over its authenticated
staging LLM ingress route. Send at most three streaming `POST /v1/messages` requests
with the canary model, `anthropic-version: 2023-06-01`, `max_tokens: 512`,
no client retries and no tools. Keep adaptive thinking with
`block_binding.prefix_mismatch_behavior: error`, top-level effort `high`,
top-level ephemeral cache control with TTL `5m`, and this beta bundle fixed:

```text
compact-2026-09-04,mid-conversation-output-config-2026-07-01,per-turn-control-2026-07-01,thinking-binding-controls-2026-08-01,message-threads-2026-08-12
```

1. Create a thread with a null diagnostics previous-message ID. Use a synthetic
   system prefix (192 repetitions of `alder birch cedar dogwood elm fir ginkgo hemlock.`
   and a newline). Ask it to remember a fresh test label, check whether 17 × 19 = 323
   in one short reasoning step, and answer yes or no. Require a completed response
   with signed thinking and positive cache creation.
2. Continue by the previous provider message ID in both thread and diagnostics.
   Omit system, tools and history; send an empty system message with
   `output_config.effort: low` before asking for the stored label. Require recall
   and positive cache-read usage.
3. Replay the full history and original system prefix, including the signed blocks
   as received. Omit `thread` and set diagnostics to the previous message ID.
   Require recall and a complete response.

Stop on the first error, missing acceptance signal or body above 16 KiB. Do not
retry a failed call. Allow one separate short Sampler turn to check delegation.
At 16,000 input tokens and 512 output tokens per request, four requests cost an
estimated $0.009024 at $0.125/M cache-write input and $0.50/M output, rounded up
to $0.01. The body and output limits are operational bounds, not a provider spend cap.

Record each response's usage and correlation IDs. An Environment request has no Sampler
Session or attempt. The fake-upstream and Sampler tests cover signed
compaction/replay, thread refusal, retry boundaries, and cancellation; a normal
live turn does not exercise those failure paths.

## Staging compaction and replay evidence — 2026-12-31

Between 20:23 and 20:25 UTC, three authenticated Messages calls through staging LLM ingress
returned HTTP 200 with complete SSE streams. They used the same five betas and a five-minute
ephemeral cache, with no retries.

| Request                                                                     | Anthropic request ID           | Uncached input | Cache write | Cache read |  Output |
| --------------------------------------------------------------------------- | ------------------------------ | -------------: | ----------: | ---------: | ------: |
| Signed compaction, stop reason `compaction`                                 | `req_011CiaRohYnEKHU22KRwEdgZ` |            191 |           0 |          0 |     102 |
| Unchanged compaction block replayed; the tool call recovered the test label | `req_011CiaRss4t9xZiPPYK68Gdw` |              4 |         600 |          0 |      63 |
| Matching tool result accepted, stop reason `end_turn`                       | `req_011CiaRvaRM8nA2gbRTKx8NY` |              2 |         108 |        600 |      43 |
| **Total**                                                                   | **3 calls**                    |        **197** |     **708** |    **600** | **208** |

The compaction response reported its token counts under `usage.iterations`. These Environment
calls verified the provider path through staging ingress.

One earlier ordinary Sampler turn recorded the `llm-ingress` route in retained History:
Session `789a5aa1-758a-4e51-9ab1-12056abcedb7`, step
`19ded7dd-2e61-4ec6-a123-5cc460410d00`, attempt 1, Anthropic request
`req_011CiaFXRm9UKhtqZxYEueWM`. That call used 4 uncached input tokens, 11,472 cache-write
tokens, 0 cache-read tokens, and 6 output tokens.

The [automated checks](https://app.buildbuddy.io/invocation/cf217bb9-6644-4572-b865-94e2af482f6c)
verified delegated attribution and denial before an upstream dispatch with a fake upstream.

## Staging smoke attempt — 2027-01-01

The Agentplane Action for the batched Langfuse lookup
(`1e7c84ba-0d5c-4928-bc7c-82e3942bbe50`, inbox cursors 1168–1173)
ran at 00:13 UTC. The Action service recorded completion, but the tool returned
an error and the command exited 1. Its result did not include an HTTP status,
trace ID, or observation ID. The cause and the persisted attribution remain unverified.
The historical Sampler turn above is still available at History cursors 5–32.

The run stopped at that lookup. The disposable ungranted Environment was created
but sent no denial request. No Sampler restart, model alias, or new provider call
was made. Cleanup began with requests to revoke the temporary Langfuse access and
stop the Environment, which must be torn down before its volumes can be removed.
The read binding expires at 00:29:43 UTC.
