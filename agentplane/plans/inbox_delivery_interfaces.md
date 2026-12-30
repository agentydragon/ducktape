# Inbox delivery interfaces

**Proposal for review.** A new harness should only need to accept an ordinary message in
the intended conversation. Agentplane can queue it until the harness is ready. The agent
also needs access to the mailbox tools. Turn events and model request visibility are optional.

Example: a worker is running a long tool when a notice arrives. The host can accept the notice
durably now, send it to the harness later, and still have no evidence the worker read the inbox.
These are three separate interfaces. Signatures below are shorthand.

## Ordinary input

**Proposed host → adapter interface**, bound to one conversation:

```text
SendText(ctx, command_id, text) → Sent | Refused(reason) | Unknown(reason)
```

The adapter only needs a way to send text. It keeps the command ID locally if the harness
cannot accept one. The host serializes calls in command order. A serial adapter can wait for
its outstanding call to finish; an adapter with native queueing can return once queued.
Returning releases the call slot. The host still enforces ordering and recovery barriers.

- **Sent:** the adapter submitted the input. Record the available evidence, which may be
  only a successful write. Do not infer a turn, model request or read.
- **Refused:** the harness definitely did not take the input. Report the reason. A temporary
  busy response can be retried in order only when non-delivery is certain.
- **Unknown:** the input may have crossed the boundary, for example on disconnect after a
  write. Retain the original command for reconciliation. Never resend on a timeout alone.

For example, Pi's [prompt API](https://github.com/earendil-works/pi/blob/6549fef836a13f6e9e8a073761c809616e5dd19a/packages/coding-agent/docs/rpc-commands.md#prompt)
rejects a plain prompt while streaming. An adapter can ask for `followUp` to queue it until
the agent stops. A [successful reply](https://github.com/earendil-works/pi/blob/6549fef836a13f6e9e8a073761c809616e5dd19a/packages/coding-agent/docs/rpc.md#run-lifecycle)
can mean it was only queued. Keep this choice inside the adapter.

Try this as a narrow view of the [Runtime adapter](../env/runtime/harness/adapter.go).
Keep scheduling and recovery in the host. Existing adapters can still use
`BlocksCommandDispatch`, native frames and input recovery. Check that waiting for a serial
call leaves interrupts and shutdown available. No mailbox-specific hook is required.

## Existing Agentplane interfaces

**Dispatcher → host.** Keep [HarnessHost](../harness_host/harness_host.proto) unchanged
for the ordinary path:

```text
SubmitInput(session_id, command_id, text, guard) → admission
```

[Dispatcher](../controlplane/session_dispatcher/internal/store/mailbox_notice.go) records
the covered cursor and queues the notice in one transaction. It keeps the command-to-notice
mapping, timing and wake policy. The host acknowledges durable admission before the native
send needs to complete. Recover a lost reply using the same command ID and placement checks.
The host must not treat a repeated RPC as permission to repeat a native effect.

**Agent → Dispatcher.** Keep the [mailbox tools](../controlplane/session_dispatcher/api/session_dispatcher.proto):

```text
ReadMailbox(session_id, after_cursor, limit) → mailbox, entries
AcknowledgeMailbox(session_id, through_cursor) → mailbox
```

Read after the acknowledged cursor and page through newer entries, even beyond the cursor
printed in the notice. Acknowledge only the contiguous prefix actually handled. Neither the
covered cursor nor host admission advances the acknowledged cursor.

## Optional observations

**Host → Dispatcher.** For hosts with turn visibility, consider an explicit hint on
`WatchSessions`: `activity = Active | Idle | Unknown`. A live stream with no turn ID and zero
pending commands cannot distinguish idle from an adapter that never reports turns. Treat
absent hints, including from old hosts, as unknown for notice scheduling. Invalidate stale
hints on [lease loss or host change](../controlplane/session_dispatcher/dispatcher/SPEC.md#harnesshost-activity-observation).
An active turn alone cannot tell us whether the model has seen a particular notice.

**Open question: are Claude turn boundaries correct?** The Claude Code
[frames we consume](../env/runtime/internal/harnesses/claude/protocol.go) identify messages
and commands by UUID. We have no native turn ID like Codex's. Our
[adapter](../env/runtime/internal/harnesses/claude/adapter.go) assigns an ID, reuses it
while active and ends the turn on a `result` frame. A confirmed message identifies the
input; its turn ID reflects our interpretation of the frames.

Check Monitor and similar watches or triggers that produce work without a new user message.
Trace a trigger during a tool wait, after `result` and while a later prompt is active. Do we
group unrelated work under one ID, split a continuation or report idle while work continues?
Until verified, don't use these inferred boundaries alone to delay notices or claim progress.

**Central sampler only.** To suppress a second notice, Dispatcher needs evidence about the
previous command. Prototype this lookup against the sampler's own queue and request lifecycle:

```text
InputProgress(session_id, command_id) → BeforeFirstAttempt | Released | Unknown
```

- Return `BeforeFirstAttempt` only while the sampler can prove no provider attempt could
  have carried that command. Keep collecting entries. Recheck at the first possible dispatch
  or on a bounded timer. Draining a queue alone does not establish dispatch.
- Return `Released` once an attempt could have included the input. This ends the extra hold;
  it says nothing about successful handling. Recheck pending entries under ordinary rules.
- On missing evidence, cancellation, failed attempts or ownership changes, fall back to
  ordinary scheduling. Never wait for this lookup on native hosts.

Keep command-to-attempt tracking inside the sampler. Compare an optional read by Dispatcher
with a sampler notification that prompts a recheck. Choose the transport after the replay.
Either way, validate the current Session owner and notice command ID before applying a result.
Keep the in-flight guard and cap any extra delay at the existing maximum wait from the oldest
unannounced entry. Never infer notice identity from the text.

## Replay before adoption

Run the [busy PR scenario](notice_delivery.md#test-whether-workers-act-on-updates) with a
serial fake that exposes no activity events, then with a third-party harness via its public API.

1. Hold a call open. Admit a notice covering entry 41, then append 42. Release the call.
   Verify ordered input and that the worker can read and handle both entries.
2. Append 43 just after that read. Acknowledge through 42, restart Dispatcher and verify
   the worker can still receive a notice for 43 without any turn callback.
3. Lose a reply after a native write. Check that recovery preserves uncertainty without a
   duplicate send. Repeat with an optional activity feed that disappears mid-turn.
4. On the sampler, put the first notice on either side of a request snapshot. Verify the
   extra hold applies only before a possible attempt and expires even if a signal is lost.

Measure missed work, duplicate prompts and time to action. Record unavailable model timings
as unknown. See the [delivery plan](notice_delivery.md) for the comparison with current timing.
