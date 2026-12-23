# Provider recording: outcomes in Agentplane, bodies at the proxy

**Operator decision, 2026-12-22 (11:39 UTC).** Sampler and History do not record full provider
requests or responses. A provider call carries correlation tags, a separate proxy records the
bodies, and Agentplane links to that record. Each layer records one thing, and no store keeps a
second copy of a body that another layer already holds. This extends the December 17
retirement of raw HTTP capture ([provider HTTP diagnostics](../sampler/README.md#provider-http-diagnostics)).

## What each layer records

- **Sampler journal and History:** parsed stream events, the native output items that continuation
  replays, HTTP status, provider request ID, outcome, token usage and the response ID.
- **Response objects** in Responses stream events (`response.created`, `response.in_progress`,
  `response.completed`, `response.failed`, `response.incomplete`) and in successful sampling and
  compaction results are kept as their [summary](../journal/responsesummary/summary.go): `id`, `model`,
  `status`, `created_at`, `completed_at`, `error`, `incomplete_details`, `stop_reason`,
  `stop_sequence` and `usage` without `usage.attribution`. The Anthropic Messages result keeps the
  same summary of its message.
- **Not recorded:** the request fields a response echoes (`instructions`, `tools`, sampling
  settings), the terminal `output` array (the same items arrive as `response.output_item.done` and
  as native records) and per-input-item usage attribution.
- **Full bodies:** the LiteLLM model-call span in Langfuse
  ([tracing](../../cluster/cdk8s/litellm/docs/langfuse_tracing.md)). The sampler sends
  `x-agentplane-step-id`, `x-agentplane-attempt-id` and `x-agentplane-attempt-no`
  ([Agentplane opt in](../sampler/README.md#agentplane-opt-in)). The ingress verifies them and
  LiteLLM promotes them to span attributes. The attempt ID is the intent's journal `correlation_id`.

## Consequences

- Direct Anthropic Messages routes bypass LiteLLM, so no layer records their full bodies.
- Items that Antigravity through LiteLLM adds only to `response.completed.output` are not kept.
  They never reached continuation; Langfuse has them.
- Failure diagnostics keep what they cite. A rejected compaction keeps its provider events.
- Exact bytes beyond what a trace shows (headers, SSE framing, a torn stream) need a short-lived
  recorder at the proxy, deferred until an incident calls for one.
