# Compact a prefix while sampling continues

Proposal for [the central sampler](../../plans/task_dag.md#central_sampler_background_compaction--summarize-while-sampling-continues).
Keep manual compaction synchronous. Enable automatic background work per tested route, off by default.

Two staging tool results on the GPT-6.3 Astra subscription route waited 75.0 and 56.9 seconds
for the next sampling dispatch on 2026-12-13 UTC. A single compaction occupied 73.6 and 55.5
seconds respectively. The goal is to overlap that wait with useful work. Only launch alongside useful work.
An unused summary costs tokens even if the sampler never adopts it.

## What to replace

Suppose the active context is `P + K`. The provider summarizes the settled prefix `P`, leaving
recent turns `K` intact. The foreground keeps using the full context and appends `A`, possibly
including a complete tool round trip. The next request after adoption uses
`replacement(P) + K + A`, followed by any new notifications. Take `K + A` from **current**
storage. A replacement built from the launch snapshot alone loses `A`. Appending the entire
current tail to a replacement that already contains `K` duplicates it.

Count ordered native records, including origins and repeated occurrences. Also record the
provider-visible cut after rendering. Never split a message, a parallel call group or a call
from its result. Keep reasoning, signatures, call IDs, images and controls in order.
Only active model context changes. Full transcript, History and tool execution remain intact.

## Provider contracts

### Responses Lite first

The measured route uses [Responses Lite](../providers/responses/provider.go) with freeform
tools. Send the captured input with one final `compaction_trigger` on a separate request.
Keep the same model, account, dialect, headers, reasoning settings and tools. Exclude the
trigger from history. Validate the [single encrypted item](../providers/responses/compaction.go).
Start with `K` empty. Rebuild the normal Lite environment prefix before the opaque item and
retain all subsequent records. Check the actual rendered request for changed tool references,
environment bindings and dropped reasoning.

A yielded cell can [send another output](../SPEC.md) for an already answered call in `P`.
If that output already landed in `A`, reject the candidate when removing the call would
orphan the output or change its encoding. Never rewrite a kept turn into a notice. For
notifications still queued at adoption, use the existing notice rule after the swap and
preserve the native output in the transcript. Exercise both arrival orders.

Codex already implements this with remote compaction v2. Its
[session task](https://github.com/openai/codex/blob/dcfcefa444c1da386e6ee367998d8abe710750b3/codex-rs/core/src/session/async_compaction.rs#L55-L201)
captures a snapshot early, polls at checkpoints and can wait when compaction becomes due.
The [request](https://github.com/openai/codex/blob/dcfcefa444c1da386e6ee367998d8abe710750b3/codex-rs/core/src/compact_remote_v2_attempt.rs#L348-L460)
records history generation and length. Under the session lock,
[installation](https://github.com/openai/codex/blob/dcfcefa444c1da386e6ee367998d8abe710750b3/codex-rs/core/src/session/compaction_replacement.rs#L37-L91)
checks generation, owner and environment references, then copies the live suffix.
The [Astra scenarios](https://github.com/openai/codex/blob/dcfcefa444c1da386e6ee367998d8abe710750b3/codex-rs/core/tests/suite/scenarios.rs#L4881-L5164)
cover new user input, tools alone, retained output and an oversized suffix. These are scripted
tests. The [paid API and subscription probe](../x/context_compatibility/luna_transfer_2026_12_08.md)
isolated recall from a summary. [Luna tool replay](../x/context_compatibility/luna_responses_2026_12_12.md)
kept a later tool result with no encrypted reasoning in that turn. Verify a reasoning-bearing
suffix separately on the target route.

Keep standard Responses disabled as [specified](../SPEC.md). OpenAI explicitly supports
[keeping later reasoning](https://developers.openai.com/api/docs/guides/keep-prefix-unchanged)
with `/responses/compact` and `context_management`. For a future standalone adapter, omit
`instructions`, keep **the entire returned window** in order and append the suffix.
[Configuration updates and added tools](https://developers.openai.com/api/docs/guides/compaction)
have separate restoration rules. Reject unsupported histories until restoration preserves
the suffix. The Lite single-item validator cannot consume that window.

### Anthropic Messages

Follow [background compaction](https://platform.claude.com/docs/en/build-with-claude/compaction-background)
and [preserved thinking](https://platform.claude.com/docs/en/build-with-claude/compaction-thinking-blocks).
Reuse [PrepareCompaction](../providers/anthropic/compaction.go) with `compact-2026-09-04`
and `compaction: {type: summarize}`. Freeze the chosen cut, including its adjustment for effort
controls. Require `stop_reason=compaction` and one valid signed block. Keep the same model
with preserved thinking, system and tools throughout. The first retained message must differ
in role from the last summarized one and cannot be a system message. Verify this on the wire,
even when that first message arrived after launch. Discard an incompatible candidate.

Put the assistant summary directly before unchanged kept messages. Refresh environment
after them. Preserve current effort controls and defer restoration as in the [existing contract](../SPEC.md).
Use the first fresh request after readiness. Waiting for another usage threshold risks
invalidating kept thinking. Check strict prefix binding across repeated compactions.

### Chat Completions

Preserve the original opt-in scope separately. Its [local handoff](../providers/chatcompletions/compaction.go)
can retain selected authored messages from inside `P`. Build that replacement against the
snapshot once, append the complete live suffix, then rerun reduction and pairing checks.
Require route-specific replay evidence before enabling it. A generated text summary carries
no provider guarantee about reasoning bound to the old prefix.

## One background operation per Session

1. **Launch.** Under the conversation owner lock, capture the immutable active context,
   prefix length, ordered content references and origins, owner generation, route and
   effective request settings. Record a rewrite generation that survives ordinary appends
   and changes on replacement or reset. Reserve a unique operation and persist its request
   before sending. Prepare expensive projections and run the network call outside the lock.
   Deduplicate launches for the same snapshot and reserve capacity for foreground requests.
2. **Run.** Add a separate durable operation in a new migration. Keep foreground
   `conversation.Pending`, retry selection and the unresolved-intent scans unchanged.
   Give background evidence its own operation ID, attempt lease and owner checks. Record
   request, stream, usage and outcome even when the result will be discarded. Late evidence
   must never settle a foreground intent or count as a sampling handoff. A validated result
   moves only that operation from running to ready.
3. **Adopt.** Serialize readiness and dispatch under the same owner lock. Check on both
   [ordinary sampling](../internal/residentruntime/session/turn.go) and the
   [shared tool handoff](../internal/sessionstore/provider_attempt_snapshot.go). When launch
   or adoption is due, let the latter save the tool result and return to the driver.
   Otherwise keep the shared commit. A request whose intent already committed finishes or
   retries with its original input. Never change its bytes underneath it.
4. **Commit.** At the first settled boundary before a fresh request, recheck owner, operation,
   rewrite generation, route, settings, interrupts and host state. Prove the stored launch
   context is an exact prefix of current context, including origins and native contents.
   Length or journal cursor alone cannot detect an edit. Keep the foreground
   [whole-source check](../internal/sessionstore/intents.go) intact. Rebuild the context
   and call index, validate the rendered suffix, reduction and budget, then atomically save
   active context, invalidate stale token estimates and checkpoints, and mark the operation
   applied. Include the current environment, queued notifications exactly once and the
   live execution snapshot under the same fence. No manual command completes as a side effect.

A readiness race is decided by lock order. If adoption commits first, prepare from the
new context. If dispatch commits first, include that request's result in the next suffix.
After a lost commit reply, read the operation and applied context identity under the lock
before proceeding. Never install a second time or resend an uncertain effect.

**Failure and restart.** On error, malformed output, stale prefix, interrupt, manual compact,
model change or ownership loss, discard the candidate and keep the foreground intact.
Stop launches on drain and cancel outstanding work on shutdown. A new owner abandons old
operations, including ready ones. Expire orphaned leases and retain usage and evidence.
Do not replay an uncertain summary or a tool. Resume normal sampling or blocking compaction
according to current usage. Bound retries and suppress repeated launches on unchanged input.

## When to start and when to wait

Use a route-specific early trigger below `auto_compact_tokens` (244,800 on the measured route).
Estimate the gap from observed token growth during a slow compaction, including tool bursts.
Account for new input since the last usage report, output reserve and the provider window.
Replay the two observed durations against long tool loops before picking a value.
Coordinate with [headroom work](../../plans/task_dag.md#central_sampler_compaction_headroom--keep-room-for-reasoning-and-tool-calls).
Charge both requests against rate, concurrency and spend limits, including discarded work.

At the existing threshold, wait outside the lock for a compatible running attempt within
its deadline. On failure or an oversized replacement, fall back once to ordinary compaction
of current context if it fits. Report a context limit without losing input if no safe request fits. Do not spin on a long suffix. This threshold bounds waiting. It never delays
adoption of a ready summary.

## Proof and rollout

- Gate a fake summary while ordinary turns complete. Assert the next wire request contains
  each retained record exactly once, including pre-existing kept turns, added user input,
  steering, parallel tools and results. Cover a yielded live cell, queued notifications,
  an effort change and both dispatch paths. Verify full History and unchanged retry bytes.
- Race two replicas, readiness against dispatch, takeover, drain, restart, rollback and a
  lost commit reply. Reject same-length edits and changed tool bindings. Exercise missing
  summaries, exhausted capacity and an oversized suffix. Assert at most one application,
  no duplicate tool effect and no blocked Session due solely to background failure.
- Before enabling a route, run one bounded synthetic conversation there with an explicit
  spend cap. Put one random code in the prefix and another only in a later tool result.
  Hold adoption until that result commits. Ask for both codes without repeating them,
  inspect the actual request, and check `input_transformations` for removed reasoning or
  strict thinking errors on Messages. A successful HTTP status alone proves neither.
  Compare with an uncompacted control. Stop on rejection, missing recall, dropped reasoning
  or budget exhaustion. Record model, dialect, versions, usage and outcome without secrets.
- Deploy support before enabling one tested route. Track launched, applied, stale and failed
  counts, extra tokens, cache reads, overlap and remaining blocking time. Compare ordinary
  and compaction-crossing handoff p95 separately and retain the overall wait. Disable the
  route option on replay failures, context overruns or unacceptable cost. Fence outstanding
  work and verify ordinary synchronous continuation before reverting the binary.
