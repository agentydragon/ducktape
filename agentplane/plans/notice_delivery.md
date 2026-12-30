# When can the agent process another inbox notice?

Design before changing [Dispatcher timing](../controlplane/session_dispatcher/dispatcher/README.md#contract).
Today a notice can clear the in-flight check while the model is still working from a request
that predates it. A burst then consumes context with repeated prompts to read the same inbox.

## Establish what each harness knows

For native Codex, native Claude and the central sampler, trace a notice from Dispatcher
submission through the input queue to the first model request that includes it. Record which
steps each host can actually observe. Distinguish active, idle and unknown. Include a tool
wait inside a turn, cancellation, stale observations, restart and a change of host.
Show where a signal comes from, when it expires and how to relate it to this Session,
turn and notice. An active turn alone says nothing about which inputs it has seen.

## Coalesce before tuning timers

1. While we know the model has had no chance to process the previous notice, keep collecting
   entries without submitting another notice. For example, three checks finish during a tool
   wait while the first notice is still queued. The next inbox read can see all three.
   Recheck pending entries after progress. Do not strand an update that arrived after the read.
2. Compare generic host observations with integrating delivery at central sampler request
   boundaries. The sampler controls request construction. Decide what counts as an opportunity
   if a request fails or a turn ends before the model responds. Specify a bounded fallback
   for missing evidence. Preserve wake authority, command reconciliation and explicit
   acknowledgement. Admission, a model request and successful handling are distinct.
3. Only then compare longer quiet windows or grouping by PR and commit where the signals
   justify it. Measure idle wake latency separately. Compare optional agent controls via Code
   Mode, including a background poller with a completion signal. Account for the lifetime of
   `notify()` when a turn ends, cancellation, missed or duplicate signals and restart.

## Test whether workers act on updates

Replay a busy PR, including an idle worker and a worker waiting on a tool. Mix routine green
checks with a review request, failure, merge and an operator correction. Put the correction
after the notice's covered cursor and before the next read, then repeat with it just after
the read. Verify the worker checks the authoritative source, changes course and acknowledges
only the handled prefix. A worker that assumes the rest is routine and ignores the correction
fails this test even if it read the inbox.

Compare wakes, notices per model request, delay to the first opportunity and delay to action
against today's delivery. Aim for immediate attention to failures, reviews and merges at the
first available opportunity. Report missed work separately from duplicate delivery.
