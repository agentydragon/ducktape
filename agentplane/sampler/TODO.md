# TODO — sampler

## Decide how to represent blocked Session causes

Decide whether the sampler should persist a machine-readable block cause and evidence, or derive
it from its journal, before using it for recovery decisions. Human-readable `blocked_reason` is not
a machine contract. Compare the typed HarnessHost `Blocked` projection with the
stored Session state; distinguish the original failure from the current unresolved effect. Cover
legacy unknown causes, owner and host fencing, and evidence needed before automatic recovery. The
decision is tracked by [`SAMPLER_BLOCK_CAUSE_DESIGN`](../plans/task_dag.md#sampler_block_cause_design--represent-blocked-session-causes).
The staging shutdown wedge is to be recovered separately after its mechanism is fixed.

## Compare sampler and notification-service notifications

Consider whether the sampler's Codex-derived in-turn notifications and the Notification Service's
notifications should share a mechanism. Compare their recipients, delivery timing, ordering,
durability, authority, and recovery semantics first; unify them only if those contracts fit.

## Define model continuation compatibility

Decide who owns same-API model transition policy and where to configure it. Establish compatibility
for provider accounts, connections, model families, dialects, and tool encodings, including how to
identify the source contract after its route is retired. Test which providers can replay ordinary
history, encrypted reasoning and opaque compaction items after a switch. Use that evidence to
decide when a switch can proceed and what recovery to offer when a retained context cannot move.

## Evaluate Anthropic Message Batches for agent turns

Investigate whether the central sampler can run a useful, delay-tolerant agent loop through the
[Anthropic Message Batches API](https://platform.claude.com/docs/en/build-with-claude/batch-processing).
A batch can contain [one request](https://platform.claude.com/docs/en/api/http/messages/batches/create)
and receives the 50% batch discount, but results are asynchronous and not streamed. Client-side
tool calls would require executing the tool and submitting a continuation; do not assume the
existing synchronous Messages adapter or Claude Code sessions already support this.

Run a small API-key experiment with single-request batches and real tool continuations. Record
per-step submission, processing and result latency, cache writes and reads, token charges and
end-to-end cost against the ordinary Messages path. Compare 5-minute and 1-hour prompt-cache TTLs:
the cache clock starts when the request using it starts, so processing and queue delays can consume
the reuse window. Include missed cache hits and batch expiry in the comparison.

If the economics and latency are useful, identify how batch IDs, polling, cancellation, durable
turn state and recovery fit the sampler's existing ownership and journal boundaries; preserve
uncertain-effect and no-replay guarantees for client-side tools. Report whether a supported
delay-tolerant Agentplane workflow justifies an implementation, rather than assuming that all
interactive sessions should use batches. This TODO does not authorize a runtime cutover.

## Revisit conversation retention across the central sampler and History

Track [what Sampler needs after compaction](../plans/task_dag.md#sampler_context_retention--measure-what-sampler-still-needs-after-compaction)
separately from [who keeps exported journal entries](../plans/task_dag.md#sampler_journal_retention_design--decide-how-much-exported-history-sampler-keeps)
and [whether to keep provider exchanges](../plans/task_dag.md#provider_diagnostics_design--decide-whether-to-retain-provider-exchanges-and-where).

## Consider notifying the agent when the Action catalog changes

Decide whether to tell the agent when tools appear, disappear or change schema during a
Session. Compare a concise delta on the next model request with an immediate notification.
Avoid repeating unchanged snapshots after reconnects or waking idle agents for health noise.

## Reuse the encoded Action catalog across Code Mode executions

Cache `enabled_tools` per immutable catalog snapshot, caller visibility and enabled built-ins.
Refresh on either Action group or execution profile changes. Keep authorization checks at
submission and verify byte-for-byte wire and journal replay across updates and removals.
A [synthetic 923,503-byte benchmark](https://app.buildbuddy.io/invocation/bf7a89b2-58ea-4a0d-8027-c1fbaa8a2bc2)
reduced median preparation time from 43.7 ms to 12.0 ms with warm wire reuse and 3.5 ms with
journal reuse too. Measure hit rate, retained memory and end-to-end latency under watch churn.

## Bound Chat Completions sampling output

Ordinary Chat Completions sampling requests send no `max_tokens`
(`providers/chatcompletions/stored.go`; only `PrepareCompactionRequest` sets it), so the backend
decides and a runaway sample can fill the context. Add an optional per-model chat `max_tokens`
beside `chat_compaction` in `config.proto` and send it on sampling requests; once that image runs
in staging, set it from the route's `limits.max_output_tokens` in `cluster/cdk8s/agentplane/staging.py`.

Then decide what an output-limit compaction failure should do. Today it is a permanent failure
that fails the turn, and the next turn retries the same compaction. Also consider validating
`auto_compact_tokens` plus the compaction budget against the context window: the 2026-12-17
staging failure was a 1M-context Qwen4 session whose compaction had an 8,192-token budget shared
with reasoning.
