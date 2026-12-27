# TODO — Agentplane operator frontend

Gaps to close if a workflow needs them; none is committed.

## Authored Threads

Let operators **Close** and **Reopen** a Thread for everyone. Show open Threads by default
and offer **Show closed**. Closing makes the conversation read-only immediately, even mid-turn.
Keep history and drafts, and notify the attached Session without interrupting it.

Consider using the same lifecycle for Sessions and Threads. Threads would have one Closed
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

[LocalCommands](sessions/local_commands.ts) keys unsent commands, retained input echoes and watch
recovery state by Session. Two tabs for one operator can recover the same submission after a lost
reply. The stored records do not identify that operator. In contrast, [history](sessions/thread_cache.ts)
requires a verified account scope, and [drafts](sessions/composer_drafts.ts) keep unverified edits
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

## Identity grants in the Sandbox launch form

Today the form can grant selected policy sets to a newly created Identity. Selecting an existing
Identity uses its current grants. After launch the Sandbox Policies tab can show, grant and revoke
bindings. A change to a shared Identity affects every Sandbox that uses it.

- Should the launch form list an existing Identity's bindings read-only and keep preset suggestions
  confined to new Identities, or offer an explicit way to add grants to an existing Identity?
- Should the same grant control appear for new and existing Identities? Place it below the Identity
  picker and distinguish existing bindings from proposed additions.

## Thread tool schemas generated from their implementations

`sessions/shell_calls.ts` mirrors Claude Code's
`Bash` input and the arguments `env/runtime/internal/harnesses/codex/adapter.go` records for `commandExecution` by hand, strictly, so
a field a harness adds sends every such call to the JSON view while the tests still pass.

## Thread view UX

The [October disclosure review](../debug/thread_view_weirdness.md) records remaining feedback on
wrapped output counts, failure indicators, and the raw-frame layout.

- **Consider squashing the "observation" naming layer**: not remembered as a deliberate design choice. `Event`
  (`agentplane/proto/event.proto`)'s payload is a `oneof` field literally named `observation`; that name then propagated
  outward into Runtime's observation handling, History's `ReadSessionObservations` and
  `ReadNativeFrames` APIs, and the debug UI
  (`sessions/thread_evidence.tsx`'s "Observation N raw frames"). Worth revisiting whether this is a distinction worth
  keeping or whether it should just say "Event" everywhere a stored `Event` is meant.
- **Bubble chrome and the user bubble's blue read as unnecessary decoration**: `.transcript-user-bubble`
  (`util/frontend/transcript/message.css` ~line 5) fills the operator's bubble with `var(--mantine-color-blue-light)`; feedback
  was grey would do, since role already reads from position (right-aligned) without needing a hue. More broadly,
  consider dropping bubble/card chrome across `EntityCard` altogether -- the user bubble's background, and the
  bordered card an opened tool call or reasoning step gets (`DisclosureCard` in `util/frontend/disclosure.tsx`) -- and distinguishing rows
  by their text and a light shade of grey instead, reserving actual color for when it's semantically meaningful
  (as the prominent-lifecycle `Alert color="red"` at ~line 717 and the failed-tool-call `Badge color="red"` at
  ~line 847 of `sessions/thread_cards.tsx` already do).
- **Repeated recovery interruption badges on phones**: review whether multiple `Interrupted` badges in recovery history can be grouped or visually softened while preserving each item's distinct recovery meaning.

## Hidden characters in ordinary Action text

The shared CodeMirror viewer now marks bidi controls, zero-width/default-ignorable characters,
control characters, and Unicode line separators in code-shaped Action arguments, shell commands,
results, and fenced Markdown. It keeps the source text intact and distinguishes bidi/control markers
from quieter formatting markers. Ordinary Action titles and descriptions still render as plain text, and so do a
thread tool call's one-line summaries other than a shell command's (the model's description, a
tool's JSON); decide whether they also need inline markers or an approval-card warning.

## Multi-operator Action outcome notifications

- Consider notifying when an Action is allowed if Agentplane becomes a multi-operator/multi-user system, so operators other than the approver can see that another person approved it.

## System page probes

The System page does not probe the Kubernetes API, whose reachability the app has but does not probe
(the live views show only the watch's freshness). Consider a Kubernetes API probe beside the others in `app/internal/server/runtime.go` if an
operator wants to see it there.
