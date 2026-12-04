# TODO — Agentplane operator frontend

Gaps to close if a workflow needs them; none is committed.

## Identity grants in the Sandbox launch form

Prefer showing grants directly below the Identity picker. A grant applies to the selected
Identity and can affect other Sandboxes that use it.

- For an existing Identity, should the form show its current grants read-only? In that design,
  choosing a preset would leave those grants as they are, even if the preset suggests more.
- Should the form also let the operator explicitly add grants? If so, should that control appear
  only when creating an Identity, or also when selecting an existing one? The form should make
  clear which grants the Identity already has and which the operator is proposing to add.

## Thread tool schemas generated from their implementations

`sessions/shell_calls.ts` mirrors Claude Code's
`Bash` input and the arguments `env/runtime/internal/harnesses/codex/adapter.go` records for `commandExecution` by hand, strictly, so
a field a harness adds sends every such call to the JSON view while the tests still pass.

## Thread view UX

The [October disclosure review](../../debug/thread_view_weirdness.md) records remaining feedback on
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

## Bound reading thread bodies ahead by size

A window reads the bodies of every row it holds (`PayloadShape.readAhead` in `sessions/electric/shape.ts`), but a
payload reference carries `chunk_count` and no byte size, so the only bound on a read ahead is 20 bodies per
read. A large tool output is read, and kept in memory with its thread's retained window, whether or not it is
ever opened. Consider putting `content_bytes`, which the payload manifest already stores, on the reference so the
client can leave bodies past a size to be read when shown, and a memory budget across the retained threads.

## Multi-operator Action outcome notifications

- Consider notifying when an Action is allowed if Agentplane becomes a multi-operator/multi-user system, so operators other than the approver can see that another person approved it.

## System page probes

The System page does not probe the Kubernetes API, whose reachability the app has but does not probe
(the live views show only the watch's freshness). Consider a Kubernetes API probe beside the others in `app/internal/server/runtime.go` if an
operator wants to see it there.
