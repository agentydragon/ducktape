# Anthropic follow-ups

The direct organization API adapter, native conversation storage and protocol packages are
implemented and deployed. The [SPEC](../SPEC.md) owns the contract; the
[acceptance record](../docs/anthropic_acceptance.md) distinguishes automated validation from the
observed staging rollout. Status and dependencies for unfinished work belong in the
[task DAG](../../plans/task_dag.md#central_sampler_background_compaction--summarize-while-sampling-continues).
Temporary system instructions and task budgets remain outside the selected scope.

## BuildBuddy credential provisioning

[Issue #13063](https://github.com/agentydragon/ducktape/issues/13063) tracks declarative provisioning
of an organization `ANTHROPIC_API_KEY` for direct live tests, with explicit spend limits and model
selection. BuildBuddy's existing `OPENAI_API_KEY` authenticates to LiteLLM and cannot authenticate
directly to Anthropic. Bounded tests currently use the operator-authorized organization key through
per-invocation redacted secret headers. Provisioning remains deferred; it does not block the
implemented adapter or its existing live-test evidence.

## Dynamic tool definitions

Deferred until a concrete Actions/MCP workflow needs tool additions, removals or schema
changes within a Session. The operator requested keeping this follow-up in the DAG.
Use [inline tool definitions](https://platform.claude.com/docs/en/build-with-claude/mid-conversation-system-messages)
with `inline-tools-2026-09-15` where supported, preserving the original `tools` prefix.
First distinguish provider-visible tool definitions from nested code-mode tools:
changing tools inside the shared host also needs a runtime catalog/description update,
and the provider beta alone does not implement that contract. Coordinate with the
existing Actions-as-tools plan rather than creating a second registry.

Exit when selected: changing tool availability is reflected in subsequent model input
and the runtime catalog, restart/replay preserves the change, and the existing cached
prefix is retained where supported. A removed or unauthorized tool still fails at the
execution authority; provider-visible removal is not credential revocation. Include
thinking/compaction compatibility for the chosen model.

## Background compaction

Ordinary on-demand compaction is deployed. The
[shared plan](background_compaction.md#anthropic-messages) covers the signed block, kept thinking,
effort controls and first-request swap. The [task DAG](../../plans/task_dag.md#central_sampler_background_compaction--summarize-while-sampling-continues)
tracks implementation and per-route verification.

## Optional Langfuse export

Deferred until trace export is selected for an actual consumer. Export from committed
sampler exchanges with stable Session/turn/exchange IDs; the database remains the
source of request/response content and continuation. Langfuse is an asynchronous sink:
its unavailability does not block sampling or erase canonical evidence. Determine
whether the existing OTel export path suffices before adding another delivery queue.
Export authorization and content retention follow the provider archive's policy.
