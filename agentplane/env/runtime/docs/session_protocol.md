# Runtime Session protocol

Runtime owns native Session state, adapters, durable records and journals. This document
records the current Session behavior and its producer side of History ingress. Environment identity,
bootstrap, public control observation and lifecycle aggregation belong to Environment Runtime.

The shared Session messages are in [`session.proto`](../../../proto/session.proto).
[HarnessHost](../../../harness_host/harness_host.proto) defines Session RPCs.
[Environment Runtime](../control/environment_runtime.proto) defines environment control.

## Sessions

- A session is one native conversation. Its id is client-chosen, up to 128 characters of
  `[A-Za-z0-9._-]` starting alphanumeric, and the Runtime keeps its session log under
  `<state_dir>/sessions/<session_id>/`, with Claude's own persistence for a Claude Session. Codex
  persists every Codex Session of the Runtime in one Codex home, `<state_dir>/codex/`.
- Each Claude Session runs its own harness process. Every Codex Session is one thread of the
  Runtime's one Codex app-server, started when a Codex Session first needs a harness. Its command
  line and Codex home apply to every Codex Session; each thread carries its own Session's working
  directory, instructions, model, reasoning effort and tool environment, including the notification
  destination. A native frame naming a thread is recorded only in that thread's Session, a
  sub-agent's in its root's; a frame naming none, and the app-server's stderr (to the Runtime's own stderr while no Session is hosted), is recorded in every
  Codex Session the app-server hosts. Interrupting one Session's turn leaves the others running. An
  app-server exit ends every hosted Session's harness: each records `HarnessExited` and, with an
  active turn, `PROCESS_LOST`, and resumes its thread when it next needs a harness.
- Native Codex plugins, app connectors, lifecycle hooks and skill-triggered MCP dependency
  installation are disabled. Native Codex product analytics, feedback submission and startup update
  checks are disabled.
- `CreateSession` with an unknown id durably reserves the session from `spec`; `spec.cwd` must be
  absolute. With a known id it confirms the reservation: the `spec` must equal the stored one.
  Opening never starts a harness. Later admitted execution work starts it in the background, and the
  Runtime returns that command's admission without waiting for startup. A harness that does not
  survive its launch and handshake produces durable launch-failure and command-failure events.
- An unknown session may select one setup script on `CreateSession`. The source is retained with the
  session record so an identical retry can resume a first reservation that failed before
  publication. The Runtime creates `spec.cwd`, executes the script with `/bin/sh -eu` from that
  directory after bootstrap succeeds, and records started, stdout/stderr, and terminal events in
  the session's durable Event log. `CreateSession` does not wait for setup. The harness starts only
  after setup exits successfully and a command is admitted. After a restart, a setup that was still
  running is recorded as interrupted before the Session is published; its retained source is never
  replayed. A failed or interrupted setup is terminal for that session and is never rerun. A
  different setup source is refused. Start a new session to try again.
  The persisted `SessionRecords` COSI resource retains the source verbatim for retry comparisons.
- `spec.instructions` are the session's standing instructions: what the session is for, and the
  orders that hold for every turn of it. They reach the model appended to the harness's own system
  prompt, so each harness keeps its coding-agent policy. A caller's empty task leaves the platform part. They are
  fixed for the session's life. The Runtime composes them from the deployment's platform instructions
  (`environment-runtime.json`’s `platform_instructions`), the public Session ID and the caller's task,
  in that order; callers supply only the task. They are fixed because a `spec` supplied on reopening
  must equal the stored one.
  Platform guidance supplies deployment service addresses and essential constraints; detailed
  Action workflows are available through `agentplane guide /actions/index.md`; Notification workflows are available through `agentplane guide /notifications/index.md`.
- For a Claude Session the Runtime asks the workload-authenticated LLM ingress for `ModelConfig` when a
  session or model selection is made. Its `total_context_budget_tokens` is a client
  budget shared by input and output, not a provider maximum or an output request cap.
  The Runtime sets Claude's `CLAUDE_CODE_MAX_CONTEXT_TOKENS` from it; routes without an override use
  the harness's normal metadata. The resolved value is retained in the Runtime's session record so a
  resume uses the same compaction window. Claude model changes across different resolved windows
  require a new session.
- Codex takes no budget from the Runtime: its provider names the ingress model catalog
  (`/agentplane/codex/models` on the model endpoint's origin), and each turn uses the entry for the
  turn's model slug, so a model change across windows is allowed and an edited catalog reaches a
  running Codex before its next turn. A route without an entry gets Codex's metadata for an unknown model.
- A session survives the Runtime process. A Runtime that starts on a state directory loads every
  session in it; what the previous Runtime had running is reported as lost (below).
- `ListSessions` returns every session in the state directory with its spec, harness state,
  setup state, active turn, and last cursor, so a client that keeps no record of its own finds them again.

## Event ingress

The [Runtime starts one ingress stream per Session](../../../docs/runner_control.md#event-ingress).
It records each latest acknowledgement in the retained store and publishes it through the
`IngressAcks` COSI resource for lifecycle observation. A local journal read, wait, or
acknowledgement persistence failure fails the Runtime.

## Events

Every observation is delivered in a common `EventEntry`: the Runtime's session log assigns a dense
cursor from 1 and a stable source id plus source sequence in its `origin`. Cursors order a
particular serving log; an importer may assign a different cursor without changing the origin or
event. The event has a timestamp. Derived events name the `Native` events they came from in
`source_sequences`; the harness frames themselves are delivered verbatim, in both directions, so
harness-native detail is one lookup away.

The journal records `TurnCompleted` only when its turn id matches the active-turn checkpoint;
stale and duplicate completion notifications are no-ops. A native frame that carried one remains
retained verbatim as `Native`.

| Family  | Events                                                                                                                                                     |
| ------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| harness | `HarnessStarted` (resumed, pid), `HarnessLaunchFailed`, `HarnessExited` (exit code, stopped by the Runtime), `HarnessLost`, `HarnessStderr` (one raw read) |
| command | `CommandAdmitted`, `CommandFailed`, `CommandNoop`, `HarnessUserMessageConfirmed`, `ModelChanged`, `ReasoningEffortChanged`                                 |
| turn    | `TurnStarted`, `TurnCompleted` (`COMPLETED`, `INTERRUPTED`, `FAILED`, `PROCESS_LOST`)                                                                      |
| item    | `ItemStarted` (assistant text, reasoning, tool call), `TextDelta`, `ToolArgumentsDelta`, `ToolArguments`, `ToolOutputDelta`, `ItemCompleted`               |
| native  | `Native` (direction, exact line)                                                                                                                           |

Connection-loss behavior pinned by `native/{claude,codex}/test_connection_loss.py` and
[`test_turns.py`](../../e2e/test_turns.py): with the Runtime driving the
real harnesses against scripted model endpoints, both survive native retry exhaustion before
content as one admitted input and one `FAILED` turn, then accept another input successfully.
After a visible partial text delta and lost stream, both harnesses can retry successfully;
Claude switches to a non-streaming model request for that retry. These tests do not establish
HTTP-error behavior or app archive/UI presentation of failures.

Items are the units of assistant output within a turn. Text and reasoning items stream `TextDelta`
and complete with their full text; tool calls stream their arguments where the harness does,
report the complete `ToolArguments`, stream output where the harness does, and complete with the
harness's outcome. Tool names and argument shapes are the harness's own.

## Native protocol models

[`internal/harnesses/codex/protocol`](../internal/harnesses/codex/protocol/) generates Go models at
build time with Quicktype from schemas exported by the same pinned Codex executable used by the
native tests. Requests, responses, notifications, known item payloads and the `thread/items/list`
pages that reconciliation reads use these models. Method and item dispatch keep a raw JSON boundary
for unknown variants; recorded native frames are never reconstructed from decoded models. Schema
export and JavaScript code generation are build dependencies only.

Claude stream events and assistant content blocks use the Anthropic Go SDK's discriminated unions.
Consumed variants are checked with strict JSON decoding because the SDK's response decoder tolerates
malformed fields. Tool inputs use the SDK's raw-field metadata to preserve whitespace, numeric tokens
and explicit `null`. Claude Code control packets use the standard-library-only
`claude-agent-sdk-go/types` envelopes and matching subtype structs. Local extensions cover
`appendSystemPrompt`, interrupt metadata, model/effort changes, raw tool inputs and explicit null
reply fields. User tool results have their own wire type.

## Commands and effects

- A `Command` is client-chosen and idempotent. The Runtime commits the full command and its
  `CommandAdmitted` Event together. Admission means the Runtime owns trying to process that exact command;
  it does not claim a native effect or a scheduling category. Malformed commands are transport
  errors and have no admission event.
- A later causal event is the terminal result: `HarnessUserMessageConfirmed`, `ModelChanged`, `ReasoningEffortChanged`,
  an interrupted `TurnCompleted`, `CommandFailed`, or `CommandNoop`. Re-submitting an already
  journaled command id does not dispatch it again. Restart recovery is a separate boundary:
  it replays committed Events unchanged and reconciles nonterminal commands with their original ids.
  Native execution before durable effect evidence is not proven duplicate-free across restart, so a
  dispatch-planned command without terminal evidence remains pending instead of being resent.
- `SubmitInput` is terminal only when the harness confirms its causal delivery. Its receipt names
  the native message/correlation id, text, turn id, and every originating command id. Claude's
  normal request carries its representative input UUID on `stream_event.message_start`; compatible
  queued inputs may be newline-joined under that UUID, with bookkeeping replay frames for their
  followers. While a Claude tool is active, later inputs instead join the tool-result continuation
  and Claude emits neither a user echo nor an input UUID: the Runtime reports the tool-result id plus
  the exact following `started` cohort as the causal evidence. Codex's `turn/start` response can
  merely accept input into a running turn; it is not delivery evidence. The Runtime supplies the
  command ID as `clientUserMessageId` and confirms the input when Codex records the corresponding
  `userMessage` item. On resume and after a turn ends with unresolved inputs, it checks paginated
  native history using the same client ID. A missing, incomplete or ambiguous item leaves the
  command unresolved; legacy items without an ID are not matched by text or replayed.
- `InterruptTurn` is terminal when the named turn reports `INTERRUPTED`, whose
  `interrupted_by_command_id` names the command. If the turn is already over it is a `CommandNoop`.
- `ChangeModel` and `ChangeReasoningEffort` have causal `ModelChanged` and
  `ReasoningEffortChanged` Events that confirm the change. Callers cannot select a timing boundary.
  - Claude sends `set_model` or `apply_flag_settings` with `effortLevel` and waits for the
    corresponding successful control response. A refusal fails that command. The pinned CLI
    accepts a model change during an active turn. The [native tests](../../../native/claude/test_active_turn.py)
    check the next model request.
  - Codex selects the latest pending value of each setting for the next `turn/start`.
    Superseded requests end as `CommandNoop`. A successful response confirms the selected
    settings. A refusal fails those commands and their accompanying input. The caller must
    let the next input through while a setting is pending.
  - The [Runtime tests](../../e2e/test_turns.py) check admission, confirmation and the actual
    upstream effort for both harnesses.
- A Claude model change is rejected with a new-session diagnostic when the current and requested routes
  have different configured context windows, including a transition between a configured and
  unlisted route. Same-window changes and changes between unlisted models keep their existing
  behavior. This keeps the per-process context and compaction limit aligned with the route for the
  lifetime of its native thread; start a new session to use a different window.

## Durability and restart

The retained COSI record stores the admission-time model and reasoning effort. The journal checkpoint
stores confirmed changes atomically with `ModelChanged` / `ReasoningEffortChanged` and their terminal
command receipts. Session reads and reopen spec comparisons use the effective configuration from
that checkpoint, including after restart. An uncommitted outcome cannot publish new configuration;
a committed outcome needs no second-store repair. Dispatch markers remain durable on rollback, so
an uncertain native effect is not retried to reconcile configuration.

- Runtime holds the exclusive lock on `<state_dir>/runtime-resources.db` throughout the environment
  lifetime, including Host native cleanup, worker joins and journal close. Runtime alone owns the
  `EnvironmentSeals` COSI resource; Host never clears or adopts that resource. Runtime releases the
  database only after its child domains are fenced.
- Production Pods explicitly select PID1 supervision and reject Runtime startup outside container
  PID 1. Embedded Host shares Runtime's PID1 supervisor for native helpers. Normal Host
  `NativeStopped` reports prove its native cleanup; abnormal Runtime exit alone does not prove that
  escaped process groups are gone.
  One reaper owns direct-child exit statuses and adopted orphans; native leaders never compete
  with an `exec.Cmd.Wait` goroutine. Leader exit kills its remaining group; completion waits until
  the group disappears. Stop sends TERM, then KILL after its grace budget. The container runtime's
  observed exit fences escaped process groups. A lock acquisition or force-deleted Pod's API
  disappearance does not prove that
  outer fence. Replacement after node loss or force deletion
  requires a prior-container or external node/storage fence.
  [Supervision](../supervision/docs/supervision.md#pid-1-and-the-outer-fence) describes these boundaries.
- In VMs every native launch is a systemd transient `Type=exec` service, bound to the Runtime unit,
  with `Restart=no` and five-second stop grace. A condition requires the owning service invocation's
  marker in its systemd-managed runtime directory; delayed requests from a previous invocation
  cannot execute after replacement. Systemd contains descendants across process-group changes.
  Runtime reports completion only after the service is inactive/failed and its execution
  domain is empty. Native services do not inherit the state-owner descriptor: a replacement may
  acquire the lock after Runtime death and open its lifecycle store. Its COSI scope controller must
  discover and fence prior units in the explicit Sandbox/state owner scope before the process
  controller admits native work. It verifies each unit's expected slice and leaves unrelated units alone. A lost or
  canceled launch reply is resolved by fencing that same launch identity, never by issuing a
  second launch. A status-read timeout on a connected manager retries without declaring native
  exit or releasing ownership. Manager disconnection remains a fencing barrier, preventing
  successors and seals until the native domain is proven empty.
  [Supervision](../supervision/docs/supervision.md) describes the resource hierarchy and backend boundary.
- The supported state mount is the checked-in node-local `piraeus-hdd-local` PVC. A remote or
  otherwise unreliable locking filesystem is unsupported rather than a substitute cross-host
  fencing authority.
- A command admission and its public Event commit atomically. A terminal outcome and its public
  Event also commit atomically, including every origin of a coalesced user message. Recovery
  retains their exact payloads and association; it does not reconstruct missing receipt Events.
- Every public Event, including native frames and streaming deltas, crosses the Runtime storage
  durability fence before it becomes available to followers. Reopening the surviving state volume
  preserves the published prefix with the same payloads and cursors. Session metadata and journal
  filenames are persisted before the session publishes Events. This relies on the filesystem and
  storage honoring successful synchronization; it does not cover destruction of the state volume.
- A failed or cancelled journal transaction publishes no new Event and prevents further appends
  through that writer. Followers see an error after their recorded prefix; recovery requires
  reopening the journal. The interrupted transaction may or may not survive, but cannot reuse a cursor
  already published for another Event. Harness output recording failures stop the harness.
- Journal writes wait up to five seconds for SQLite locks held by external readers, including online
  backups. A failed commit rolls back its transaction to release locks while keeping the writer failed;
  this does not resume execution or publish any uncommitted Events.
- A Runtime that finds a session it had running reports `HarnessLost`, then `TurnCompleted` with
  `PROCESS_LOST` if a turn was active. It replays committed Events unchanged and automatically
  starts the harness in the background to reconcile remaining admitted commands. A dispatched command
  with no terminal evidence remains pending; a missing response is not a failure or proof that retry
  is safe. Command dispatch returns after the native write; correlated response Events advance the
  command state and release later response-dependent commands. If a response was committed before the
  restart, recovery translates it and settles the command. A planned interruption without terminal
  evidence also remains pending because the Runtime cannot know whether it reached the harness.
  Unanswered Codex requests recovered from the journal do not block fresh input; their commands
  remain pending and are never resent. Newly sent requests gate later input until their responses
  are recorded.
- A Runtime that finds a session whose setup had started without a terminal event records
  `SetupInterrupted`. It never executes that script again. The Pod container-runtime fence or VM startup fencing barrier prevents a replacement
  from opening journals or running work while a surviving setup child remains.
- A harness that exits on its own is reported the same way, as `HarnessExited` with the exit code
  instead of `HarnessLost`.
- A Runtime that receives SIGTERM stops every running harness without interrupting an active turn
  first. Pods close stdin, then use SIGTERM and SIGKILL with five seconds per step. VMs close stdin
  and request systemd stop, with five seconds after SIGTERM before SIGKILL. Runtime records `HarnessExited` with `stopped_by_runner`, then exits. Whatever supervises the
  Runtime must allow it at least twenty seconds before killing it; a harness killed outright is `HarnessLost` on the next start instead.

## Interrupted turns and continuation recovery

The Runtime reports `ConversationReconciled` after an ordinary interruption and after native
resume, before delivering subsequent input. It covers the most recent completed turn and any
later interrupted turns on resume; an ordinary interruption covers that turn. Each previously
observed item is `RETAINED`, `ABSENT`, `REVISED` (with its continuing content), or `UNKNOWN`
(with a reason). These are point-in-time statements about continuation, not guarantees against
future compaction. Native interpretation belongs to the Runtime adapter; clients consume the
same dispositions for every harness.

Codex reconciliation requires `paginated` history, checked from `thread/start` or `thread/resume`.
It pages `thread/items/list` with a native `turnId`, at most 100 items per response. An ordinary
interruption reads that turn; resume reads the most recent completed turn and later turns from the
Runtime journal. An item that finishes in a later turn adds its original owning turn to the reads.
An entirely unobserved window needs no RPCs. When validating earlier items, later turns still
need a scoped compaction check even if their items were not observed. One history snapshot serves
all turns of a resume. There is no private
Codex file/database reader or legacy-format fallback. Unsupported history, an incomplete/invalid
page sequence, or a compaction marker in the inspected window produces `UNKNOWN`. Unsupported tools
and command executions without a fully observed completed result also remain `UNKNOWN`; API
display output cannot establish the synthetic model continuation of an interrupted command.

Interruption reconciliation runs outside native stdout translation, so the shared Codex reader can
deliver history responses. Subsequent input waits until the reconciliation report is committed.

Process loss first ends the active turn as `PROCESS_LOST` and reports its items `UNKNOWN`.
Explicit resume replaces those decisions using surviving native evidence. An unreadable or
unsupported native history stays `UNKNOWN`; absence of evidence does not establish `ABSENT`.
Unknown recovery does not prevent the user from continuing, but it provides no context guarantee.

Observed text, arguments, outputs, and execution results remain in the event archive. A fold
keeps absent/unknown items with their disposition; revised content becomes the item's current
payload revision. Reconciliation never marks a tool successful or failed, undoes a known result,
or reissues an old call. Losing a tool's context does not mean its side effects were undone, and
receiving synthetic interruption content does not prove how execution ended.

`//agentplane/app:test_bridge` checks streaming text, active tool execution, and a completed tool
followed by streaming text, each interrupted normally, stopped/resumed, and killed/resumed.
Both native harnesses run against asserting model endpoints. Tests compare recovery dispositions
and materialized Thread payloads with the next model request, and verify that recovery does not
repeat a shell side effect. This does not establish exact equality for harness-private context,
reasoning, compaction, or unmodeled tools.

`//agentplane/env/e2e:test_restart` additionally checks turn-scoped Codex RPCs across failed-turn
resume and live interruption. Its 101-reasoning-item fixture forces pagination and compares the
actual next model request, while an unrelated older turn must not be fetched. Unit tests cover
cross-turn ownership, mode and cursor failures, compaction barriers, and stdout/scheduler ordering.

## Standing instructions across a resume

The Runtime supplies the Session's stored standing instructions at every native start or cold resume,
so they remain model-visible after later compaction. Resuming native execution for a Session still uses the same stored
spec; the Runtime does not expose instruction editing.

- **Claude Code:** `appendSystemPrompt` in each `initialize` request.
- **Codex:** `developerInstructions` in both `thread/start` and `thread/resume`. Resume initially
  replays the stored developer message, but compaction regenerates that message from the resumed
  configuration. Replaying the old message on the first resumed turn does not establish that the
  configuration needed by a later compaction was restored.

The Runtime integration test covers automatic compaction in the same process, after a Runtime
restart, and after quiesce/resume under a new incarnation. The Sandbox suspend/resume system test
also checks the continuation request after compaction following actual Pod replacement.

## What the harnesses do not promise

- Claude Code serializes transcript appends, but enqueue acceptance is not a durability fence.
  Explicit flush, terminal result, and orderly shutdown fence pending writes; a harness killed
  outright can lose the conversation since its last completed fence. The Runtime stops harnesses by
  closing stdin, and the Runtime's own termination does the same for every session, so the pod's
  SIGTERM path gives Claude an orderly flush opportunity but does not turn an earlier
  `CommandAdmitted` into proof of native persistence. See
  the [native source findings](../../../native/docs/claude_source_findings.md#transcript-writer-static-inspection-of-21252).
- Codex reports no aggregated output for a shell command that outlived its first read, and keeps a
  streamed model connection open after an interrupt; neither changes the events above.
- Native approval prompts, user dialogs, and hook callbacks never block a turn. Claude Code runs
  with explicit `--permission-mode bypassPermissions`, so its automatic classifier does not
  decide tool permissions. The Runtime answers every `can_use_tool` request allow;
  `hook_callback` and any unrecognised control request get an
  error answer. Codex runs under `approval_policy: never`, so no approval request arrives; a server
  request that does (approval, user input, elicitation) is refused with a JSON-RPC error.

## Harness-originated messages

Native subagents are enabled but are not Agentplane Sessions. Their received frames stay in the
root Session's raw log; they do not create normalized items, start or complete its turns, or
acknowledge its pending inputs. Codex translated notifications must carry the root thread ID.
Claude frames with `parent_tool_use_id` and `task_*` system notices are raw-only. Native control
requests and RPC responses still get their normal handling. Root delegation items and results
are normalized, including Codex `agentsStates`. A Codex v2 `subAgentActivity` tool result reports
that the activity was observed, not child success; unknown activity kinds remain raw-only.
There is no child discovery, attachment, or independent control in the Session protocol.

A harness says things of its own: a hook's feedback, a compaction boundary, a status or warning
notice, the `<system-reminder>` context Claude Code adds to a turn. Every one of them reaches the
log as a `Native` event, verbatim — that is what "delivered in both directions" above means. None
of them is derived into an item, so a client reading only the item events does not see them, and
what a client that reads `Native` has to work with differs by harness:

- **Claude Code.** `system` frames (`compact_boundary`, `notification`, `informational`) and any
  frame outside the wire union parse and then fall through the adapter's dispatch. `<system-reminder>`
  blocks have only ever been observed in the request the harness sends upstream, which the
  recording proxy sees and the Runtime does not; whether the harness also emits them on stdout is
  unknown. Hook events need `--include-hook-events`, which the Runtime does not pass, and a
  `hook_callback` control request is refused so the turn cannot block on it.
- **Codex.** Notifications (`thread/compacted`, `hook/started`, `hook/completed`, `warning`,
  `deprecationNotice`) fall through dispatch the same way. Item-shaped ones do not: `contextCompaction`
  and `hookPrompt` reach `UnknownItem` and are emitted as **tool calls** named after the item type,
  so they already appear in a conversation view, mislabelled.

The hook wire surface above is observed live only by the capture probe's `hooks` and `hooks_deny`
scenarios ([hooks](../../../docs/hooks.md)); the scripted tests and the Runtime run with
hooks off, so the Runtime's own handling of it is read off the harnesses' schemas.

## Not covered yet

- Log compaction or retention; a session log grows for the session's lifetime.
- Determining whether an incomplete tool call caused side effects outside the harness process group.
- Duplicate-free recovery when native execution precedes durable Runtime evidence.

### History-independent recovery and replay

- Session recovery reads a durable checkpoint, not all historical events. The checkpoint and
  event publication boundary commit atomically with each event and command outcome.
- Each ingress push reads bounded pages from durable storage. A slow ingress does not accumulate
  a private copy of the intervening history in Runtime memory.
- Historical command identities and debug checkpoints remain queryable in durable storage;
  in-memory scheduling tracks outstanding work and releases terminal commands.
- These bounds exclude the native harness process and the size of individual events and
  outstanding work. Native harness resume may still read its own history.
