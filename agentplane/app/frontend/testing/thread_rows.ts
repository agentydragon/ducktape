import { create, fromJson, toJson, type JsonValue, type MessageInitShape } from "@bufbuild/protobuf";
import { EventSchema, ItemKind, RecoveryDisposition, TurnStatus, type Event } from "../../../proto/event_pb";
import { Operation } from "../../../proto/command_pb";
import {
  ThreadCommandOutcome,
  ThreadCommandSchema,
  ThreadConfirmedInputSchema,
  ThreadFeedStatus,
  ThreadItemSchema,
  ThreadItemToolCompletionSchema,
  ThreadItemTextCompletionSchema,
  ThreadLifecycleSchema,
  ThreadPayloadField,
  ThreadPayloadReferenceSchema,
  ThreadViewStateSchema,
  type ThreadEntity,
  type ThreadPayloadReference,
} from "../../../history_service/api/history/history_service_pb";
import { electricEntityVariant } from "../sessions/testing/electric_entity";
import { IDLE_THREAD, SUSPENDED_THREAD, UNNAMED_STOPPED_THREAD } from "./thread_ids";
import { CONVERSATION_EPOCH } from "./thread_fixture";
import { THREADS, THREADS_WITH_SANDBOXES } from "./threads";

export const CONVERSATION_SOURCE = "visual-runner";
export const payloadBodies: Map<string, string> = new Map<string, string>();

function payloadKey(ownerId: string, field: ThreadPayloadField, generation: string): string {
  return `${ownerId}:${ThreadPayloadField[field].toLowerCase()}:${generation}`;
}

export function payload(
  ownerCursor: number,
  ownerId: string,
  field: ThreadPayloadField,
  body: string,
  revisionCursor: number = ownerCursor
): ThreadPayloadReference {
  const reference = create(ThreadPayloadReferenceSchema, {
    projectionEpoch: CONVERSATION_EPOCH,
    ownerCursor: BigInt(ownerCursor),
    ownerId,
    field,
    generation: BigInt(ownerCursor),
    revisionCursor: BigInt(revisionCursor),
    chunkCount: 1n,
  });
  payloadBodies.set(payloadKey(ownerId, field, ownerCursor.toString()), body);
  return reference;
}

export function entity(
  id: string,
  cursor: number,
  entity: ThreadEntity["entity"],
  extra: { threadId?: string } = {}
): Record<string, unknown> {
  const { kind, pending, state } = electricEntityVariant(entity);
  return {
    thread_id: extra.threadId ?? THREADS[0].metadata.threadId,
    projection_epoch: CONVERSATION_EPOCH,
    entity_kind: kind,
    entity_id: id,
    cursor: String(cursor),
    revision_cursor: String(cursor),
    pending,
    state,
  };
}

export function viewState(
  throughCursor: number,
  activeTurn: string | null,
  status: ThreadFeedStatus = ThreadFeedStatus.ACTIVE,
  appliedModel: string | null = "harness-claude-model"
): Record<string, unknown> {
  return entity("current", throughCursor, {
    case: "viewState",
    value: create(ThreadViewStateSchema, {
      controls: {
        appliedModel: appliedModel ?? undefined,
        activeTurnId: activeTurn ?? undefined,
        harnessState: activeTurn === null ? "stopped" : "running",
      },
      operational: {
        status,
        lastVerifiedCursor: BigInt(throughCursor),
      },
    }),
  });
}

function scopeToThread(threadId: string, rows: Record<string, unknown>[]): Record<string, unknown>[] {
  return rows.map((row) => (row.entity_kind === "view_state" ? { ...row, thread_id: threadId } : row));
}

function fixtureEvent(observation: MessageInitShape<typeof EventSchema>["observation"]): Event {
  return create(EventSchema, { observation });
}

export function lifecycle(cursor: number, event: Event, threadId?: string): Record<string, unknown> {
  return entity(
    String(cursor),
    cursor,
    { case: "lifecycle", value: create(ThreadLifecycleSchema, { event }) },
    { threadId }
  );
}

export function item(
  cursor: number,
  id: string,
  kind: ItemKind,
  text: string | null,
  extra: {
    tool?: string;
    arguments?: string;
    output?: string;
    failed?: boolean;
    recovery?: RecoveryDisposition;
    recoveryReason?: string;
    complete?: boolean;
    turn?: string;
    threadId?: string;
  } = {}
): Record<string, unknown> {
  const completion =
    extra.complete === false
      ? undefined
      : kind === ItemKind.TOOL_CALL
        ? {
            case: "tool" as const,
            value: create(ThreadItemToolCompletionSchema, { succeeded: extra.failed !== true }),
          }
        : { case: "text" as const, value: create(ThreadItemTextCompletionSchema, {}) };
  return entity(
    id,
    cursor,
    {
      case: "item",
      value: create(ThreadItemSchema, {
        kind,
        toolName: extra.tool ?? "",
        completion,
        recovery: extra.recovery,
        recoveryReason: extra.recoveryReason,
        turnId: extra.turn,
        textRef: text === null ? undefined : payload(cursor, id, ThreadPayloadField.TEXT, text),
        argumentsRef:
          extra.arguments === undefined
            ? undefined
            : payload(cursor, id, ThreadPayloadField.ARGUMENTS, extra.arguments),
        outputRef:
          extra.output === undefined ? undefined : payload(cursor, id, ThreadPayloadField.OUTPUT, extra.output),
      }),
    },
    {
      threadId: extra.threadId,
    }
  );
}

export function command(
  cursor: number,
  id: string,
  operation: Operation,
  outcome: ThreadCommandOutcome,
  options: { reason?: string; text?: string; requestedValue?: string } = {}
): Record<string, unknown> {
  return entity(id, cursor, {
    case: "command",
    value: create(ThreadCommandSchema, {
      operation,
      outcome,
      outcomeCursor: outcome === ThreadCommandOutcome.PENDING ? undefined : BigInt(cursor),
      outcomeReason: options.reason,
      requestedValue: options.requestedValue,
      inputRef:
        options.text === undefined ? undefined : payload(cursor, id, ThreadPayloadField.COMMAND_INPUT, options.text),
    }),
  });
}

export function confirmedInput(
  cursor: number,
  entityId: string,
  harnessMessageId: string,
  originCommandIds: string[],
  text: string,
  { threadId, turnId }: { threadId?: string; turnId?: string } = {}
): Record<string, unknown> {
  const ownerId = harnessMessageId || `confirmed:${cursor}`;
  return entity(
    entityId,
    cursor,
    {
      case: "confirmedInput",
      value: create(ThreadConfirmedInputSchema, {
        harnessMessageId,
        originCommandIds,
        turnId,
        inputRef: payload(cursor, ownerId, ThreadPayloadField.CONFIRMED_INPUT, text),
      }),
    },
    { threadId }
  );
}

const LONG_REASONING_BODY = Array.from(
  { length: 18 },
  (_, index) =>
    `Pass ${index + 1}: I compare the stored body with the event projection, check each boundary for lost formatting, and keep the complete note available as ordinary Markdown. This section is deliberately long to exercise scrolling inside one disclosure.`
).join("\n\n");

export function standardRows(
  threadId: string,
  longReasoningPreview: boolean,
  longReasoningBody: boolean
): Record<string, unknown>[] {
  const suspended = threadId === SUSPENDED_THREAD;
  const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
  if (!thread) throw new Error(`Unknown fixture Thread: ${threadId}`);
  const rows = [
    viewState(
      34,
      suspended ? null : "turn-visual",
      suspended ? ThreadFeedStatus.ENDED : ThreadFeedStatus.ACTIVE,
      thread.summary.attached?.spec?.model
    ),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "List the repository files.", {
      threadId,
      turnId: "turn-visual",
    }),
    item(10, "tool-0", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Read",
      arguments: '{"path":"README.md"}',
      output: "# test-repository\n\nRepository instructions are available.",
    }),
    item(
      20,
      "r-1",
      ItemKind.REASONING,
      longReasoningBody
        ? LONG_REASONING_BODY
        : longReasoningPreview
          ? "I will compare the projected row with its source payload. **The streamed body must retain its Markdown formatting** while the one-line preview clips what does not fit. I will verify the fetch path and expanded content before changing behavior. ".repeat(
              2
            )
          : "I will inspect the repository structure, compare **the relevant implementation and tests**, then confirm which path preserves the existing behavior before proposing a change.",
      { threadId }
    ),
    item(28, "m-1", ItemKind.ASSISTANT_TEXT, "I found the project files and the relevant tests.", { threadId }),
    lifecycle(
      31,
      fixtureEvent({ case: "harnessStderr", value: { data: new TextEncoder().encode("warning: fixture stderr") } }),
      threadId
    ),
    item(34, "m-2", ItemKind.ASSISTANT_TEXT, "Next I will read the focused implementation.", {
      threadId,
      complete: false,
    }),
  ];
  return scopeToThread(threadId, rows);
}

/** A tool run with a consecutive group of empty reasoning summaries between its calls. */
export function consecutiveReasoningRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(70, null),
    item(10, "reasoning-group-tool-before", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: JSON.stringify({ command: "agentplane actions submit sandbox/exec" }),
    }),
    item(20, "reasoning-group-empty-1", ItemKind.REASONING, "", { threadId }),
    item(30, "reasoning-group-empty-2", ItemKind.REASONING, "", { threadId }),
    item(40, "reasoning-group-empty-3", ItemKind.REASONING, "", { threadId }),
    item(50, "reasoning-group-tool-after", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: JSON.stringify({ command: "agentplane actions submit kubernetes_admin/pods_log" }),
    }),
    item(60, "reasoning-group-answer", ItemKind.ASSISTANT_TEXT, "The log check is complete.", { threadId }),
  ];
  return scopeToThread(threadId, rows);
}

export function failedRows(threadId: string, afterContent: boolean): Record<string, unknown>[] {
  const error = "Test model request failed: HTTP 429. Quota exhausted for this fixture.";
  const event = fixtureEvent({
    case: "turnCompleted",
    value: { turnId: "failed-turn", status: TurnStatus.FAILED, error },
  });
  const rows = [
    viewState(afterContent ? 8 : 6, null),
    confirmedInput(4, "failed-input", "failed-input", ["input-failed"], "Inspect the test repository.", {
      threadId,
      turnId: "failed-turn",
    }),
    ...(afterContent
      ? [
          item(
            6,
            "partial",
            ItemKind.ASSISTANT_TEXT,
            "The first test files are present. Checking the remaining files…",
            { threadId }
          ),
        ]
      : []),
    lifecycle(afterContent ? 8 : 6, event, threadId),
  ];
  return scopeToThread(threadId, rows);
}

export function interleavedRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(18, null),
    item(3, "tool-1", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Read",
      arguments: '{"path":"README.md"}',
      output: "README opened",
    }),
    item(
      8,
      "before-input",
      ItemKind.ASSISTANT_TEXT,
      "I checked the current files before processing the queued messages.",
      {
        threadId,
        turn: "interleaved-turn",
      }
    ),
    confirmedInput(
      10,
      "coalesced-message",
      "coalesced-message",
      ["input-B", "input-C"],
      "Also inspect tests.\nKeep the patch small.",
      { threadId, turnId: "interleaved-turn" }
    ),
    item(15, "after-input", ItemKind.ASSISTANT_TEXT, "Continuing with the new model…", {
      threadId,
      turn: "interleaved-turn",
    }),
    lifecycle(
      18,
      fixtureEvent({
        case: "turnCompleted",
        value: { turnId: "interleaved-turn", status: TurnStatus.INTERRUPTED, interruptedByCommandId: "interrupt" },
      }),
      threadId
    ),
  ];
  return scopeToThread(threadId, rows);
}

/** Close-packed command states so the semaphore and its real labels can be inspected on a phone. */
export function commandProgressRows(threadId: string): Record<string, unknown>[] {
  const model = command(2, "progress-model", Operation.CHANGE_MODEL, ThreadCommandOutcome.PENDING, {
    requestedValue: "test-model-next",
  });
  const effort = command(3, "progress-effort", Operation.CHANGE_REASONING_EFFORT, ThreadCommandOutcome.FAILED, {
    reason: "Not supported by harness",
    requestedValue: "high",
  });
  const noop = command(4, "progress-noop", Operation.CHANGE_MODEL, ThreadCommandOutcome.NOOP, {
    reason: "Model already selected",
    requestedValue: "current-model",
  });
  const effected = command(5, "progress-effected", Operation.CHANGE_MODEL, ThreadCommandOutcome.EFFECTED, {
    requestedValue: "applied-model",
  });
  const input =
    "Please review this change before it goes out. Check the tests and report any unexpected results or regressions.";
  return [
    { ...viewState(5, "t-progress"), thread_id: threadId },
    model,
    effort,
    noop,
    effected,
    command(9, "progress-applied-input", Operation.SUBMIT_INPUT, ThreadCommandOutcome.EFFECTED, {
      text: input,
    }),
    command(6, "progress-input", Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
      text: input,
    }),
    command(8, "progress-failed-input", Operation.SUBMIT_INPUT, ThreadCommandOutcome.FAILED, {
      text: input,
      reason: "The harness stopped before processing the message.",
    }),
    command(7, "progress-noop-input", Operation.SUBMIT_INPUT, ThreadCommandOutcome.NOOP, {
      reason: "Nothing to do",
      text: "Already handled.",
    }),
  ];
}

/** Local and remote pending inputs whose payload references are present but bodies are withheld. */
export function pendingInputEchoRows(threadId: string): Record<string, unknown>[] {
  const local = command(15, "locally-retained", Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
    text: "This browser already knows the text it sent.",
  });
  const remote = command(16, "remote-pending", Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
    text: "This text is still unknown here.",
  });
  payloadBodies.delete(payloadKey("locally-retained", ThreadPayloadField.COMMAND_INPUT, "15"));
  payloadBodies.delete(payloadKey("remote-pending", ThreadPayloadField.COMMAND_INPUT, "16"));
  return [{ ...viewState(16, "t-input-echo"), thread_id: threadId }, local, remote];
}

/**
 * The statuses the main thread fixture does not produce on its own: a standalone failed tool call, a
 * run whose reasoning is still streaming beside a tool call, and queued commands. Both runs render
 * folded, which is the point: a run's summary is where its streaming and failed indicators show.
 * The run's first step, at cursor 16, is its anchor. The existing nav/header chrome leaves little
 * vertical room at phone width, so the queued-input dot at the bottom falls off the page; the desktop
 * capture is where every state here is visible.
 */
export function statesRows(threadId: string, outcomes = false): Record<string, unknown>[] {
  const suspended = threadId === SUSPENDED_THREAD;
  const rows = [
    viewState(28, suspended ? null : "t2", suspended ? ThreadFeedStatus.ENDED : ThreadFeedStatus.ACTIVE),
    item(7, "tool-0", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: '{"command":"git branch -d stale"}',
      output: "fatal: branch 'stale' not found.",
      failed: true,
    }),
    item(10, "m-0", ItemKind.ASSISTANT_TEXT, "That branch does not exist.", { threadId, turn: "t1" }),
    item(16, "r-0", ItemKind.REASONING, "Running the suite twice exposes flaky failures.", {
      threadId,
      complete: false,
      turn: "t2",
    }),
    item(19, "tool-1", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: '{"command":"bazel test //..."}',
      output: "42 passed",
      turn: "t2",
    }),
    command(
      24,
      "queued-model",
      Operation.CHANGE_MODEL,
      outcomes ? ThreadCommandOutcome.FAILED : ThreadCommandOutcome.PENDING,
      {
        reason: outcomes ? "Model unavailable" : undefined,
      }
    ),
    command(
      25,
      "queued-interrupt",
      Operation.INTERRUPT_TURN,
      outcomes ? ThreadCommandOutcome.NOOP : ThreadCommandOutcome.PENDING,
      { reason: outcomes ? "Target turn already ended" : undefined }
    ),
    // Admitted and still pending, so it renders inline as a pending message bubble rather than in
    // the pending-commands box below -- see conversation.tsx's pendingSentMessage.
    command(26, "queued-submit", Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
      text: "Continue past the failing test once it lands.",
    }),
    command(27, "failed-submit", Operation.SUBMIT_INPUT, ThreadCommandOutcome.FAILED, {
      reason: "Runner could not start this turn.",
      text: "Run the rejected input.",
    }),
    command(28, "noop-submit", Operation.SUBMIT_INPUT, ThreadCommandOutcome.NOOP, {
      reason: "The harness was already stopping.",
      text: "Run the input that was not applied.",
    }),
  ];
  return scopeToThread(threadId, rows);
}

/** Mirror the screenshot's order: assistant text, a folded run, then an unfinished assistant-text
 * item whose streaming badge renders before its body. Copy is synthetic; only the row states matter. */
export function streamingInterleavedRows(threadId: string): Record<string, unknown>[] {
  const activeTurn = "streaming-turn";
  let cursor = 1;
  const rows: Record<string, unknown>[] = [];

  const appendAssistantText = (id: string, text: string, streaming: boolean): void => {
    rows.push(
      item(cursor++, id, ItemKind.ASSISTANT_TEXT, text, {
        threadId,
        complete: !streaming,
        turn: activeTurn,
      })
    );
  };

  const appendRun = (prefix: string, toolCalls: number, reasoningSteps: number, failedTool?: number): void => {
    for (let index = 0; index < Math.max(toolCalls, reasoningSteps); index++) {
      if (index < toolCalls) {
        const failed = index === failedTool;
        rows.push(
          item(cursor++, `${prefix}-tool-${index}`, ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Search",
            output: failed ? "The fixture marks this tool call as failed." : undefined,
            failed,
            turn: activeTurn,
          })
        );
      }
      if (index < reasoningSteps)
        rows.push(
          item(cursor++, `${prefix}-reasoning-${index}`, ItemKind.REASONING, "Evaluating the latest results.", {
            threadId,
            turn: activeTurn,
          })
        );
    }
  };

  appendAssistantText(
    "previous-response",
    "Understood — fold it into basic itself, not into default_policies alongside it. That's the better shape: basic is \"what every agent can do\", and the API server is part of that. Let me look at basic's construction and every reference to KUBERNETES_POLICY, because folding it in makes the separate policy a lie unless I delete it too.",
    false
  );
  appendRun("large-run", 32, 17);
  appendAssistantText(
    "streaming-response-1",
    "Understood — folding it into basic rather than defaulting a separate policy. Let me check what asserts on the policy set before I move the rule.",
    true
  );
  appendRun("small-run-1", 2, 1);
  appendAssistantText(
    "streaming-response-2",
    'Understood — that\'s a different and better shape: basic is "the self-identity plumbing every agent needs", and the API server belongs in it. Let me check what merging it would touch, then do it.',
    true
  );
  appendRun("failed-run", 2, 1, 0);
  appendAssistantText(
    "streaming-response-3",
    "Understood — that's a different and better shape: basic is the floor, and Kubernetes reach is part of the floor. Let me check what that implies before editing.",
    true
  );
  appendRun("small-run-2", 3, 2);
  appendAssistantText(
    "streaming-response-4",
    'Understood — the rule belongs in basic, and the separate Kubernetes policy should be removed with it. I\'ll make the change and verify the result.\n\n```python\nanswer = "ready"\nprint(answer)',
    true
  );
  rows.unshift(viewState(cursor - 1, activeTurn));
  return scopeToThread(threadId, rows);
}

/** Three mundane observations that collapse into one comma-joined row, then a prominent one
 * (harness lost) that stands alone, then one final mundane one -- lone, so it groups with nothing. */
export function lifecycleGroupRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(50, null),
    lifecycle(10, fixtureEvent({ case: "turnStarted", value: { turnId: "turn-visual" } }), threadId),
    lifecycle(20, fixtureEvent({ case: "harnessStarted", value: {} }), threadId),
    lifecycle(
      30,
      fixtureEvent({ case: "turnCompleted", value: { turnId: "turn-visual", status: TurnStatus.COMPLETED } }),
      threadId
    ),
    lifecycle(40, fixtureEvent({ case: "harnessLost", value: {} }), threadId),
    lifecycle(50, fixtureEvent({ case: "harnessStarted", value: {} }), threadId),
  ];
  return scopeToThread(threadId, rows);
}

export function shortThreadSwitchRows(threadId: string): Record<string, unknown>[] {
  if (threadId !== IDLE_THREAD && threadId !== UNNAMED_STOPPED_THREAD) {
    return [{ ...viewState(80, null), thread_id: threadId }];
  }
  const rekey = (row: Record<string, unknown>, id: string) => ({ ...row, entity_id: id });
  return [
    { ...viewState(80, null), thread_id: threadId },
    rekey(lifecycle(1, fixtureEvent({ case: "setupStarted", value: {} }), threadId), "visual-setup"),
    rekey(
      lifecycle(
        2,
        fixtureEvent({
          case: "setupOutput",
          value: { stream: { case: "stdout", value: new TextEncoder().encode("Workspace sync complete\n") } },
        }),
        threadId
      ),
      "visual-setup-output"
    ),
    rekey(
      lifecycle(3, fixtureEvent({ case: "setupFinished", value: { exitCode: 0 } }), threadId),
      "visual-setup-finished"
    ),
    rekey(
      lifecycle(10, fixtureEvent({ case: "turnStarted", value: { turnId: "visual-turn" } }), threadId),
      "visual-lifecycle-before"
    ),
    rekey(lifecycle(11, fixtureEvent({ case: "harnessStarted", value: {} }), threadId), "visual-harness-before"),
    confirmedInput(20, "visual-input", "visual-input", [], "Check the short thread after switching.", { threadId }),
    rekey(
      lifecycle(
        30,
        fixtureEvent({ case: "turnCompleted", value: { turnId: "visual-turn", status: TurnStatus.COMPLETED } }),
        threadId
      ),
      "visual-lifecycle-after"
    ),
    rekey(lifecycle(31, fixtureEvent({ case: "harnessStarted", value: {} }), threadId), "visual-harness-after"),
    item(40, "visual-reasoning", ItemKind.REASONING, "The history has seven compact rows.", { threadId }),
    item(50, "visual-answer", ItemKind.ASSISTANT_TEXT, "The short thread is ready.", { threadId }),
    item(60, "visual-tool", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Read",
      arguments: '{"path":"notes.txt"}',
      output: "No additional history is needed.",
    }),
  ];
}

/** Finished long Bash calls amid variable-height messages, matching the browser integration
 * history's content and virtualizer load. Tests choose geometry and perform every gesture. */
export function collapsibleCommandRows(threadId: string, below: number): Record<string, unknown>[] {
  let cursor = 0;
  const message = (prefix: string, index: number) =>
    item(
      ++cursor,
      `${prefix}-${index}`,
      ItemKind.ASSISTANT_TEXT,
      `Window message ${String(index).padStart(3, "0")}: ` + "measured variable-height text ".repeat((index % 4) + 1),
      { threadId }
    );
  const rows = [
    item(++cursor, "retained-prefix", ItemKind.ASSISTANT_TEXT, "Test retained prefix", { threadId }),
    ...Array.from({ length: 25 }, (_, index) => message("above", index)),
    ...["a", "b", "c"].map((name) =>
      item(++cursor, `resize-tool-${name}`, ItemKind.TOOL_CALL, null, {
        threadId,
        tool: "Bash",
        arguments: JSON.stringify({
          command: Array.from({ length: 24 }, (_, index) => `echo command line ${index}`).join("\n"),
          description: `Run tool ${name}`,
        }),
        output: Array.from({ length: 60 }, (_, index) => `output line ${index}`).join("\n"),
      })
    ),
    ...Array.from({ length: below }, (_, index) => message("below", index)),
  ];
  return [{ ...viewState(cursor, null), thread_id: threadId }, ...rows];
}

export function setupRows(threadId: string, running = false): Record<string, unknown>[] {
  const output = (cursor: number, channel: "stdout" | "stderr", text: string) =>
    lifecycle(
      cursor,
      fixtureEvent({
        case: "setupOutput",
        value: { stream: { case: channel, value: new TextEncoder().encode(text) } },
      }),
      threadId
    );
  return [
    { ...viewState(7, null), thread_id: threadId },
    lifecycle(1, fixtureEvent({ case: "setupStarted", value: {} }), threadId),
    output(2, "stderr", "Cloning into project...\nUpdating files: 10%\r"),
    output(3, "stdout", "Workspace ready\n"),
    output(4, "stderr", "Updating files: 80%\r"),
    output(5, "stderr", "Updating files: 100%\n"),
    ...(running
      ? []
      : [
          lifecycle(6, fixtureEvent({ case: "setupFinished", value: { exitCode: 0 } }), threadId),
          lifecycle(7, fixtureEvent({ case: "harnessStarted", value: {} }), threadId),
        ]),
  ];
}

/** One user turn answered with a fenced Python code block, so Markdown's syntax highlighting of a
 * registered language renders the way tool-call Arguments/Output already do. */
export function codeFenceRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(20, null),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "Add type hints to the greet function.", {
      threadId,
      turnId: "turn-visual",
    }),
    item(
      20,
      "m-code",
      ItemKind.ASSISTANT_TEXT,
      'Done. The signature now declares its types explicitly:\n\n```python\ndef greet(name: str) -> str:\n    return f"Hello, {name}!"\n```\n',
      { threadId }
    ),
  ];
  return scopeToThread(threadId, rows);
}

/** A reasoning step with no neighboring tool call, so `historyRows` never folds it into a run and
 * `EntityCard` renders it directly -- the standalone case, distinct from `standardRows`'s reasoning
 * step, which sits right after a tool call and so is always part of a run. */
export function standaloneReasoningRows(
  threadId: string,
  longPreview: boolean,
  codeFence: boolean,
  longBody: boolean
): Record<string, unknown>[] {
  const reasoning = codeFence
    ? [
        "> Check",
        "",
        "| State | Count |",
        "| --- | --- |",
        "| Ready | 2 |",
        "",
        "- Parsed",
        "- Complete",
        "",
        "```python",
        "def greet(name: str) -> str:",
        '    return f"Hello, {name}!"',
        "```",
        "",
        "The complete result remains available when expanded.",
      ].join("\n")
    : longBody
      ? LONG_REASONING_BODY
      : longPreview
        ? "The [projection path](https://example.test/projection) may explain this result. I should **verify it** before adding a retry or changing client behavior. The latest observations still disagree, so I need to compare the source payload with its projected row before changing the client."
        : "Weighing which path to try next.";
  const rows = [
    viewState(24, null),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "What should we try next?", {
      threadId,
      turnId: "turn-visual",
    }),
    item(20, "r-solo", ItemKind.REASONING, reasoning, { threadId }),
    item(24, "m-1", ItemKind.ASSISTANT_TEXT, "Let's fix the root cause.", { threadId }),
  ];
  return scopeToThread(threadId, rows);
}

/** The command Codex records for a script it ran through a shell: the argv, joined, with the script
 * double-quoted. */
function codexShellCommand(script: string): string {
  return `/bin/bash -lc "${script.replace(/["\\$`]/g, "\\$&")}"`;
}

const LONG_QUERY_SCRIPT = [
  `curl -sS -u 'test-user:test-credential' --data-urlencode "query=WITH latest AS (SELECT DISTINCT ON (account_id, security_id) account_id, security_id, institution_value, captured_at FROM holding_snapshots ORDER BY account_id, security_id, captured_at DESC, id DESC)`,
  `SELECT l.institution_name, a.name AS account, s.name AS security, round(sum(h.institution_value)::numeric, 2) AS market_value FROM latest h JOIN accounts a ON a.account_id = h.account_id JOIN links l ON l.item_id = a.item_id LEFT JOIN securities s ON s.security_id = h.security_id GROUP BY 1, 2, 3 ORDER BY market_value DESC" http://test-pgweb.example/api/query`,
].join(" ");

const LONG_SCRIPT = [
  "set -euo pipefail",
  ...Array.from({ length: 16 }, (_, index) => `echo "step ${index + 1}: $(date -Is)" >> /tmp/test-progress.log`),
  "tail -n 3 /tmp/test-progress.log",
].join("\n");

/** Shell tool calls in the shapes the two harnesses record them: Claude's `Bash` with the model's
 * description, a script past the input's cap, and Codex's joined `bash -lc` command with output past
 * the output's. Neighbouring reasoning keeps them one run. */
export function shellCallRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(60, null),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "Check the containers and the holdings.", {
      threadId,
      turnId: "turn-visual",
    }),
    item(10, "claude-bash", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: JSON.stringify({
        command: "docker ps --all --format 'table {{.Names}}\\t{{.Status}}'",
        description: "List every container and its status",
      }),
      output: "NAMES\tSTATUS\ntest-web\tUp 3 hours\ntest-db\tUp 3 hours (healthy)",
    }),
    item(20, "r-1", ItemKind.REASONING, "The containers are up, so the holdings query is next.", { threadId }),
    item(30, "codex-command", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "commandExecution",
      arguments: JSON.stringify({ command: codexShellCommand(LONG_QUERY_SCRIPT), cwd: "/test-workspace" }),
      output: JSON.stringify(
        Array.from({ length: 24 }, (_, index) => ({
          institution_name: "Test Bank",
          account: `Test Account ${index + 1}`,
          market_value: (1000 - index * 17.5).toFixed(2),
        })),
        null,
        2
      ),
    }),
    item(40, "claude-script", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: JSON.stringify({ command: LONG_SCRIPT, timeout: 120000 }),
      output: "step 14\nstep 15\nstep 16",
      failed: true,
    }),
    item(50, "claude-streaming", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: '{"command": "bazel test //agentplane/...", "descri',
      complete: false,
    }),
    item(60, "m-1", ItemKind.ASSISTANT_TEXT, "The holdings query returned 24 rows.", { threadId }),
  ];
  return scopeToThread(threadId, rows);
}

/** Two reasoning steps with no neighbouring tool call, so each stands alone, both unfinished: one in
 * the turn the harness is running, which is streaming, and one in an earlier turn that ended without
 * finishing it, which is incomplete. */
export function unfinishedReasoningRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(30, "turn-visual"),
    item(10, "r-stalled", ItemKind.REASONING, "A step its turn ended without finishing.", {
      threadId,
      complete: false,
      turn: "turn-earlier",
    }),
    item(20, "m-1", ItemKind.ASSISTANT_TEXT, "Between the two steps.", { threadId, turn: "turn-earlier" }),
    item(30, "r-running", ItemKind.REASONING, "A step the running turn is still working through.", {
      threadId,
      complete: false,
      turn: "turn-visual",
    }),
  ];
  return scopeToThread(threadId, rows);
}

/** What a recovery leaves on most of a finished turn: every item retained and finished, none badged. */
function quietRecoveryRows(threadId: string): Record<string, unknown>[] {
  const retained = { threadId, recovery: RecoveryDisposition.RETAINED };
  const retainedTool = (cursor: number, id: string) =>
    item(cursor, id, ItemKind.TOOL_CALL, null, {
      ...retained,
      tool: "Retained tool",
      arguments: '{"outcome":"succeeded","context":"retained"}',
      output: "Succeeded and retained: no badge",
    });
  return [
    { ...viewState(50, null), thread_id: threadId },
    retainedTool(10, "retained-tool-1"),
    item(20, "retained-reasoning-in-run", ItemKind.REASONING, "Retained reasoning in a run: no badge", retained),
    retainedTool(30, "retained-tool-2"),
    item(40, "retained-text", ItemKind.ASSISTANT_TEXT, "Retained assistant text: no badge row above it", retained),
    item(50, "retained-reasoning-alone", ItemKind.REASONING, "Retained reasoning on its own: no badge", retained),
  ];
}

export function recoveryRows(threadId: string, kind: "messages" | "tools" | "quiet"): Record<string, unknown>[] {
  if (kind === "quiet") return quietRecoveryRows(threadId);
  const rows =
    kind === "tools"
      ? [
          item(10, "revised-tool", ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Bash",
            complete: false,
            recovery: RecoveryDisposition.REVISED,
            arguments: '{"command":"write-report"}',
          }),
          item(20, "discarded-tool", ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Bash",
            output: "Succeeded, then discarded from context",
            recovery: RecoveryDisposition.ABSENT,
          }),
          item(30, "failed-tool", ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Retained tool",
            output: "Failed, still in context",
            failed: true,
            recovery: RecoveryDisposition.RETAINED,
          }),
          item(40, "unknown-tool", ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Bash",
            complete: false,
            recovery: RecoveryDisposition.UNKNOWN,
            recoveryReason: "The harness history could not be inspected.",
          }),
        ]
      : [
          item(10, "retained-text", ItemKind.ASSISTANT_TEXT, "Retained text, interrupted mid-reply", {
            threadId,
            complete: false,
            recovery: RecoveryDisposition.RETAINED,
          }),
          item(20, "discarded-text", ItemKind.ASSISTANT_TEXT, "Remember the name in the margin", {
            threadId,
            complete: false,
            recovery: RecoveryDisposition.ABSENT,
          }),
          item(30, "revised-text", ItemKind.ASSISTANT_TEXT, "This is the text retained for the next turn.", {
            threadId,
            complete: false,
            recovery: RecoveryDisposition.REVISED,
          }),
          item(
            40,
            "unknown-text",
            ItemKind.ASSISTANT_TEXT,
            "Then she heard the bells of her city, ringing under the floor.",
            {
              threadId,
              complete: false,
              recovery: RecoveryDisposition.UNKNOWN,
              recoveryReason: "The harness history could not be inspected.",
            }
          ),
        ];
  if (kind === "tools") {
    const state = fromJson(ThreadItemSchema, rows[0].state as JsonValue);
    rows[0].state = toJson(
      ThreadItemSchema,
      create(ThreadItemSchema, {
        ...state,
        outputRef: payload(10, "revised-tool", ThreadPayloadField.OUTPUT, "aborted"),
      })
    );
  }
  return [{ ...viewState(40, null), thread_id: threadId }, ...rows];
}
