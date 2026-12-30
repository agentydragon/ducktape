# When can the agent process another inbox notice?

Design before changing [Dispatcher timing](../controlplane/session_dispatcher/dispatcher/README.md#contract).
Today a notice can clear the in-flight check while the model is still working from a request
that predates it. A burst then consumes context with repeated prompts to read the same inbox.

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

Start with a harness we cannot modify. **Candidate minimum:** the adapter can submit ordinary
text to the intended conversation, possibly only between requests. Validate this before
requiring even a busy/idle signal. Compare the [native protocols](../docs/common_protocol.md#harness-differences-remain-evidence)
with at least one unrelated harness using only its public API. Record what happens to a second
message while busy: accepted, refused, deferred or unknown. Can the adapter safely serialize
requests using completion of its own call? If it needs another signal, identify exactly why.

For example, Pi's [prompt API](https://github.com/earendil-works/pi/blob/6549fef836a13f6e9e8a073761c809616e5dd19a/packages/coding-agent/docs/rpc-commands.md#prompt)
rejects a plain prompt while streaming. An adapter can ask for `followUp` to queue it until
the agent stops. A [successful reply](https://github.com/earendil-works/pi/blob/6549fef836a13f6e9e8a073761c809616e5dd19a/packages/coding-agent/docs/rpc.md#run-lifecycle)
can mean it was only queued. Keep this choice inside the adapter.

- **Ordinary input only.** Use the [existing Dispatcher path](../controlplane/session_dispatcher/dispatcher/README.md#contract).
  Keep the inbox, timers, command receipts and wake checks outside the harness. For a serial API,
  queue behind the outstanding call. Distinguish a definite refusal from an uncertain send;
  reconcile the original command before retrying. The agent still needs a way to read and
  acknowledge the inbox, for example through tools. Sending the notice proves neither.
- **Optional activity.** A host may report an active turn or idleness. Test scheduling with
  that hint removed from the start and lost mid-turn. Unknown must still permit normal delivery
  under the existing timing and admission rules. No adapter needs to expose its queue, echo
  individual messages, identify turns or reveal model requests for this path.
- **Cooperative sampler.** The central sampler can check which commands made it into a request
  and recheck pending work at a safe boundary. Keep that optimization local. A harness without
  those observations must never wait for them.

Run the [busy PR replay](#test-whether-workers-act-on-updates) against a serial fake with no
activity events. Hold one call open, queue a notice, release the call and verify delivery in
order. Add another entry just after the worker reads. Verify a later notice reaches the worker
without a turn callback, including after Dispatcher restart. Measure delivery and handling
from outside the harness; mark unobservable model steps unknown.

## API boundaries to review

Trace one notice by command ID across these interfaces. Start with the smallest change that
lets a serial harness pass the replay above. Compare these options before changing the wire API:

- **Dispatcher → host.** [Notice preparation](../controlplane/session_dispatcher/internal/store/mailbox_notice.go)
  records the covered cursor and queues ordinary text together. Keep that transaction and
  [`HarnessHost.SubmitInput`](../harness_host/harness_host.proto)'s durable admission receipt.
  Compare keeping notice correlation in Dispatcher with passing trusted metadata to the sampler.
  Don't recognize a notice by matching user text. Only the agent's explicit
  [`AcknowledgeMailbox`](../controlplane/session_dispatcher/api/session_dispatcher.proto)
  advances the handled cursor.
- **Host → native adapter.** [`Adapter`](../env/runtime/harness/adapter.go) combines `Submit`
  and `BlocksCommandDispatch` with interrupts, model controls and frame handling. Try a smaller
  input interface behind the host. Specify when it can take another message separately from
  what it knows about the last send. A serial call returning can release the next input even
  if model progress remains unknown. Keep ordering, placement checks and recovery at the host.
- **Host → Dispatcher.** A healthy `WatchSessions` stream can describe a host whose harness
  never reports turns. An empty `active_turn_id` and zero `pending_commands` cannot distinguish
  that case from observed idle. Compare an explicit activity capability with optional activity
  observations. Check old hosts and readers during rollout: missing evidence must leave ordinary
  notice delivery working without claiming idleness.
- **Sampler → notice scheduler.** Compare a local check at request construction with an optional
  progress report keyed by command and attempt. Show how the scheduler rechecks later entries
  when the attempt fails, ownership changes or the report never arrives. Preserve the existing
  maximum wait for unannounced entries and the in-flight command guard.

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
