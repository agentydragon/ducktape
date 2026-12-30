# When can the agent process another inbox notice?

[Dispatcher](../controlplane/session_dispatcher/dispatcher/README.md#contract) can clear
the in-flight check while the model is still working from a request that predates the
notice. A burst can then consume context with repeated prompts to read the same inbox.

## What to try first

Keep the [class-based deadlines](https://github.com/agentydragon/ducktape/pull/29411)
and [longer CI window](https://github.com/agentydragon/ducktape/pull/29415) while we
measure their effect. GitHub Observer marks routine CI progress and benign results
batchable (15 s quiet, 30 s maximum). Failures, reviews, Thread edits and unclassified
updates use the default (2 s quiet, 10 s maximum). The earliest deadline covers both
classes. These are per-entry decisions: one PR watch can deliver both kinds of updates.

The [seven-day replay](../x/inbox_delivery/README.md#which-delay-to-target) suggests
31–34% fewer prompts than the original policy. For the slow worker, the p95 delay
to read CI rose from 7.6 s to 31.6 s. How much of that time was the worker idle?

1. **Measure idle time with a useful result waiting.** Start with the last required
   check turning green. If the result arrives at second 0, a turn ends at 24 and the
   next turn starts at 30, count 6 s idle. If a turn stays active throughout, count
   zero. Stop counting if the worker reads the result first. Report time with
   [unknown activity](#when-evidence-stops-applying) separately. An active turn can
   include a tool wait; it doesn't prove useful progress. If idle delay is common,
   test an early wake for that transition. Waking on every green check can split
   the burst back into one prompt per update.
2. **Test operator corrections in parallel.** [Compare](../x/inbox_delivery/prior_art.md)
   cursor-only prompts with ones leading with authorized edit text or a revision to
   fetch. Keep send times fixed. Change “prepare A” to “prepare B” during a tool wait
   and just after a read. [Score the choice](#test-whether-workers-act-on-updates)
   before the worker acts on A, even if it acknowledges the edit.
3. **Use the remaining cost to pick the next experiment.** If repeated statuses dominate
   read tokens, try a [latest-state view](../x/inbox_delivery/latest.md) per check,
   retaining failures, comments and raw history. This alone saves no prompts. If
   prompts often find an empty inbox, try holding repeat CI notices until the prior
   acknowledgement or the batch deadline, whichever comes first. Preserve the
   default deadline and explicit acknowledgement.

For reads we could pair through Actions, most of the wait came between sampler
admission and the first read request. In a [Langfuse sample](../x/inbox_delivery/README.md#when-did-the-notice-enter-a-model-call),
about a third of observed read requests started before the first model call carrying
the notice. Score first read and first model opportunity separately. Include workers
that keep reading during a turn when testing whether to suppress a repeat prompt.

## What each harness knows

The [Dispatcher](../controlplane/session_dispatcher/internal/store/mailbox_notice.go) fixes
the inbox ID and acknowledged and covered cursors in an ordinary `SubmitInput`. It queues
the command and records coverage together. Track the Session and command ID across retries;
the cursor identifies the entries covered, not a turn. Admission, failure, cancellation
and unknown delivery all release today's in-flight check. None proves a model request.

The tests below start at the host with notice-shaped input. They use mock providers to
observe actual request bodies. They do not measure delivery latency across services.

- **Native Codex.** In [test_turns.py](../env/e2e/test_turns.py), the first request
  asks for a shell tool. The shell signals it is waiting and cannot finish until the test
  releases it. During that wait History records admission of the second command and the
  live host reports the original turn ID. The attach snapshot still says idle. Codex
  confirms the second command separately on that turn. The first post-tool request
  contains the notice and tool result. Match confirmation by `origin_command_ids` and
  turn ID; the runner cannot read the provider request from this event.
- **Native Claude.** The same gate admits a notice followed by another input. Claude
  includes both in the next request's tool result. The adapter joins the lifecycle
  starts with the tool result to confirm both commands together on the same turn.
  Waiting for a separate user echo would miss this case. Neither native trace requires
  History to deliver the confirmation before the provider receives the request.
- **Central sampler.** In [TestAdvanceDrainsInputArrivingAfterQueueSnapshotOnce](../sampler/internal/residentruntime/session/notification_test.go),
  admitting ordinary input during an outstanding tool raises pending commands from zero
  to one. After tool settlement, draining steering returns it to zero on the same active
  turn with **zero** provider requests since admission. The first sample includes the
  notice and tool result. In the after-tool case a second input admitted just after
  `ReadAdvance` misses that sample and reaches the second. Code Mode `notify()` uses a
  separate queue. Only the sampler can directly associate prepared context with a
  provider attempt; a future signal would need to bind the included command IDs to
  that attempt and turn. Preparation alone cannot prove dispatch or a response.

### When evidence stops applying

Read the [Dispatcher activity projection](../controlplane/session_dispatcher/dispatcher/snapshots.go)
for the current Session and placement. An observed turn ID means active, including tool
waits. An observed empty ID means no active turn at that snapshot; check pending work
separately. Before the first observation, on stream loss, an expired observation lease
or a mismatched host, treat activity as unknown. Environment down is a separate wake
decision. See the [native reconnect](../controlplane/session_dispatcher/dispatcher/activity_observer_integration_test.go)
and [central lease](../controlplane/session_dispatcher/dispatcher/central_activity_integration_test.go) tests.

Discard any inference tied to a previous turn, host or ownership epoch on cancellation,
restart or handoff. Reconcile the original command before retrying: an interrupt can
[drop joined Codex inputs](../env/native/codex/test_active_turn.py) or
[leave queued Claude inputs for another request](../env/native/claude/test_active_turn.py).
For a future coalescer, bound any extra hold by the existing maximum wait from the
oldest unannounced entry. On missing evidence, failed attempts or expiry, return to
today's eligibility checks, including the in-flight guard and wake policy. Recheck
new entries even after a response. Only explicit acknowledgement advances the handled
prefix.

## What a new harness needs

See [Inbox delivery interfaces](inbox_delivery_interfaces.md) for the proposed text input
contract, optional observations and serial harness replay. The timing experiments below
must also work when the harness reports no turns.

## Experiments to reduce repeat prompts

1. While we know the model has had no chance to process the previous notice, keep collecting
   entries without submitting another notice. For example, three checks finish during a tool
   wait while the first notice is still queued. The next inbox read can see all three.
   Recheck pending entries after progress. Do not strand an update that arrived after the read.
2. Compare generic host observations with integrating delivery at central sampler request
   boundaries. The sampler controls request construction. Decide what counts as an opportunity
   if a request fails or a turn ends before the model responds. Specify a bounded fallback
   for missing evidence. Preserve wake authority, command reconciliation and explicit
   acknowledgement. Admission, a model request and successful handling are distinct.
3. Measure idle wake latency separately. Compare optional agent controls via Code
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

Run the [timing experiments and worker replay](../x/inbox_delivery/README.md) to compare
prompt volume with the time to read a correction. The scheduler gets no urgency labels.
