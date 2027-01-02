# TODO — Agentplane operator frontend

Gaps to close if a workflow needs them; none is committed.

## Authored Threads

Let each operator **Archive** a Thread privately and **Restore** it from an **Archived**
view. Preserve drafts, attached Sessions and other operators’ lists. A new reply brings
the Thread back to that operator’s main list as unread. Archive and Restore leave the
shared Close/Reopen state unchanged.

Consider using the same lifecycle for Sessions and Threads. Threads have one Closed
state, while Sessions track closed admission and archiving separately. For example, unarchiving
a Session leaves admission closed. Do we need that distinction, or could both use Close and Reopen?

When an operator returns to a Thread, mark where they left off and highlight messages
posted or edited since then, including edits above the marker. Keep those cues visible even
if opening the Thread advances the read position.

Consider letting the agent see how far an operator has read. Would this require moving
read positions into Thread Service and treating each operator’s OIDC identity as a separate
participant? Keep read positions distinct from notification delivery cursors.

Consider generated titles.

## Which operator owns a pending browser command?

[LocalCommands](sessions/commands/local_commands.ts) keys unsent commands, retained input echoes and watch
recovery state by Session. Two tabs for one operator can recover the same submission after a lost
reply. The stored records do not identify that operator. In contrast, [history](storage/history_cache.ts)
requires a verified account scope, and [drafts](composer/drafts.ts) keep unverified edits
in the originating tab. Explicit logout clears the history storage bucket, not the outbox.

Proposal: key new outbox records and their storage-event subscriptions by verified account and
Session. Preserve the command ID across reload and retry. Before the account is known, do not show
or replay persisted commands. A Session ID identifies the destination; it does not identify who
made a local submission.

Decide what to do with existing records before changing the key format. Automatically assigning
them to the next signed-in account cannot establish ownership; silently deleting them can lose
unsent input. One option is to leave legacy records untouched and offer an explicit recovery
decision. Confirm the intended retention at logout as part of that choice. Verify same-account
cross-tab recovery, an account switch with the same Session, and a lost reply during a transition.

## Preview the impact of changing an Identity's grants

Before confirming a grant or revocation, list the Environments sharing that Identity UID.
Show which policy sets the Identity would gain or lose and which it would retain through
other bindings. For example, if two bindings grant the same policy set, revoking one
should show the remaining binding and its expiry.

## Session view tool schemas generated from their implementations

`sessions/history/shell_calls.ts` mirrors Claude Code's
`Bash` input and the arguments `env/runtime/internal/harnesses/codex/adapter.go` records for `commandExecution` by hand, strictly, so
a field a harness adds sends every such call to the JSON view while the tests still pass.

## Session view UX

Open feedback from the October disclosure review ([#10874](https://github.com/agentydragon/ducktape/pull/10874)):

- Output counts source lines, so a long line that wraps on a phone makes the count understate the height. Open:
  should the label convey the rendered height?
- Stronger failed-call indicators are deferred: a nonzero exit does not always signal trouble.
- Observation and raw-frame layout polish, including narrow wrapping, is deferred.

- **Consider squashing the "observation" naming layer**: not remembered as a deliberate design choice. `Event`
  (`agentplane/proto/event.proto`)'s payload is a `oneof` field literally named `observation`; that name then propagated
  outward into Runtime's observation handling, History's `ReadSessionObservations` and
  `ReadNativeFrames` APIs, and the debug UI
  (`sessions/history/evidence.tsx`'s "Observation N raw frames"). Worth revisiting whether this is a distinction worth
  keeping or whether it should just say "Event" everywhere a stored `Event` is meant.
- **Bubble chrome and the user bubble's blue read as unnecessary decoration**: `.transcript-user-bubble`
  in [`message.css`](../../util/frontend/transcript/message.css) fills the operator's bubble with
  `var(--mantine-color-blue-light)`; feedback
  was grey would do, since role already reads from position (right-aligned) without needing a hue. More broadly,
  consider dropping bubble/card chrome across `EntityCard` altogether -- the user bubble's background, and the
  bordered card an opened tool call or reasoning step gets ([`DisclosureCard`](../../util/frontend/disclosure.tsx)) -- and
  distinguishing rows by their text and a light shade of grey instead, reserving actual color for when it's
  semantically meaningful (as in the prominent-lifecycle Alert and failed-tool-call badge in
  [`cards.tsx`](sessions/history/cards.tsx)).
- **Repeated recovery interruption badges on phones**: review whether multiple `Interrupted` badges in recovery history can be grouped or visually softened while preserving each item's distinct recovery meaning.

## Hidden characters in ordinary Action text

The shared CodeMirror viewer now marks bidi controls, zero-width/default-ignorable characters,
control characters, and Unicode line separators in code-shaped Action arguments, shell commands,
results, and fenced Markdown. It keeps the source text intact and distinguishes bidi/control markers
from quieter formatting markers. Ordinary Action titles and descriptions still render as plain text, and so do a
Session tool call's one-line summaries other than a shell command's (the model's description, a
tool's JSON); decide whether they also need inline markers or an approval-card warning.

## Multi-operator Action outcome notifications

- Consider notifying when an Action is allowed if Agentplane becomes a multi-operator/multi-user system, so operators other than the approver can see that another person approved it.

## System page probes

The System page does not probe the Kubernetes API, whose reachability the app has but does not probe
(the live views show only the watch's freshness). Consider a Kubernetes API probe beside the others in `app/internal/server/runtime.go` if an
operator wants to see it there.

## Environment preset UX

The Environment list selector and the Session form's Environment-derived starting values are
implemented. These workflow additions remain proposals:

- Add a combined **Create Environment and Launch Session** action for the common case. Creating only
  an Environment should continue to store its live preset binding and edited Environment defaults;
  a later Session should use the current Session defaults, with Session edits remaining local.
- Show the Environment's bound preset and whether Session defaults are inherited or overridden on
  its page.
