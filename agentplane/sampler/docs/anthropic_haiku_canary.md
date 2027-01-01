# Haiku canary acceptance

Staging offered the central Sampler route `anthropic-api/ant-messages/claude-haiku-5-5`
through LLM ingress. A separate route grant limited access to `public-coder`. The staging route and grant were retired after
the experiment; the checks below are historical.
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
trace ID, or observation ID. The Kubernetes Action backend discarded stdout and
stderr on the nonzero exit.

The staging egress decision log for the calling Identity shows an allowed CONNECT
to `langfuse.allegedly.works` at 00:13:05.758 UTC, followed by a GET refusal
(`credential-unavailable`) at 00:13:05.793 UTC. The request stopped at egress;
Langfuse did not evaluate the credential or the API path. The log does not show
why the proxy could not resolve the credential. That lookup did not verify persisted attribution.
The historical Sampler turn above is still available at History cursors 5–32.

The run stopped at that lookup. The disposable ungranted Environment was created
but sent no denial request. No Sampler restart, model alias, or new provider call
was made. Cleanup began with requests to revoke the temporary Langfuse access and
stop the Environment, which must be torn down before its volumes can be removed.
The read binding expires at 00:29:43 UTC.

## Staging Langfuse attribution — 2027-01-01

The approved read-only query against Langfuse storage (`events_full`, Action
`2e1dd63d-486a-41d7-90dc-7fc571b5f2a3`, inbox cursors 1293–1296) verified
one Sampler observation and all three Environment observations from the earlier
compaction and replay check. No provider calls were needed for this read.
The Sampler observation matches the Session, step, and attempt in History
cursors 5–32. The Environment observations match the LiteLLM call IDs and have no
Session, step, or attempt attribution. All four carry the `public-coder` Identity
UID `a1e481d9-9c78-4a1d-a4f9-a095c8b5eb50`.

| Call                                | Langfuse trace ID                  | Observation ID     |
| ----------------------------------- | ---------------------------------- | ------------------ |
| Sampler turn (History cursors 5–32) | `2a777465a819f843ed1e589152410a1e` | `606c38d5110d92cd` |
| Environment: signed compaction      | `8041fa0ff4cf86e76ee1379b8d680f79` | `e6dd2b136ac4affb` |
| Environment: compaction replay      | `0990680be8805f9f0180b9b75df0dc4d` | `9019efcd79d8ad95` |
| Environment: matching tool result   | `52a5eeb213da16ac296ed0b903945c37` | `c8df35d3e088e2d0` |

This verifies stored attribution. The Langfuse Public API lookup still needs
a working project credential in egress.

## Staging route denial — 2027-01-01

Action `a6c638f1-6e8d-4569-a570-12d25f752d0f` (inbox cursors 1365–1368)
sent one Messages request as the ungranted `claude-ai` Identity. Ingress returned
HTTP 403 `not_granted` without a LiteLLM or Anthropic request ID. Ingress decision
`4FYKOEWVOMO3II5EKU7BJNGCRK` at 02:57:28 UTC confirmed the refusal.
The Environment and both volume claims were removed; cleanup completed at inbox
cursors 1388 and 1392.

## Isolated restart proposal

Reuse [the crash test's fixture](../test_sampler_crash.py) and its loopback
[GatewayStack](../gateway_stack.py) inside an existing disposable `public-coder`
Environment. The fixture starts one Sampler with a private Dispatcher and temporary
Postgres databases for Sampler and History. Use the existing staging Haiku ingress grant
from that Environment. No staging Deployment, Service, PVC or shared setting is needed
if an existing eligible Environment can host the fixture. Do not restart the Environment.

Point only the fixture's Messages connection at a loopback forwarder that allows
one model and `POST /v1/messages`. Hold its counter outside the Sampler process;
reserve a slot before each send, reject the fifth and disable redirects and retries.
Verify this with a fake upstream first. Confirm LiteLLM's deployed single-attempt
policy, set the fixture's transient retry window to zero and host-loss attempt budget
to one, and use 512-token output limits. Seed one Session, trigger compaction,
recycle its idle fixture Sampler, then send one follow-up. Stop on a missing
compaction or any unexpected request, and record request IDs, usage and the History
cursor showing replay. The [fake crash test](https://app.buildbuddy.io/invocation/11c361c7-48e4-45e4-95f7-cb6f9db8ac7c)
already proves process replacement with isolated state.

Ingress attributes the fixture to the Environment Identity. The shared
Sampler's delegated transport has its own staged evidence above. Use the
private workspace fixture only; do not create a Pod or restart the Environment.

## Isolated restart result — 2027-01-01

The loopback cap test delivered exactly four requests to a fake upstream,
refused a fifth, and did not follow redirects. A separate synthetic run
replaced the Sampler process and replayed the unchanged signed compaction in
three requests (recall at fixture journal cursor 57).

The single live run used an existing `public-coder` Environment. The loopback
forwarder and private Postgres stayed outside the fixture Sampler process.
Requests were attributed through ingress to the Environment Identity. Both
requests were limited to 512 output tokens, with zero transient retries and a
host-loss budget of one.

| Request             | Anthropic request ID           | LiteLLM call ID                        |  Input | Output |
| ------------------- | ------------------------------ | -------------------------------------- | -----: | -----: |
| Seed                | `req_011Cib4NwfhigjzeuMgicomY` | `a5063880-bcf9-455b-9f51-079aea3f5072` | 10,223 |      6 |
| Provider compaction | `req_011Cib4P2MydWN5ryEw7YWhh` | `722dfefd-b589-46c1-a661-b51820b0fb02` | 10,287 |    260 |

The compaction usage comes from its reported iteration; both requests reported
zero cache-read and cache-write tokens. The provider supplied a signed summary,
but the Sampler rejected it because it did not shrink the serialized messages.
The seed was too short: the large fixed system and tool prefix did not count
as messages eligible for replacement. The fixture stopped before recycling the
Sampler or submitting a replay, so there is no live replay cursor. It shut down
Postgres and the forwarder and removed the private run files. Any future test
needs a longer synthetic message that leaves room for a shorter signed summary.
