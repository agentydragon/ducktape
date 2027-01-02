# Incremental provider requests

[Sampler contract](../SPEC.md#provider-continuation) · [Prefix comparison](../internal/continuation/continuation.go) · [Staging settings](../../../cluster/cdk8s/agentplane/staging.py) · [Open design follow-ups](../plans/incremental_input.md)

Continuation reduces request bytes and may improve latency. The Sampler retains full local
context for recovery. A wire delta alone cannot establish lower token usage or storage.

## Responses

| Staging route                 | Continuation                | Provider state                                                                                                             |
| ----------------------------- | --------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| Direct OpenAI API via LiteLLM | WebSocket `response.create` | `store: true`, [30-day retention and full-chain billing](https://developers.openai.com/api/docs/guides/conversation-state) |
| ChatGPT subscription          | WebSocket `response.create` | `store: false`, latest response on the socket                                                                              |

[CLIProxyAPI v8.1.41](../../../third_party/cli_proxy_api/README.md) forces `store: false`
in `internal/translator/codex/openai/responses/codex_openai-responses_request.go`.
Its HTTP executor drops `previous_response_id` (`internal/runtime/executor/codex_executor_execute.go`).
Whether the backend itself rejects storage remains unknown.

### WebSocket path

1. Sampler reads between calls to answer LiteLLM's 20 s pings. [LLM ingress](../../llm_ingress/README.md#responses-websockets)
   binds one delegation and Session at handshake. It rejects step or attempt headers.
2. LiteLLM 1.114.2 forwards provider auth upstream. Send the Responses Lite flag in Codex
   `client_metadata`. A 1.112.1 mock relayed deltas but dropped Lite and exclusion headers.
3. For subscription routes, CLIProxyAPI pins an account per client socket and continues on that account's upstream socket
   (`sdk/api/handlers/openai/openai_responses_websocket.go`, `responsesWebsocketNativePassthroughAllowed`).
   See the [verification record](#continuation-checks--2027-01-01) for the boundary of the proxy evidence.
   The direct API routes go from LiteLLM to OpenAI without CLIProxyAPI. With either route, the Sampler
   starts with full context on a new socket. Compaction and the fallback after a failed handshake use HTTP.

**Tracing.** Operator decision, 2026-12-18. Group Langfuse generations by Session
(`x-litellm-session-id`, `integrations/otel/model/metadata.py:caller_session_id`).
Keep only received input per call, including continued HTTP calls. Read generations in order.
OTel omits `previous_response_id`. No second export of full prompts.

LiteLLM 1.114.2 logs each frame's input as a separate call
(`responses/streaming_iterator.py:_start_turn`, `_logged_input_items`).
The handshake fixes `session_id` and spend metadata
(`proxy/response_api_endpoints/endpoints.py:_SOCKET_ATTRIBUTION_METADATA_FIELDS`).
Handshake `baggage` would repeat the first step and attempt. Frame `metadata` never reaches
`integrations/otel/model/baggage.py:promoted_metadata` because
`litellm_core_utils/litellm_logging.py:copy_for_new_call` copies connection parameters.
Only HTTP generations carry step and attempt IDs. Direct API sampling over a WebSocket still
groups generations under the Session in Langfuse, but you cannot match a generation to its
Sampler step or retry attempt from Langfuse metadata.

### Subscription continuation on staging

- Before idle reads, Luna Session `817d2644` lost both calls after 36–41 s idle.
- December 19, 2026. History showed `chatgpt-sub/oai-responses/gpt-6.3-astra` continuing
  the preceding completed response across tools, omitting 195 input items. Langfuse grouped
  45 generations under one Session. First input 132 items, next 44 one or two each.
  All reported usage, none flagged errors. Operator accepted Astra for the shared path.
- [Subscription rollout](https://github.com/agentydragon/ducktape/pull/26743),
  December 19 22:35 to December 20 02:55 UTC. Only Astra 6.3 carried traffic.
  `sampler_provider_continuations_total` counted 4,711 continued, 29 full, 3 lost.
  All losses fell 1–5 min after the 22:47 ingress rollout closed sockets.

### Codex and OpenAI reference

Codex `rust-v0.171.0` ([test pin](../../env/native/docs/protocol_roster.md#codex-app-server-test-pin-01710)):

- `core/src/client.rs` (`build_responses_request`, `build_websocket_headers`) sets
  `store: false` and negotiates `OpenAI-Beta: responses_websockets=2026-02-06` on
  `wss://<base>/responses`. HTTP 426 selects full HTTP for the Session
  (`codex-api/src/common.rs:ResponsesApiRequest` lacks the previous ID).
- `get_incremental_items` and `responses_request_properties_mismatch` require unchanged
  non-input fields and a prefix matching previous input plus output. Ignore internal metadata.
  A late tool-result edit forces full input on the same socket. Turns reuse the socket.
  Retry `previous_response_not_found` or `websocket_connection_limit_reached` in full
  (`codex-api/src/endpoint/responses_websocket.rs`).
- Handshake carries Session and thread. Frame `client_metadata` carries `session_id`,
  `thread_id`, `turn_id`, `x-codex-turn-state`, `ws_request_header_traceparent`,
  `ws_request_header_tracestate` and `ws_request_header_x_openai_internal_codex_responses_lite`.

[API guide](https://developers.openai.com/api/docs/guides/websocket-mode) · Separate from
subscription behavior. Latest response per FIFO `stream_id` lane, up to 16 concurrent
responses, forks from completed responses. `generate: false` prepares state. A 4xx or 5xx
on continuation evicts the ID. Closing the socket (60 min maximum) drops the cache.
Only stored responses may reload on a miss. Native support in `openai-go` v3.111.0.

## Anthropic message threads

[Claude API beta](https://platform.claude.com/docs/en/build-with-claude/message-threads)
`message-threads-2026-08-12` · Uses the Anthropic organization API. Direct Sampler calls bypass
LiteLLM and Langfuse; the [staging ingress canary](anthropic_haiku_canary.md) has stored Langfuse
attribution. [Optional export](../plans/anthropic.md#optional-langfuse-export) would read retained exchanges.

- Append once per response. Omit `system` and `tools` entirely on continue, even null fails.
  Keep model, tool choice, thinking, context management, output config, top-level cache
  control and beta set fixed. Provider permits changes to `max_tokens`, `stream` and
  `metadata`. Sampler compares more strictly.
- Budget 5 min since last stored response. Encrypted in memory up to 1 h after last use,
  ineligible for zero data retention. No read, list or delete API. Pricing, rate limits
  and prompt caching unchanged. Fable 5.2 separately requires 30-day retention.
- Truncated tool calls at `max_tokens`, fallback models and threshold compaction leave
  no continuable response. HTTP 404 `thread_not_found`, or 400 `thread_already_continued`,
  `thread_continue_in_flight`, `thread_fingerprint_mismatch` or `thread_unsupported_request`
  precede inference. Recreate in full. After stream loss, create on the next call.
- On-demand compaction or a signed summary with a thread gives 400. Keep on-demand
  compaction and end threading at first compaction (operator decision, December 18).
  Provider alternatives restricted to `compact_20260112` with `pause_after_compaction: true`
  and no instructions, or `clear_thinking_20251015` with `keep: "all"`.

## Continuation checks — 2027-01-01

The two authorized live targets ran once each on devel `796399ba9`. Neither the
route catalog nor the test credentials changed.

| Check                                    | Result and evidence                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| ---------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Responses stored HTTP                    | [Failed](https://app.buildbuddy.io/invocation/86676932-8a58-4bc4-b99b-cc8b45a25fd9). The full-context subscription case passed nested tool execution, recall and the one-call-per-sampling-intent assertions. LiteLLM denied the stored case's first request with HTTP 403 `key_model_access_denied`; the chain, stored tool recall, and per-sampling-call count could not be observed on that route.                                                                                                                                                                        |
| Responses retention                      | On the direct OpenAI API, `store: true` keeps response application state for 30 days by default, and previous input in the chain is billed again. This does not imply reduced token usage or that a subscription account stores responses. See the [OpenAI retention guide](https://developers.openai.com/api/docs/guides/conversation-state).                                                                                                                                                                                                                               |
| Subscription WebSocket `client_metadata` | The pinned [CLIProxyAPI handler](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.41/sdk/api/handlers/openai/openai_responses_websocket.go#L1042) forwards the incoming native frame on its pinned account's WebSocket. The fake Sampler peer sees the Lite flag. Historical staging evidence shows continuation, not the exact metadata frame received by the backend.                                                                                                                                                                                                |
| Subscription WebSocket interrupt         | The pinned [executor](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.41/internal/runtime/executor/codex_websockets_executor.go#L212) sends the control frame on the active backend socket. [Fake providers](https://app.buildbuddy.io/invocation/aa236a43-ee13-4014-91eb-9ad2b17b42e5) verify that the Sampler recognizes `response.interrupt.accepted`; [ingress tests](https://app.buildbuddy.io/invocation/be02d333-6c71-4b2f-a09c-34200f471e9d) verify control frame relay. Receipt of that acknowledgement through the deployed proxy chain remains unobserved. |
| Subscription WebSocket recovery          | [Fake provider passed](https://app.buildbuddy.io/invocation/be02d333-6c71-4b2f-a09c-34200f471e9d): after an idle disconnect, a replacement socket received the full context with one prior tool call and its result. A shell marker proved the tool ran once across two sockets and three requests. The staging counter records losses, not individual tool execution.                                                                                                                                                                                                       |
| Responses request bytes and usage        | See the matched fake HTTP measurement below. For subscription traffic, CLIProxyAPI's upstream WebSocket is the blind spot: ingress and Langfuse see earlier copies, and the counter counts requests by outcome, not bytes. Staging generations report usage but lack a paired full replay. The stored API case ended before inference. The [test key's catalog lane](../../../model_catalog/policies.py) admits the subscription alias rather than the requested direct API alias.                                                                                           |
| Direct API WebSocket latency             | No matched HTTP comparison was run. The [2027-01-02 staging probe](#direct-api-websocket-probe--2027-01-02) checked completion and continuation, not latency. WebSocket Langfuse generations retain Session grouping and omit step and attempt attribution.                                                                                                                                                                                                                                                                                                                  |
| Anthropic live thread                    | [Failed before provider traffic](https://app.buildbuddy.io/invocation/5beb7e0e-26a5-4068-b486-0364ba647be5). `ANTHROPIC_API_KEY` was absent in the test worker. The [deployed secret sync](../../../cluster/cdk8s/litellm/buildbuddy_crossplane.py) declares the OpenAI test credential only.                                                                                                                                                                                                                                                                                |
| Anthropic tool thread bytes and pairing  | See the matched fake Messages measurements below. In the signed-thinking tool fixture, continuation omits the prior assistant block and sends the matching tool result; the full request retains both. The [staging ingress exchange](#staging-ingress-checks--2027-01-01) verified tool pairing with no signed thinking in those responses.                                                                                                                                                                                                                                 |
| Anthropic lost thread                    | A fake provider refuses one continued request with HTTP 404 `thread_not_found`. Its next request is a full thread create with system and all retained messages, inside the same Sampler attempt.                                                                                                                                                                                                                                                                                                                                                                             |
| Anthropic unthreaded compaction          | [Staging evidence](anthropic_haiku_canary.md#staging-compaction-and-replay-evidence--2026-12-31) verifies signed provider compaction and replay with tool pairing. The fake provider codec fixture separately verifies that a signed compaction block prevents opening a thread.                                                                                                                                                                                                                                                                                             |

The [fake endpoint checks](https://app.buildbuddy.io/invocation/aa236a43-ee13-4014-91eb-9ad2b17b42e5)
measure JSON request bodies before transport compression. The full and continued requests use
the same retained context. Synthetic usage does not measure billing or provider cache savings.

| Matched fixture                                                       | Full bytes | Continued bytes |
| --------------------------------------------------------------------- | ---------: | --------------: |
| Responses HTTP, refusal then full replay                              |     32,715 |          22,573 |
| Messages HTTP, lost thread then full thread create                    |     31,234 |             394 |
| Messages codec, signed-thinking assistant tool call and paired result |        598 |             328 |

**Authorization and attribution.** The BuildBuddy Responses target calls LiteLLM with its
test key, without Agentplane delegation. A denied request does not verify a provider
generation. The direct Anthropic target would also bypass ingress and Langfuse. On staging,
ingress checks the delegated Identity's route grant. WebSockets associate the generation with
the Identity and Session at handshake; HTTP can also carry the step and attempt. The
[staging Anthropic observations](anthropic_haiku_canary.md#staging-langfuse-attribution--2027-01-01)
verify those stored fields.

## Staging ingress checks — 2027-01-01

Both checks used the existing `public-coder` Environment Identity grant, with no
changes to the route catalog, credentials, or grants.

- **Messages:** Action `e2572786-3fa4-4642-b916-cca535f598e6` (cursors 1445–1448)
  got a streamed `tool_use` and continued with its matching `tool_result`.
  The provider recalled the result, and the probe executed the tool once.
  Requests `req_011Cib3Wysm9A19M4x6XLYF9` and `req_011Cib3X2u5VRb8Kr8cHH43Z`
  reported 435/31 and 482/13 input/output tokens, respectively, with no cache
  read or write. The continued body was 547 bytes; a constructed full replay
  was 1,072 bytes and was not sent. Neither response emitted signed thinking.
  An initial request (`req_011Cib3RkE5qJiqJgsuiwJeu`, Action
  `6b5a5ba1-b570-4a35-a273-4975600c6504`) got a tool call, but the
  probe rejected an empty streamed input delta before continuation. A fake
  SSE case reproduced the parser error and verified the correction before the
  successful run.
- **Stored Responses:** Action `29ac0959-5e8f-44d6-bf84-198c3df4f303` (cursors
  1431–1434) sent one stored request. It received HTTP 429 from the LiteLLM path
  (request `req_afbaa3bffe9c4eddb03dd3cf846b2f8a`, LiteLLM call
  `aab66ae5-b332-40ee-8918-1ef1cc8227f6`). No stored response ID or usage
  was available, and the probe made no retry.

## Direct API WebSocket probe — 2027-01-02

Five test-only requests went through the existing public-coder workload route to staging LLM
ingress, LiteLLM, and the direct OpenAI API. Each direct alias (Astra 6.2, Sol 6.2, Terra 6.1,
and Luna 6) completed a stored Responses Lite request. A second request on Luna's socket sent
only a new user message and `previous_response_id` in addition to the unchanged request fields.
The provider recalled a synthetic marker from the first message without a full replay.

### Direct API WebSocket interrupt

At 03:02 UTC, one stored Responses Lite request to `openai/oai-responses/gpt-6-luna`
went through staging LLM ingress and LiteLLM. After the first text delta, the probe sent
the Sampler's interrupt frame with the response ID it had received:

```json
{
  "mode": "discard_partial_items",
  "response_id": "resp_bGl0ZWxsbTpjdXN0b21fbGxtX3Byb3ZpZGVyOm9wZW5haTttb2RlbF9pZDoyMzZkOTEwNjNkYzI5MzMxZmQ1NThjYmJlNzg4M2E0MDZkY2FjNGFmZjFmNmQ1ODFkMzMxMmE2NzFlOWRkY2QxO3Jlc3BvbnNlX2lkOnJlc3BfMDlkODM4OWI0MjU2NDI1MzAwNmIzODY4YWJiYmNjODdkMjk5NDRkODNiY2RkZTZmZmU=",
  "type": "response.interrupt"
}
```

The route answered 66 ms later with this error, without a `response.interrupt.accepted`:

```json
{
  "type": "error",
  "error": {
    "message": "The experimental native turn lane cannot accept stateful WebSocket messages while a native turn is running. Start a new independent response.create turn instead.",
    "type": "invalid_request_error",
    "param": null,
    "code": "unsupported_native_inflight_message"
  }
}
```

The client trace does not independently identify which hop generated the error. The probe
kept reading for over 90 seconds, but received no terminal event or usage for that response.
That leaves upstream cancellation and token usage unknown, including what happens when the
Sampler closes its socket. The Sampler closes the socket on this error and sends full
retained context on its next request; the probe did not send a replacement request.

### Direct API and subscription WebSocket steer

On January 2, 2027, at 07:36–07:39 UTC, the probe opened a fresh
`/v1/responses` WebSocket through staging LLM ingress for each trial. Both
ready ingress Pods ran `devel-20270102073201-76ee863`, built from
[`76ee863`](https://github.com/agentydragon/ducktape/commit/76ee86367c9053cd8b9a34ceb443303eba1dd5b0),
which contains the [steer relay](https://github.com/agentydragon/ducktape/pull/30249).
LiteLLM ran `devel-20270102072505-76ee863` (1.116.0), and CLIProxyAPI ran
`devel-20261230092531-d7f41a3` with `upstream.codex.response-steering` unset (off).

Each trial sent `response.create` with a synthetic list task, then immediately
sent `{"type":"response.steer","previous_response_id":ID,"input":[…]}` on
`response.created`. The new input asked for an exact synthetic marker.
The direct route was `openai/oai-responses/gpt-6-luna` with `store: true` and a
384-token output cap; the subscription route was
`chatgpt-sub/oai-responses/gpt-6-luna` with `store: false`. All sockets
upgraded with HTTP 101. Times below are relative to sending steer; usage is
input / output / total tokens.

| Trial                   | Steer event                                                               | Original response                                                       | Continuation                                                            |
| ----------------------- | ------------------------------------------------------------------------- | ----------------------------------------------------------------------- | ----------------------------------------------------------------------- |
| Direct 1, echoed ID     | `response.steer.failed`, `response_not_found` at +61 ms                   | `response.incomplete`, `max_output_tokens` at +3,868 ms; 36 / 384 / 420 | No continuation or usage observed                                       |
| Direct 2, echoed ID     | `response.steer.failed`, `response_not_found` at +96 ms                   | `response.incomplete`, `max_output_tokens` at +3,464 ms; 36 / 384 / 420 | No continuation or usage observed                                       |
| Direct 3, provider ID   | `response.steer.accepted` at +92 ms                                       | `response.incomplete`, `steered` at +1,777 ms; 36 / 20 / 56             | New response completed at +2,515 ms with the exact marker; 83 / 12 / 95 |
| Subscription, echoed ID | `error` frame at +10,174 ms, status 400, `invalid_request_error`, no code | `response.completed` at +10,166 ms; 36 / 570 / 606                      | No continuation, usage, or close frame observed                         |

On the direct route, both echoed IDs were LiteLLM wrappers. The third trial
changed only the form of the target ID: it used the provider ID inside the
wrapper returned for that trial's own response, on the same socket. The result
isolates an ID translation gap: LiteLLM's
[`_wrap_response_event`](https://github.com/BerriAI/litellm/blob/v1.116.0/litellm/responses/streaming_iterator.py#L3435-L3447)
wraps the outgoing ID, while
[`_mask_response_create`](https://github.com/BerriAI/litellm/blob/v1.116.0/litellm/responses/streaming_iterator.py#L3558-L3575)
restores wrapped IDs only for `response.create` and forwards steer unchanged.
OpenAI refused the wrapped ID with “The target response is not available on
this connection.” It accepted the provider ID. None of the steer trials
returned the interrupt probe's `unsupported_native_inflight_message`; the
steer results do not attribute that earlier error. LiteLLM's
[`_rust_responses_websocket_enabled`](https://github.com/BerriAI/litellm/blob/v1.116.0/litellm/llms/custom_httpx/llm_http_handler.py#L407-L415)
consults the [route catalog](https://github.com/BerriAI/litellm/blob/v1.116.0/litellm/rust_bridge/catalog.py#L216-L217),
which selects Python for Responses in both 1.114.2 and 1.116.0.

With steering off, subscription CLIProxyAPI returned
“unsupported websocket request type: response.steer” after finishing the
original response. That matches the pinned
[`response.steer` rejection test](https://github.com/agentydragon/CLIProxyAPI/blob/b47b28a6df58dd9528c64284c71430ac4f80b09b/sdk/api/handlers/openai/openai_responses_steering_test.go#L17-L36).
The provider-ID control is probe evidence; it is not a proposed client
contract. No Sampler or provider settings changed for the trials.
