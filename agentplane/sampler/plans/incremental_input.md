# Incremental provider input

[Contract](../SPEC.md#provider-continuation) · [Provider constraints and staging evidence](../docs/provider_continuation.md) · [Storage comparison](../../plans/storage_representations.md#incremental-input)

## Responses

### Routes

- Run the [stored HTTP case](../internal/acceptance/live_responses_test.go) on a direct API route
  (`OPENAI_API_MODEL`). Check one call per sampling request, previous response IDs
  and recall after a tool round trip. Confirm acceptable retention before adding stored routes.
- On subscription WebSockets, verify CLIProxyAPI forwards `client_metadata` and the
  backend acknowledges `response.interrupt` through both proxies. Confirm full recovery
  after a disconnect without repeating a tool call. [Astra evidence](../docs/provider_continuation.md#subscription-continuation-on-staging)
  covers incremental input and Session grouping only.
- Measure upstream request bytes and reported usage against full replay, or identify
  the hop blocking measurement. Check authorization and attribution per path.
- Evaluate WebSockets for direct API latency. Keep third-party standard routes on
  full HTTP until the provider documents continuation.

### Lanes and forks

Check whether LiteLLM forwards `stream_id`. Test a fork from a completed response for
[background compaction](background_compaction.md) or parallel calls within one Session.
Keep one Session per socket while the [handshake](../docs/provider_continuation.md#websocket-path)
owns delegation and attribution. Record a use with a fake-upstream test or a reason to drop it.

## Anthropic message threads

Run [`TestLiveAnthropicThreadSendsOnlyNewMessages`](../internal/acceptance/live_anthropic_test.go).
Check that a continue accepts `diagnostics` and a leading per-message effort system control.
Inspect retained requests for the first new message and any full resend. The
[Messages replay probe](../x/context_compatibility/README.md#claude-messages) omits `thread`.

Compare bytes for a streamed tool exchange against full history. Check signed thinking,
tool pairing and a full resend on thread loss. Preserve [unthreaded compaction](../docs/provider_continuation.md#anthropic-message-threads).
