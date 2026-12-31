# Route the central Sampler's Anthropic Messages calls through LiteLLM

**Decided, 2026-12-31 12:09 UTC (Rai).** Keep the native Messages adapter in the Sampler. Use
`Sampler → LLM ingress → LiteLLM /v1/messages → Anthropic organization API`.
Keep the direct routes off. Build toward a Haiku canary once a stable beta set is
proven. Relaying Anthropic's request ID and `Retry-After` on HTTP errors is a follow-up,
not a canary gate. The bounded paid provider check requires separate approval.
Expansion to more models and removal of the direct staging plumbing are not approved.

This is the design for [the existing unscheduled DAG node](task_dag.md#anthropic_routes_via_llm_ingress--central-samplers-anthropic-api-routes-through-llm-ingress).
It covers the Anthropic portion of [the Langfuse coverage decision](task_dag.md#sampler_langfuse_coverage_design--trace-the-sampler-calls-litellm-does-not).

## Current routing

- [#29525](https://github.com/agentydragon/ducktape/pull/29525) already set
  [`CENTRAL_SAMPLER_DIRECT_ANTHROPIC = False`](../../cluster/cdk8s/agentplane/model_selections.py).
  When enabled, the [staging settings](../../cluster/cdk8s/agentplane/staging.py) emit four
  `anthropic-api/ant-messages/claude-*` routes: Opus, Sonnet and Haiku 5.5, and Fable 5.2.
  They use the `anthropic-api` connection at `https://api.anthropic.com` and a mounted
  organization key copied by ESO from `litellm/litellm-anthropic-key`. The
  [workload](../../cluster/cdk8s/agentplane/central_sampler_workload.py) allows direct DNS/TLS
  to that host. The calls bypass the Environment egress proxy, LLM ingress route grants,
  LiteLLM and Langfuse. With the flag off, staging emits neither the direct connection
  nor the secret copy/mount and external egress rule. The adapter and its tests remain.
- LiteLLM [already serves all four route IDs](../../model_catalog/catalog.py) as
  `anthropic/<provider-model>` deployments backed by
  [`ANTHROPIC_API_KEY`](../../cluster/cdk8s/litellm/upstreams.py). The
  [Agentplane staging key's lanes](../../model_catalog/policies.py) exclude those IDs.
  [Route grants](../../cluster/cdk8s/agentplane/llm_route_sets.py) classify API and Anthropic
  subscription models together. A grant alone cannot give access if the LiteLLM key denies
  the model; adding the models to the key can activate existing grants, including for
  Environment callers. Review effective PolicyBindings before widening the key.
- Other central routes use service mTLS and delegate the Session's executing Identity to
  [LLM ingress](../llm_ingress/README.md). OpenAI API uses Responses; ChatGPT subscriptions
  use Responses through CLIProxyAPI (including WebSockets); Antigravity serves the Sampler
  via LiteLLM's Responses bridge and Claude Code via Messages; Basalt uses Chat Completions
  for the Sampler. The subscription and organization-key Anthropic routes are separate.
  The ingress checks route grants and forwards HTTP to LiteLLM with its virtual key.
  For delegated HTTP calls it sets `x-litellm-session-id` and W3C baggage carrying verified
  Identity name/UID, Session, step, attempt ID and number. Namespace, service account and
  Pod fields apply to callers that have those claims. WebSocket handshakes bind Session,
  without [per-frame step and attempt attribution](../sampler/docs/provider_continuation.md#websocket-path).
  Staging disables per-request spend logs; it has no spend-log JSON header in this path.

Research base: `d2d5db09239b6e00dfa6b8f10dad820f7e614366` on `devel`. The fetched
`rendered` tip `7e031b3c0e6930b295906ef2653bd6d90d935877` pins central-sampler and
llm-ingress from `81c3b9c` and tana-litellm-proxy from `3ab4ca7`; the latter's
[OCI pin](https://github.com/agentydragon/ducktape/blob/3ab4ca75d4adc9d55c39dcdb5e8568395f4b143c/devinfra/bazel/oci.MODULE.bazel)
and [proxy lock input](https://github.com/agentydragon/ducktape/blob/3ab4ca75d4adc9d55c39dcdb5e8568395f4b143c/tana/litellm_proxy/requirements.in)
both specify LiteLLM **1.114.2**. The Langfuse configuration selects **4.91.0**.
These service image pins live on `rendered`; [`nix/artifact-pins.json`](../../nix/artifact-pins.json)
does not pin them. This checks rendered intent, not running Pods.

## Compatibility

**Routed** means `/v1/messages` against an `anthropic/` deployment. LiteLLM applies model
routing, native Anthropic request preparation, and callbacks. A model backed by a different
provider can instead go through the [Responses or Chat translation adapter][native-flow];
these are not candidates for replaying native Anthropic context. **Raw** means
`/anthropic/v1/messages`, the [provider pass-through][raw-flow]. It uses the upstream's real
model slug and provider-level auth, without the normal deployment alias rewrite.

**Probe** below means a local 1.114.2 proxy installed from the repository lock, one loopback
fake Anthropic upstream, and a loopback OTLP collector. The fake sent native JSON, SSE and
errors. The proxy used `drop_params: true`, header forwarding, the Langfuse OTel mapper and
`llm_only`, with router retries set to zero. The client simulated ingress attribution headers
using a test master key; it did not test the actual mTLS, route grants, virtual key, Langfuse
ingestion, or Anthropic interpretation of features. No paid calls.

| Feature                         | Sampler use                                                                                                                                                                                        | Routed / raw behavior at 1.114.2                                                                                                                                                                                                                                                                                                                                             | Langfuse behavior                                                                                                                                                                                                                           | Evidence                                                                                                                                                                     |
| ------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Streaming                       | Reads `message_start`, indexed starts/deltas/stops, usage, stop reason, in-band error, and terminal `message_stop`. Persists semantic evidence and rejects incomplete streams.                     | Routed preserved event order and payloads in the successful fixture except for rewriting `message_start.message.model` to the public route ID. Not byte-transparent. Raw returned identical SSE bytes. Both returned the fixture's in-band overload error.                                                                                                                   | Both emitted root generations for successful streams with normalized input/output and usage; neither is a wire recording. An in-band failure can still export a partial output and usage; do not infer Sampler success from span existence. | Probe; [native iterator][native-sse].                                                                                                                                        |
| Tools and thinking              | JSON `exec`, strict and eager input, partial JSON arguments, `tool_result.is_error`, adaptive thinking with binding behavior `error`; replay signed and redacted blocks as opaque data.            | Both preserved fixture tool schema/flags, tool result flag and thinking request; both relayed argument deltas, thinking and signature deltas, and redacted block. Routed replay preserved the fixture's signed thinking. Native config can strip some incompatible blocks/settings; don't generalize this to a translated or fallback model.                                 | Both emitted tool output in normalized generation content. Use Sampler records for opaque replay, not Langfuse fields.                                                                                                                      | Probe; [native request transform][native-transform].                                                                                                                         |
| On-demand compaction            | Sends top-level `compaction: {type: summarize}` on manual and threshold-triggered calls, expects compact stop and signed block, then replays that block; no threads on compacted history.          | Both delivered directive, compact stop and block/deltas, and preserved a sample signed summary on replay. Native provider allowlist now includes `compaction`; the [1.103.0 blocker](../sampler/docs/anthropic_acceptance.md) did not reproduce. Fake signatures only.                                                                                                       | Both emitted a generation for the compaction request, with usage. Normalized output is insufficient to validate the compact block or its signature.                                                                                         | Probe; [native transform][native-transform].                                                                                                                                 |
| Prompt cache and effort         | 5-minute top-level `cache_control`, `diagnostics.previous_message_id`, stable prefix and top-level effort with in-history effort control; uses provider cache counts in context accounting.        | Both preserved the fields, the previous message ID, and the appended system control in the fixture. Routed added `per-turn-control-2026-07-01` only on the request carrying the control. Repeated request fields in a stub do not prove a cache hit or actual effort.                                                                                                        | Both exported input, output, cache read and cache creation counts. The fixture's 9 uncached + 11 read + 3 created became 23 OTel input tokens. Use native usage and diagnostics for cache analysis.                                         | Probe; [native header generation][native-transform]; [historical direct cache evidence](../sampler/docs/anthropic_acceptance.md#unpadded-staging-cache-reuse).               |
| Version and betas               | `anthropic-version: 2023-06-01`; stable bundle of compaction, per-message effort, thinking binding and message-threads beta tokens from turn one.                                                  | Routed kept the version and all four requested tokens, reordered them and added the effort beta above. Raw kept the supplied value. Both forwarded `x-litellm-session-id` to the fake upstream under these settings; raw also forwarded attribution baggage.                                                                                                                 | Session and native provider headers are separate contracts. Review upstream telemetry disclosure before rollout.                                                                                                                            | Probe; [native transform][native-transform]; [raw endpoint][raw-endpoint]; [#55035](https://github.com/BerriAI/litellm/issues/55035).                                        |
| Message threads                 | Creates and continues using provider message ID, omitting tools/system and sent history on continue. Sampler replays full context after pre-stream rejection and stops threading after compaction. | Both kept create/continue and omitted fields. Routed mapped a provider 404 `thread_not_found` to a 404 `not_found_error` (original type only inside error text); raw kept type and body. Current recovery checks a rejected HTTP status. Verify one full replay and no duplicate provider dispatch across an actual refusal.                                                 | Both logged the received incremental call; prior context is not restored by the collector. Only routed supplied the Langfuse `session.id` in the probe.                                                                                     | Probe; [#50976](https://github.com/BerriAI/litellm/pull/50976); [Sampler continuation](../sampler/docs/provider_continuation.md#anthropic-message-threads).                  |
| Token counting                  | No Messages count endpoint call from Sampler; it derives context size from streamed input/cache usage and uses model limits for its compaction threshold.                                          | Routed `/v1/messages/count_tokens` used the fake provider and returned `litellm_count_source: provider`; it is a separate implementation with local counting paths, and did not forward our Messages beta list. Raw sent the count call through with the headers and returned native JSON.                                                                                   | No generation at either endpoint in the probe; raw's Messages logging parser reported missing `content` on the count response. Don't include count in the Sampler route contract.                                                           | Probe; [endpoint implementation][messages-endpoint].                                                                                                                         |
| Request IDs and rate limits     | Reads `request-id` for success/failure evidence and `Retry-After` for bounded backoff. It does not consume Anthropic quota headers for scheduling.                                                 | Routed streaming success gave both `request-id` and prefixed provider headers, including quota; nonstreaming success gave neither in this probe. Routed HTTP errors lost provider request ID, rate-limit counters and `Retry-After` as headers. Raw kept all of them. `x-litellm-call-id` on both paths is the proxy ID.                                                     | Agentplane attempt metadata correlates with the journal; it does not recover an Anthropic request ID lost on the wire.                                                                                                                      | Probe; [header normalization][response-headers]; [#55490](https://github.com/BerriAI/litellm/pull/55490); [Sampler status errors](../sampler/internal/providerio/errors.go). |
| Errors and retries              | Sampler classifies 429/529, in-band overload, truncation and rejection; it owns the durable attempt and transient retry window.                                                                    | Both returned synthetic 429/529 after one dispatch with retries disabled. Routed wrapped the error and kept status; raw returned the original envelope. Routed code also supports a pre-content SSE retry and router retries/fallbacks. Require one upstream attempt per Sampler attempt with deployed settings, no cross-model fallback and no replay after partial output. | Routed exported generations for the two attempted HTTP failures; raw did not in this probe. Neither path should be assumed to produce a generation for route/key denial.                                                                    | Probe; [error tests][overload-tests]; [retry tests][retry-tests].                                                                                                            |
| Session and attempt attribution | Same intended contract as other delegated HTTP routes. Direct Anthropic has no generation.                                                                                                         | Both accepted the simulated ingress baggage with no changes to the collector configuration.                                                                                                                                                                                                                                                                                  | Routed and raw emitted verified-field-shaped span attributes for Identity name/UID, Session, step, attempt ID/number. Only routed set native `session.id` from `x-litellm-session-id`. Raw did not give equivalent grouping.                | Probe; [current export configuration](../../cluster/cdk8s/litellm/docs/langfuse_tracing.md).                                                                                 |

The probe checks LiteLLM's OTLP output, not persistence in Langfuse. The existing
[`otel` callback and Langfuse mapper](../../cluster/cdk8s/litellm/docs/langfuse_tracing.md)
send a single model-call span as the root to Langfuse. Retain that path and the current
content policy; do not add a second full-prompt export from the Sampler. The span is a
normalized record; the [Agentplane recording ADR](../docs/adr_provider_recording.md)
still governs native evidence.

Pinned documentation: [Messages architecture][native-flow] and [raw pass-through
architecture][raw-flow]. The hosted LiteLLM docs were blocked by the Environment's
egress policy. GitHub issue/PR search also found [#42170](https://github.com/BerriAI/litellm/issues/42170)
for earlier beta-header forwarding failure, [#22946](https://github.com/BerriAI/litellm/issues/22946)
for historical tool order after compaction, and [#60309](https://github.com/BerriAI/litellm/pull/60309)
for a proposed Rust cache-diagnostics path change. These are leads for future repins,
not evidence of failures in the tested release.

## Decision and gaps

1. **Use routed Messages.** It uses the existing named deployment and route authorizations,
   retains native Messages data in the fixture, and gives Session grouping and HTTP attempt
   attribution. Keep Anthropic logic, including compaction and continuation, in the Sampler.
2. **Send the five betas from the first request.** The pinned proxy test verifies the
   constant upstream header. A bounded live Haiku sequence accepted the same bundle
   on thread creation, continuation with an effort change and cache read, and full
   replay of signed thinking. See the [probe record](../sampler/docs/anthropic_haiku_canary.md#beta-bundle-gate).
3. **Defer provider error-header relay.** The Sampler still applies its bounded backoff and
   classifies 429/529, but loses Anthropic's retry hint and support correlation on HTTP errors.
4. **Raw fallback candidate, not a default.** It preserves the bytes and provider error headers.
   To use it, first design an exact method/path, canonical-route admission and model-slug mapping;
   its prefix is a provider API surface, not a deployment alias. Prove denial for ungranted models
   and other paths using a real virtual key, keep the provider key server-side, prevent forwarding
   Agentplane telemetry upstream, and restore native Session grouping and failure spans or get
   agreement on those gaps. Avoid generic path access. If neither transport meets the contract,
   keep staging's routes off. Sampler-side export is a separate coverage choice and does not
   enforce the route grants.

## Proposed PR and rollout order

| PR                                                                                                                                                                                                                                                                                                                                                | Merge and rollout gate                                                                                                                                                                                                                                                                                                                                                                                                 | Rollback                                                                                                                                                                             |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **1. LiteLLM route contract.** Keep the existing catalog IDs; scope any retry, beta, error-header or header-filter changes to the approved Anthropic API lane. Verify no client provider key goes upstream; define what attribution headers may leave the proxy.                                                                                  | Run a pinned mock covering the table and assert one counted upstream dispatch per attempt. Pin any patched LiteLLM reader before relying on its behavior. Do not open staging key access yet.                                                                                                                                                                                                                          | Revert the route-specific config/patch and restore the prior proxy image/config. Check all existing routes still serve and export.                                                   |
| **2. Sampler reader and native transport.** Allow `anthropic_messages` with `agentplane_ingress` in `config.proto`. Reuse the Responses/Chat service-SVID transport and authority checks. Send verified delegation and step/attempt headers for both ordinary calls and compaction; keep the adapter's Anthropic headers, responses and recovery. | Roll out the reader before changing strict YAML. Keep mounting behavior for the existing direct auth mode only where used. Leave the direct staging flag false. Treat any transition as temporary with a dated cleanup gate.                                                                                                                                                                                           | Before activation, revert the reader/image independently. After activation, remove ingress Anthropic settings first and verify strict readers can restart on the remaining YAML.     |
| **3. Canary grants and key.** Review existing Anthropic grantees before enabling the LiteLLM key; choose a limited canary grant/key or an approved grant split if broadening the shared key would activate unintended callers.                                                                                                                    | Put scoped grants in place before enabling the LiteLLM model allowlist. Verify Crossplane key readiness and denials before publishing Sampler settings.                                                                                                                                                                                                                                                                | Revert the allowlist and then the grants after the canary settings are withdrawn and callers have drained or switched.                                                               |
| **4. Canary settings.** Offer Haiku via the existing `llm-ingress` connection, retaining its native capabilities and canonical route ID. Update the system overview with the new traffic.                                                                                                                                                         | Verify rendered and deployed pins; exercise delegation denial, streamed tool and thinking replay after restart, compaction/replay, thread refusal, retries and cancellation through ingress. Obtain explicit approval for a bounded provider check of real signatures, cache across effort change, and thread continuation. Find the generation in Langfuse by Session, step and attempt, and check error diagnostics. | Stop offering the route; drain or explicitly switch active Sessions. Restore the previous settings, leave direct access off, and check Flux health, readiness and an existing route. |
| **5. Expand the settings and docs.** Offer the remaining catalog IDs after checking intended grantees and model retention requirements (including Fable). Update acceptance, continuation, provider recording and operator docs.                                                                                                                  | Apply the same authorization and telemetry checks to the added IDs.                                                                                                                                                                                                                                                                                                                                                    | Restore Haiku-only settings and scope; drain or switch affected Sessions before removing their grant/key access.                                                                     |
| **6. Remove direct staging plumbing.** Remove the disabled generator flag, direct connection, mount, ESO copy and FQDN rule. Preserve direct API test support unless separately retired. No data rewrite.                                                                                                                                         | Check the deployed pins and verify no settings or callers still use the direct path. Check rendered and live absence of the direct credential and egress.                                                                                                                                                                                                                                                              | Revert cleanup with the restored direct flag still off.                                                                                                                              |

Use the [Haiku canary acceptance procedure](../sampler/docs/anthropic_haiku_canary.md) for step 4.

Cluster policy/ESO manifests reach their first real cluster in staging. Check reconciliation,
negative authorization and the image/config combination there; a successful render alone
does not exercise any of those.

## Remaining staging canary checks

- **Langfuse attribution.** Give the checker temporary HTTPS GET access to the Langfuse Public API via
  Agentplane egress, with a dedicated Basic-auth key pair for `langfuse-litellm-project`. Limit egress to
  the trace and observation reads. Look up the existing [Sampler canary turn](../sampler/docs/anthropic_haiku_canary.md)
  and verify the Identity UID, Session, step, and attempt on the generation. The Environment calls
  should carry only their verified Identity, with no Sampler Session or attempt. No new provider call is needed.
- **Live denial.** Have an existing staging Environment without the Haiku route grant send one native
  Messages request through staging ingress before making another paid call. Expect HTTP 403 before dispatch to LiteLLM. The live
  `public-coder` binding includes `llm-routes-haiku-canary`, so it cannot serve as the denied caller.
- **Compaction across a Sampler restart.** Propose a temporary staging-only Sampler model alias for one
  disposable Session. Grant that selection only to the canary Identity. Keep `provider_model` on the
  existing Haiku route through `llm-ingress`, set the alias's `auto_compact_tokens` to 12,500, and cap
  both sampling and compaction output at 512 tokens. Leave the shared 900,000-token Haiku threshold
  unchanged. The staging Sampler has no authorized manual compaction caller.

  Seed the Session with a synthetic label and enough synthetic text to cross the threshold in one short
  turn. The earlier canary turn used about 11,500 context tokens before adding the seed. Check usage before
  sending the second input, then wait for one successful `KIND_COMPACTION` result and the turn to settle.
  Verify the resulting context is below the threshold. Recycle the serving Sampler replica gracefully
  while the test Session is idle, then send one short follow-up. Confirm a new runtime served it, the
  retained History still shows compaction, the signed block was replayed unchanged, and the label survived.

  The expected path makes four provider calls. To enforce four attempts, run on an isolated canary Sampler
  with `provider_retry_window: 0s` and `provider_attempt_budget: 1`, and keep LiteLLM's single-attempt route.
  Stop on any failed check. Close the Session before withdrawing the alias and its grant. No staging change
  is part of this proposal.

## Unscheduled follow-up: relay Anthropic error headers

Have routed Messages return Anthropic's own `request-id` and `Retry-After` on upstream
HTTP errors, with provider and LiteLLM request IDs kept distinct. Prefer an upstream
change or a narrow proxy patch. Exit evidence: a pinned fake Anthropic 429/529 response
survives LiteLLM and ingress with both original header values; the Sampler records the
provider ID and applies the hint within its configured backoff cap. Do not parse the ID
out of the error message or label the proxy call ID as Anthropic's.

[native-flow]: https://github.com/BerriAI/litellm/blob/v1.114.2/litellm/llms/anthropic/messages/architecture.md
[raw-flow]: https://github.com/BerriAI/litellm/blob/v1.114.2/litellm/proxy/pass_through_endpoints/architecture.md
[native-transform]: https://github.com/BerriAI/litellm/blob/v1.114.2/litellm/llms/anthropic/messages/native/transformation.py
[native-sse]: https://github.com/BerriAI/litellm/blob/v1.114.2/litellm/llms/anthropic/messages/native/streaming_iterator.py
[raw-endpoint]: https://github.com/BerriAI/litellm/blob/v1.114.2/litellm/proxy/pass_through_endpoints/llm_passthrough_endpoints.py
[messages-endpoint]: https://github.com/BerriAI/litellm/blob/v1.114.2/litellm/proxy/anthropic_endpoints/endpoints.py
[response-headers]: https://github.com/BerriAI/litellm/blob/v1.114.2/litellm/litellm_core_utils/core_helpers.py
[overload-tests]: https://github.com/BerriAI/litellm/blob/v1.114.2/tests/integration/messages_endpoint/providers/anthropic/test_anthropic_messages_overloaded_wire.py
[retry-tests]: https://github.com/BerriAI/litellm/blob/v1.114.2/tests/integration/messages_endpoint/providers/anthropic/test_anthropic_messages_pre_content_retry_wire.py
