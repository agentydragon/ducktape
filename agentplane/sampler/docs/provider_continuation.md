# Incremental provider requests

[Sampler contract](../SPEC.md#provider-continuation) · [Prefix comparison](../internal/continuation/continuation.go) · [Staging settings](../../../cluster/cdk8s/agentplane/staging.py) · [Open checks](../plans/incremental_input.md)

Continuation reduces request bytes and may improve latency. The Sampler retains full local
context for recovery. A wire delta alone cannot establish lower token usage or storage.

## Responses

| Staging route                 | Continuation                | Provider state                                                                                                             |
| ----------------------------- | --------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| Direct OpenAI API via LiteLLM | HTTP `previous_response_id` | `store: true`, [30-day retention and full-chain billing](https://developers.openai.com/api/docs/guides/conversation-state) |
| ChatGPT subscription          | WebSocket `response.create` | `store: false`, latest response on the socket                                                                              |

[CLIProxyAPI v8.1.27 base](../../../third_party/cli_proxy_api/README.md) forces `store: false`
in `internal/translator/codex/openai/responses/codex_openai-responses_request.go`.
Its HTTP executor drops `previous_response_id` (`internal/runtime/executor/codex_executor_execute.go`).
Whether the backend itself rejects storage remains unknown.

### WebSocket path

1. Sampler reads between calls to answer LiteLLM's 20 s pings. [LLM ingress](../../llm_ingress/README.md#responses-websockets)
   binds one delegation and Session at handshake. It rejects step or attempt headers.
2. LiteLLM 1.114.2 forwards provider auth upstream. Send the Responses Lite flag in Codex
   `client_metadata`. A 1.112.1 mock relayed deltas but dropped Lite and exclusion headers.
3. CLIProxyAPI pins an account per client socket and continues on that account's upstream socket
   (`sdk/api/handlers/openai/openai_responses_websocket.go`, `responsesWebsocketNativePassthroughAllowed`).
   Frame metadata and interrupt acknowledgement still need [end-to-end checks](../plans/incremental_input.md#routes).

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
Only HTTP generations carry step and attempt IDs.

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
`message-threads-2026-08-12` · Direct API only. No LiteLLM or Langfuse generation.
[Optional export](../plans/anthropic.md#optional-langfuse-export) would read retained exchanges.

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
