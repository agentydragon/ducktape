# TODO — sampler

## Fix JSONB persistence of agent-controlled JSON

**PostgreSQL `jsonb` cannot store every valid JSON value.** In particular, a JSON string can
contain `\u0000`, but `jsonb` rejects it. Agent output, tool results and other external data can
contain this value; do not assume JSON serialization makes them safe for `jsonb`.

On 2026-12-04, [this staging Session](https://agentplane-staging.allegedly.works/#/threads/7c0ab87e-c982-4a49-8923-7c8c71bf4b91)
printed the `gazelle` executable with `cat | head`. Its ELF output included NUL; saving the nested
tool result to `sampler_intent.result` failed with `22P05`, failing the turn and leaving the cell
and tool outcomes unresolved. A new sampler owner abandoned them without replay and unblocked the
Session. The command was read-only; its exit status was not durably recorded.

Use raw PostgreSQL `json` for opaque evidence. The effect payload columns coexist with the
legacy scheduler projection during the rollout. Move the remaining intent writers and SQL
predicates to typed metadata, backfill legacy rows, and remove the legacy columns only after
older readers and writers and the rollback window are gone.

Audit other agent-controlled persistence boundaries, with lossless
round-trip and recovery coverage. Track the work in
[`AGENT_JSON_PERSISTENCE`](../plans/task_dag.md#agent_json_persistence--preserve-agent-controlled-json).

## Decide how to represent blocked Session causes

Decide whether the sampler should persist a machine-readable block cause and evidence, or derive
it from its journal, before using it for recovery decisions. Human-readable `blocked_reason` is not
a machine contract. Compare the typed HarnessHost `Blocked` projection with SamplerAdmin and the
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

The central sampler retains conversation items and exports journal entries covering the same
conversation to History. How much of that overlap do we need? If the sampler only needs the
current context window to continue a conversation, could it discard superseded items after
successful compaction? If the sampler keeps the full conversation, could History read older
items from it on demand, or could the two services share one retained copy?
