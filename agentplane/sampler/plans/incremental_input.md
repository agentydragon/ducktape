# Incremental provider input

Goal: a route can send only what was added since the provider's previous response, the way Codex
does, instead of the full context on every call. Route setting; default stays full HTTP.

- **Responses:** implemented [`responses.store`](../config.proto) and HTTP continuation for stored
  routes (`responses.continuation`, [SPEC](../SPEC.md)). Remaining: staging opt-in and the WebSocket
  transport.
- **Anthropic Messages:** [message threads](#anthropic-message-threads). Not started.

## Responses

### What Codex does

Codex `rust-v0.171.0` (the `agentplane_codex_cli_linux_x64` pin):

- **WebSocket only.** HTTP always sends the full input and has no `previous_response_id`
  field (`codex-api/src/common.rs` `ResponsesApiRequest`). WebSocket sends `response.create`
  frames to `wss://<base>/responses` with `OpenAI-Beta: responses_websockets=2026-02-06`
  (`core/src/client.rs` `build_websocket_headers`). Falls back to HTTP for the Session on
  HTTP 426.
- **`store: false` always** (`build_responses_request`). Continuation relies on the
  connection-local cache of the latest response.
- **Delta rule** (`get_incremental_items`, `responses_request_properties_mismatch`): send
  `previous_response_id` plus the remaining items only if every non-input field is unchanged
  and the new input starts with the previous input followed by the previous response's output
  items. Any mismatch sends the full input on the same socket. Internal metadata is ignored in
  the comparison; a late tool-result update counts as a mismatch.
- **Recovery** (`codex-api/src/endpoint/responses_websocket.rs`): `previous_response_not_found`
  and `websocket_connection_limit_reached` (60 min) are retryable; the retry is a full request.
  A new turn reuses the cached socket and last response.
- **Per-request metadata** rides in the frame's `client_metadata`, since WebSocket messages have
  no headers: `session_id`, `thread_id`, `turn_id`, `x-codex-turn-state`, and header stand-ins
  `ws_request_header_traceparent`, `ws_request_header_tracestate`,
  `ws_request_header_x_openai_internal_codex_responses_lite`. Handshake headers carry the
  session and thread.

[OpenAI's WebSocket mode guide](https://developers.openai.com/api/docs/guides/websocket-mode)
documents the mode for the OpenAI API; the ChatGPT subscription backend is documented only by Codex's
source. The cache keeps the latest response per lane, in memory only; with `store: false` an
uncached ID returns `previous_response_not_found`, with `store: true` the service may load it from
stored state; a 4xx or 5xx on a continuation evicts the ID; a closed connection loses the cache;
connections last up to 60 minutes. One connection runs up to 16 responses at once on named
`stream_id` lanes (FIFO within a lane), and a new lane can fork from a completed response.
`generate: false` prepares state without output. OpenAI reports up to about 40% faster end-to-end
runs with 20+ tool calls. `openai-go` v3.111.0 supports the mode natively. The guide shows no
per-frame metadata field. [Conversation state](https://developers.openai.com/api/docs/guides/conversation-state):
HTTP `previous_response_id` needs `store: true` (30-day retention), and the whole chain is
billed as input either way. **The saving is request bytes and latency, not tokens.**

### Routes

| Route                           | Incremental path                                                                                                            |
| ------------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| Direct OpenAI API (via LiteLLM) | HTTP with `store: true` + `previous_response_id`; later WebSocket for latency, with any `store`                             |
| ChatGPT subscription (Codex)    | WebSocket only: CLIProxyAPI forces `store: false` on every Codex request and its HTTP executor drops `previous_response_id` |
| Third-party standard Responses  | None until a provider documents support                                                                                     |

CLIProxyAPI v8.1.27 (our fork's base; its patches leave request bodies alone): the Responses-to-Codex
translator sets `store: false` as a required field
(`internal/translator/codex/openai/responses/codex_openai-responses_request.go`), copying the Codex CLI, which
hardcodes it (`core/src/client.rs`). Neither says whether the backend rejects `true`. The HTTP executor deletes
`previous_response_id` (`internal/runtime/executor/codex_executor_execute.go`).

### WebSocket setting and rule

`RESPONSES_CONTINUATION_WEBSOCKET` (proposed) for `models.<route>.responses.continuation`: one provider WebSocket
per resident Session, `store` as configured. It reuses the HTTP continuation rule
([`Continuation`](../providers/responses/continuation.go)) and attempt record
(`protocol.ProviderRequestContinuation`). Over WebSocket, `previous_response_not_found` arrives as an error event
on the socket, not an HTTP status.

### WebSocket path

**Model:** a provider call stays one request and its response: one `response.create` frame and its events
through `response.completed`. The socket is transport, like a pooled HTTP connection: the resident Session's
driver owns it outside any attempt, and one call runs on it at a time. A refused handshake counts as a refusal
before the stream (one full resend); a socket lost during a call follows the dispatched-request rules for a
transport loss, and the next call opens a new socket and sends in full. LiteLLM already logs each frame as its own
call, so the pairing holds in Langfuse too.

Every hop needs work:

1. **Sampler:** WebSocket client per Session and connection; reconnect before the 60-minute
   limit or on loss, then send full; `response.interrupt` for turn interrupts (Codex
   `responses_websocket.rs`).
2. **LLM ingress:** today it deletes `Upgrade` (`internal/server/server.go`). It needs to
   authenticate the handshake (SVID + delegation), stamp the Session attribution headers on the
   upstream handshake, and relay frames. Step and attempt IDs cannot be headers: the sampler
   sends them per frame and the ingress validates and rewrites them into LiteLLM's per-turn
   `metadata`, mirroring `providerCallHeaders`.
3. **LiteLLM 1.112.1:** has native Responses WebSocket mode
   (`proxy/response_api_endpoints/endpoints.py`, `responses/streaming_iterator.py`). Each
   `response.create` becomes its own logged call with the frame as input; socket attribution
   (`session_id`, spend metadata) comes from the handshake. Its upstream handshake sends only
   provider auth headers, so the Responses Lite flag must travel as Codex's
   `client_metadata` key, not a header. An earlier mock test (LiteLLM 1.112.1) relayed
   incremental input and dropped the Lite and exclusion headers. Each turn copies the
   connection's logging object (`responses/streaming_iterator.py` `_start_turn`), so it keeps the
   handshake's `session_id`, which frames cannot override
   (`proxy/response_api_endpoints/endpoints.py` `_SOCKET_ATTRIBUTION_METADATA_FIELDS`). Handshake
   `baggage` would stamp the first frame's step and attempt on every turn; the exporter promotes
   allowlisted keys from each call's metadata (`integrations/otel/model/baggage.py`
   `promoted_metadata`), so the ingress writes them into each frame's metadata instead. Unverified:
   that frame metadata reaches the turn's exported attributes. A turn's logged input is only the
   user-role text in its frame (`_logged_user_messages`); tool calls, tool results and developer
   messages do not reach Langfuse over WebSocket.
4. **CLIProxyAPI:** its WebSocket handler pins one account per client socket and passes a
   continuation through only to that account's upstream socket
   (`sdk/api/handlers/openai/openai_responses_websocket.go`, `responsesWebsocketNativePassthroughAllowed`),
   so a continuation never crosses accounts. Unverified: that it forwards `client_metadata`.

#### Lanes and forks

Not in the first cut: one socket per resident Session, one default lane. OpenAI's named `stream_id` lanes
could later carry a fork of the Session's last response, such as background compaction or a side call, while
the main lane continues. Sharing one socket between Sessions would save connections but loses attribution:
LiteLLM takes `session_id` from the handshake and the ingress authenticates one delegation per socket.
Whether LiteLLM 1.112.1 relays `stream_id` is unverified. DAG: `SAMPLER_RESPONSES_WS_LANES`.

### Langfuse and attribution

LiteLLM exports one Langfuse generation per call, HTTP or WebSocket turn, with the request's
`input` as received (`litellm/utils.py` `function_setup`). A continued call's generation therefore
shows only the new items; the OTel exporter does not export `previous_response_id`
(`litellm/integrations/otel/`). Generations join the Agentplane Session through
`x-litellm-session-id` (`integrations/otel/model/metadata.py` `caller_session_id`), so the
Session's generations in order hold the whole prompt. Session, Identity and (over HTTP)
step/attempt attribution are unchanged. Decided (operator, 2026-12-18): new items only, grouped by
Session; no [sampler-side export](anthropic.md#optional-langfuse-export) of full prompts.

### Responses order

1. Opt the direct OpenAI API routes in on staging; compare request bytes and LiteLLM's logged input.
2. WebSocket design review (attribution per frame, ingress relay), then sampler client, ingress
   relay and LiteLLM route config. Exit: a fake upstream behind real ingress and LiteLLM sees
   only new items, with Session and step attribution on each logged turn.
3. Subscription route check once quota allows: CLIProxyAPI forwarding and the Lite flag.

## Anthropic message threads

Messages is stateless; its equivalent of `previous_response_id` is the
[message threads beta](https://platform.claude.com/docs/en/build-with-claude/message-threads)
(`anthropic-beta: message-threads-2026-08-12`, on the Claude API, not Bedrock or Vertex). The first
request adds `"thread": {"type": "create"}` to the full request. Each later request sends
`"thread": {"type": "continue", "previous_message_id": "<previous response id>"}` and only the
messages after the previous response, without `system` and `tools` (a 400 even as `null`). The
previous response itself is not sent again.

Provider rules that shape the sampler side:

- **Fixed fields:** `model`, `tool_choice`, `thinking`, `context_management`, `output_config`,
  top-level `cache_control` and the set of betas must match the create request, or the request
  fails with `thread_fingerprint_mismatch`. `max_tokens`, `stream`, `metadata` and fields the page
  does not name may change per request.
- **Lifetime:** plan for 5 minutes after the last stored response, at most 1 hour; no API reads,
  lists or deletes a thread. Each response ID can be continued once; threads are append-only.
- **Not stored:** a response ending in a tool call cut off by `max_tokens`, a fallback model's
  response, a threshold-compaction response. The next continue returns 404.
- **Errors before the model runs:** 404 `thread_not_found`; 400 `thread_already_continued`,
  `thread_continue_in_flight`, `thread_fingerprint_mismatch`, `thread_unsupported_request`. No tokens
  are used and the thread is unchanged; the documented recovery is a full create request.
- **Unsupported:** on-demand compaction. A request with `thread` that sets `compaction` or carries a
  signed `compaction` block is a 400. Threshold compaction only as `compact_20260112` with
  `pause_after_compaction: true` and no `instructions`; context editing only
  `clear_thinking_20251015` with `keep: "all"`.
- **Cost and retention:** price, rate limits and prompt caching are unchanged; the saving is request
  size and time to first token. Not ZDR eligible: held in memory, encrypted, deleted at most 1 hour
  after last use. Staging already runs `claude-fable-5-2`, which requires 30-day retention.

### Sampler fit

Same call model as the Responses HTTP continuation: per resident Session, the driver keeps the last
call's request digest and response ID. A call continues only if `system`, `tools` and every fixed
field are unchanged and its messages are the previous messages, the previous response, then new
messages; otherwise it creates. Share [`Continuation`](../providers/responses/continuation.go) and
`protocol.ProviderRequestContinuation` rather than copying them.

- **Setting:** `anthropic.message_threads` (proposed, bool) beside `per_message_effort`.
- **Recovery:** any `thread_*` error resends in full in the same attempt, like a refused Responses
  continuation. After a lost stream, the next call creates; it never retries the continue.
- **Diagnostics:** `diagnostics.previous_message_id` already carries the previous response ID
  ([`PreviousMessageID`](../providers/anthropic/anthropic.go)).
- **Compaction:** staging Anthropic routes use on-demand compaction, whose signed block stays in the
  Session's context, so no later create can carry a thread. Decided (operator, 2026-12-18): thread
  until a Session's first compaction, then send in full; compaction requests themselves are unthreaded.
  Not chosen: threshold compaction on thread routes, which would replace the sampler's compaction
  trigger there and the Anthropic part of [background compaction](background_compaction.md#anthropic-messages).
- **Langfuse and attribution:** Anthropic calls go straight to the API with the mounted key, not
  through LLM ingress or LiteLLM, so no Langfuse generation exists for them today. The retained
  exchanges keep the whole context; the deferred [export](anthropic.md#optional-langfuse-export) reads
  those, not the wire request.
- **Unverified:** a continue whose new messages start with a per-message effort system message, and
  `diagnostics` on a thread. Check both with [`messages_probe.py`](../x/context_compatibility/messages_probe.py)
  under the staging beta set before opting a route in.

### Anthropic order

1. Probe the unverified points with the operator-authorized key.
2. Sampler: setting, continue/create rule, recovery and evidence, tested against a fake Messages
   upstream for a tool round trip, a 404 replay and a fingerprint change.
3. Staging opt-in of the direct Anthropic routes once the image is pinned.
