# Langfuse tracing

LiteLLM exports OpenTelemetry spans to the in-cluster Langfuse (`langfuse-litellm-project`).
The [span scope experiment](../../../debug/litellm_langfuse_span_scope/README.md) used
LiteLLM `1.103.0` and Langfuse `4.67.0`. Check the [proxy requirements](../../../../tana/litellm_proxy/requirements.in)
and [Langfuse chart selection](../../langfuse.py) for the versions configured in this checkout.

## Wiring

- `config.py`: `callbacks: ["otel", "prometheus"]`, with `callback_settings.otel` holding
  `mapper_names: ["langfuse"]` and the `baggage_metadata_keys` that carry Agentplane
  attribution onto every span.
- `proxy.py`: `LITELLM_OTEL_V2=true`,
  `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=span_only` and
  `LITELLM_OTEL_LANGFUSE_SPAN_SCOPE=llm_only`.
- `secrets.py`: ESO builds `litellm-langfuse-otel-config` from `langfuse/langfuse-secrets`.
  It supplies `EXPORTERS`, a single OTLP exporter for Langfuse's `/api/public/otel`
  (Basic auth plus `x-langfuse-ingestion-version=4`).
  - The entry is marked `"owner": "langfuse_otel"`. That is what makes the span scope apply:
    LiteLLM narrows only an exporter with that owner (`integrations/otel/plumbing/providers.py`).
  - A non-empty `EXPORTERS` also keeps LiteLLM from building its default console exporter.
- `EXPORTERS` is optional, so the proxy starts without Langfuse. In that case LiteLLM falls
  back to its console exporter.
- Result: each model call is one span and is its trace's root, with input, output and
  Agentplane attribution. The HTTP, `auth`, `postgres` and budget-job spans are not exported.
  Verified for `/v1/responses`, `/v1/messages` and `/v1/chat/completions`, streaming and not,
  in `cluster/debug/litellm_langfuse_span_scope/`.
- Requests rejected before reaching a model have no model-call span, so they don't appear in
  Langfuse. LiteLLM's logs and Prometheus metrics still record them.

## Agentplane metadata

The ingress stamps verified `agentplane.identity` and `agentplane.identity_uid` claims into the
`x-litellm-spend-logs-metadata` header and W3C baggage. LiteLLM promotes them to span attributes
`litellm.metadata.spend_logs_metadata.agentplane.identity` and
`litellm.metadata.spend_logs_metadata.agentplane.identity_uid`. Sandbox trace links filter both
attributes; Thread Session links filter the similarly promoted `agentplane.session_id` attribute.
`test_config.py` checks baggage promotion, and `test_attribution_export.py` exercises the pinned
LiteLLM span path.

## Gotcha: the `langfuse_otel` callback writes prompts to pod logs

We use the generic `otel` callback rather than `langfuse_otel` for this reason (#11937,
switched in #11951).

- LiteLLM's v2 config defaults `exporter` to `"console"`.
- The `langfuse_otel` preset appends its OTLP exporter to that default instead of
  replacing it.
- With content capture on, every span therefore also goes to stdout, and from there
  to Loki.

If `langfuse_otel` is needed again, set `EXPORTERS` to a JSON list holding one inert
`otlp_http` entry. A non-empty list stops the console default from being constructed;
this was verified in #5757.

## Gotcha: Responses-to-chat bridge routes may not trace

A route with `use_chat_completions_api = true` serves `/v1/responses` through LiteLLM's
Responses-to-chat bridge. On `1.86.3` such requests (z.ai `glm-4.6`) returned 200 but
wrote no Langfuse trace:

- The bridge returns before the native Responses logging update.
- The inner chat call consumes the OTel emit-once guard.

## Content capture and its storage cost

`span_only` exists so the `/v1/responses` root observation has input and output
(#5761, #11608). Even stored once per call, prompts grow fast:

- **Agent loops store their history quadratically.** Every turn re-sends, and Langfuse
  re-stores, the whole context. Sessions of ~245 turns stored ~140× their final context.
- **Neither Langfuse nor ClickHouse recovers the repetition.** Langfuse has no prefix
  dedup. ClickHouse compression (`ZSTD(3)`, ~3.5×) can't either, because each turn is a
  separate trace and rows are sorted by a trace-id hash, so turns never share a
  compression block.
- **Older traces hold extra copies.** In `events_full`:
  - Traces from before the `llm_only` scope hold each input twice, on the HTTP span and on
    the model-call span. In late October that was 3387 of 3391 traces with input.
  - Before 2026-10-24, the v1 exporter's parent `litellm_request` spans also carry the request
    as `llm.invocation_parameters` in `metadata.attributes` (71 GiB raw in August, beside 45 GiB
    of input). A bounded sample also found the same tool definitions in `model_parameters`,
    duplicated into `events_core`; see [the investigation](../../../debug/langfuse_tool_parameters/README.md).
    Broader coverage and consumer equivalence are unproven, so preserve both representations.
  - The same exporter's `raw_gen_ai_request` child spans repeated the request three more times
    (131 GiB raw metadata in August). They were deleted from `events_full`/`events_core` on
    2026-11-09 with `ALTER TABLE … DELETE WHERE name = 'raw_gen_ai_request'`.

### Levers

`OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=no_content` drops message content. The
GenAI mapper still emits tool schemas (`gen_ai.tool.*`), so those keep arriving.

**Raw S3 batches carry content twice.** LiteLLM always adds its `genai` mapper (`model/config.py`,
checked 1.114.2 and 1.115.1), so each model-call span holds `gen_ai.{input,output}.messages` beside
`langfuse.observation.{input,output}`. Langfuse 4.91.0 reads the `langfuse.*` pair and deletes the
`gen_ai.*` keys before storing attributes (`OtelIngestionProcessor.ts` `extractInputAndOutput`), so
ClickHouse holds one copy. The raw OTLP batch in the `langfuse` bucket keeps both, roughly doubling
its bytes and the archiver's read time; Borg dedups the copy. LiteLLM drops the `gen_ai.*` copies for
Langfuse only when content is masked (`without_masked_content`, `plumbing/providers.py`), and has no
setting for the unmasked case (checked 2026-12-25). A patch would extend that drop to every
Langfuse-bound span; not pursued.

## Langfuse-side retention

- **Data retention:** Langfuse's built-in data retention is Enterprise-only when
  self-hosted. The OSS alternative is a ClickHouse TTL you add yourself: #15330.
- **Legacy tables:** v4 writes only `events_full`/`events_core`. `cluster/cdk8s/langfuse.py`
  pins `LANGFUSE_MIGRATION_V4_WRITE_MODE=events_only`, and the legacy `traces`/`observations`
  tables were truncated on 2026-11-08.
- **Raw S3 payloads:** the raw ingestion payloads in S3 never expire: #15022.
- **Thin-pool space:** LINSTOR volumes mount with `discard` (#15044, #15021), so space ClickHouse
  frees returns to the LVM-thin pools.
- **ClickHouse memory:** rewriting a large `events_full` part (rows with ~400 KB of metadata) needs
  ~8 GiB, hence ClickHouse's 16Gi limit (`cluster/cdk8s/clickhouse/installation.py`).

## Open: props correlation keys

[Props](../../../../props/llm_proxy/routes.py) sends correlation keys as LiteLLM `trace_metadata`.
In the span scope experiment both the generic `otel` callback and `langfuse_otel` dropped
these keys before they reached Langfuse.
W3C `baggage` members named in `baggage_metadata_keys` do reach every exported span, which is
how Agentplane attribution arrives. Tracked in `props/TODO.md`.
