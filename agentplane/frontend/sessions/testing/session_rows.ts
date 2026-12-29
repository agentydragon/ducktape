import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { EventSchema, ItemKind, RecoveryDisposition, TurnStatus, type Event } from "../../../proto/event_pb";
import { Operation } from "../../../proto/command_pb";
import {
  SessionViewCommandOutcome,
  SessionViewCommandSchema,
  SessionViewConfirmedInputSchema,
  SessionViewEntitySchema,
  SessionViewFeedStatus,
  SessionViewItemSchema,
  SessionViewItemToolCompletionSchema,
  SessionViewItemTextCompletionSchema,
  SessionViewLifecycleSchema,
  SessionViewPayloadField,
  SessionViewPayloadReferenceSchema,
  SessionViewStateSchema,
  type SessionViewEntity,
  type SessionViewPayloadReference,
} from "../../../history_service/api/history_service_pb";
import { IDLE_SESSION, SUSPENDED_SESSION, UNNAMED_STOPPED_SESSION } from "./session_ids";
import { CONVERSATION_EPOCH } from "./session_fixture";
import { SESSIONS, sessionById } from "./session_fixtures";
import { shellCallFixtureData } from "./shell_call_data";

export const CONVERSATION_SOURCE = "visual-runner";
/** Each payload generation's chunks and the cursor of its owner, keyed by `payloadKey`. */
export const payloadBodies: Map<string, { ownerCursor: number; chunks: string[] }> = new Map();

/** `field` is the payload table's name for it, as a chunk shape's path and rows give it. */
export function payloadKey(ownerId: string, field: SessionViewPayloadField | string, generation: string): string {
  return `${ownerId}:${typeof field === "string" ? field : SessionViewPayloadField[field].toLowerCase()}:${generation}`;
}

export function payload(
  ownerCursor: number,
  ownerId: string,
  field: SessionViewPayloadField,
  body: string,
  revisionCursor: number = ownerCursor
): SessionViewPayloadReference {
  const reference = create(SessionViewPayloadReferenceSchema, {
    projectionEpoch: CONVERSATION_EPOCH,
    ownerCursor: BigInt(ownerCursor),
    ownerId,
    field,
    generation: BigInt(ownerCursor),
    revisionCursor: BigInt(revisionCursor),
    chunkCount: 1n,
  });
  payloadBodies.set(payloadKey(ownerId, field, ownerCursor.toString()), { ownerCursor, chunks: [body] });
  return reference;
}

export function entity(
  id: string,
  cursor: number,
  entity: SessionViewEntity["entity"],
  extra: { sessionId?: string } = {}
): SessionViewEntity {
  return create(SessionViewEntitySchema, {
    sessionId: extra.sessionId ?? SESSIONS[0].metadata.sessionId,
    projectionEpoch: CONVERSATION_EPOCH,
    entityId: id,
    cursor: BigInt(cursor),
    revisionCursor: BigInt(cursor),
    entity,
  });
}

/** `row`, as a row of `sessionId`. */
export function inSession(sessionId: string, row: SessionViewEntity): SessionViewEntity {
  return { ...row, sessionId };
}

export function viewState(
  throughCursor: number,
  activeTurn: string | null,
  status: SessionViewFeedStatus = SessionViewFeedStatus.ACTIVE,
  appliedModel: string | null = "harness-claude-model"
): SessionViewEntity {
  return entity("current", throughCursor, {
    case: "viewState",
    value: create(SessionViewStateSchema, {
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

function scopeToSession(sessionId: string, rows: SessionViewEntity[]): SessionViewEntity[] {
  return rows.map((row) => (row.entity.case === "viewState" ? inSession(sessionId, row) : row));
}

function fixtureEvent(observation: MessageInitShape<typeof EventSchema>["observation"]): Event {
  return create(EventSchema, { observation });
}

export function lifecycle(cursor: number, event: Event, sessionId?: string): SessionViewEntity {
  return entity(
    String(cursor),
    cursor,
    { case: "lifecycle", value: create(SessionViewLifecycleSchema, { event }) },
    { sessionId }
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
    sessionId?: string;
  } = {}
): SessionViewEntity {
  const completion =
    extra.complete === false
      ? undefined
      : kind === ItemKind.TOOL_CALL
        ? {
            case: "tool" as const,
            value: create(SessionViewItemToolCompletionSchema, { succeeded: extra.failed !== true }),
          }
        : { case: "text" as const, value: create(SessionViewItemTextCompletionSchema, {}) };
  return entity(
    id,
    cursor,
    {
      case: "item",
      value: create(SessionViewItemSchema, {
        kind,
        toolName: extra.tool ?? "",
        completion,
        recovery: extra.recovery,
        recoveryReason: extra.recoveryReason,
        turnId: extra.turn,
        textRef: text === null ? undefined : payload(cursor, id, SessionViewPayloadField.TEXT, text),
        argumentsRef:
          extra.arguments === undefined
            ? undefined
            : payload(cursor, id, SessionViewPayloadField.ARGUMENTS, extra.arguments),
        outputRef:
          extra.output === undefined ? undefined : payload(cursor, id, SessionViewPayloadField.OUTPUT, extra.output),
      }),
    },
    {
      sessionId: extra.sessionId,
    }
  );
}

export function command(
  cursor: number,
  id: string,
  operation: Operation,
  outcome: SessionViewCommandOutcome,
  options: { reason?: string; text?: string; requestedValue?: string } = {}
): SessionViewEntity {
  return entity(id, cursor, {
    case: "command",
    value: create(SessionViewCommandSchema, {
      operation,
      outcome,
      outcomeCursor: outcome === SessionViewCommandOutcome.PENDING ? undefined : BigInt(cursor),
      outcomeReason: options.reason,
      requestedValue: options.requestedValue,
      inputRef:
        options.text === undefined
          ? undefined
          : payload(cursor, id, SessionViewPayloadField.COMMAND_INPUT, options.text),
    }),
  });
}

export function confirmedInput(
  cursor: number,
  entityId: string,
  harnessMessageId: string,
  originCommandIds: string[],
  text: string,
  { sessionId, turnId }: { sessionId?: string; turnId?: string } = {}
): SessionViewEntity {
  const ownerId = harnessMessageId || `confirmed:${cursor}`;
  return entity(
    entityId,
    cursor,
    {
      case: "confirmedInput",
      value: create(SessionViewConfirmedInputSchema, {
        harnessMessageId,
        originCommandIds,
        turnId,
        inputRef: payload(cursor, ownerId, SessionViewPayloadField.CONFIRMED_INPUT, text),
      }),
    },
    { sessionId }
  );
}

const LONG_REASONING_BODY = Array.from(
  { length: 18 },
  (_, index) =>
    `Pass ${index + 1}: I compare the stored body with the event projection, check each boundary for lost formatting, and keep the complete note available as ordinary Markdown. This section is deliberately long to exercise scrolling inside one disclosure.`
).join("\n\n");

export const fixtureStderr: Event = fixtureEvent({
  case: "harnessStderr",
  value: { data: new TextEncoder().encode("warning: fixture stderr") },
});

export function standardRows(sessionId: string): SessionViewEntity[] {
  const suspended = sessionId === SUSPENDED_SESSION;
  const session = sessionById(sessionId);
  if (!session) throw new Error(`Unknown fixture Session: ${sessionId}`);
  const rows = [
    viewState(
      34,
      suspended ? null : "turn-visual",
      suspended ? SessionViewFeedStatus.ENDED : SessionViewFeedStatus.ACTIVE,
      session.summary.attached?.spec?.model
    ),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "List the repository files.", {
      sessionId,
      turnId: "turn-visual",
    }),
    item(10, "tool-0", ItemKind.TOOL_CALL, null, {
      sessionId,
      tool: "Read",
      arguments: '{"path":"README.md"}',
      output: "# test-repository\n\nRepository instructions are available.",
    }),
    item(
      20,
      "r-1",
      ItemKind.REASONING,
      "I will inspect the repository structure, compare **the relevant implementation and tests**, then confirm which path preserves the existing behavior before proposing a change.",
      { sessionId }
    ),
    item(28, "m-1", ItemKind.ASSISTANT_TEXT, "I found the project files and the relevant tests.", { sessionId }),
    lifecycle(31, fixtureStderr, sessionId),
    item(34, "m-2", ItemKind.ASSISTANT_TEXT, "Next I will read the focused implementation.", {
      sessionId,
      complete: false,
    }),
  ];
  return scopeToSession(sessionId, rows);
}

export const failedTurnEvent: Event = fixtureEvent({
  case: "turnCompleted",
  value: {
    turnId: "failed-turn",
    status: TurnStatus.FAILED,
    error: "Test model request failed: HTTP 429. Quota exhausted for this fixture.",
  },
});

export function failedRows(sessionId: string, afterContent: boolean): SessionViewEntity[] {
  const rows = [
    viewState(afterContent ? 8 : 6, null),
    confirmedInput(4, "failed-input", "failed-input", ["input-failed"], "Inspect the test repository.", {
      sessionId,
      turnId: "failed-turn",
    }),
    ...(afterContent
      ? [
          item(
            6,
            "partial",
            ItemKind.ASSISTANT_TEXT,
            "The first test files are present. Checking the remaining files…",
            { sessionId }
          ),
        ]
      : []),
    lifecycle(afterContent ? 8 : 6, failedTurnEvent, sessionId),
  ];
  return scopeToSession(sessionId, rows);
}

export const interleavedInput = "Also inspect tests.\nKeep the patch small.";
export const interruptedTurnEvent: Event = fixtureEvent({
  case: "turnCompleted",
  value: { turnId: "interleaved-turn", status: TurnStatus.INTERRUPTED, interruptedByCommandId: "interrupt" },
});

export function interleavedRows(sessionId: string): SessionViewEntity[] {
  const rows = [
    viewState(18, null),
    item(3, "tool-1", ItemKind.TOOL_CALL, null, {
      sessionId,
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
        sessionId,
        turn: "interleaved-turn",
      }
    ),
    confirmedInput(10, "coalesced-message", "coalesced-message", ["input-B", "input-C"], interleavedInput, {
      sessionId,
      turnId: "interleaved-turn",
    }),
    item(15, "after-input", ItemKind.ASSISTANT_TEXT, "Continuing with the new model…", {
      sessionId,
      turn: "interleaved-turn",
    }),
    lifecycle(18, interruptedTurnEvent, sessionId),
  ];
  return scopeToSession(sessionId, rows);
}

/** Close-packed command states so the semaphore and its real labels can be inspected on a phone. */
export function commandProgressRows(sessionId: string): SessionViewEntity[] {
  const model = command(2, "progress-model", Operation.CHANGE_MODEL, SessionViewCommandOutcome.PENDING, {
    requestedValue: "test-model-next",
  });
  const effort = command(3, "progress-effort", Operation.CHANGE_REASONING_EFFORT, SessionViewCommandOutcome.FAILED, {
    reason: "Not supported by harness",
    requestedValue: "high",
  });
  const noop = command(4, "progress-noop", Operation.CHANGE_MODEL, SessionViewCommandOutcome.NOOP, {
    reason: "Model already selected",
    requestedValue: "current-model",
  });
  const effected = command(5, "progress-effected", Operation.CHANGE_MODEL, SessionViewCommandOutcome.EFFECTED, {
    requestedValue: "applied-model",
  });
  const input =
    "Please review this change before it goes out. Check the tests and report any unexpected results or regressions.";
  return [
    inSession(sessionId, viewState(5, "t-progress")),
    model,
    effort,
    noop,
    effected,
    command(9, "progress-applied-input", Operation.SUBMIT_INPUT, SessionViewCommandOutcome.EFFECTED, {
      text: input,
    }),
    command(6, "progress-input", Operation.SUBMIT_INPUT, SessionViewCommandOutcome.PENDING, {
      text: input,
    }),
    command(8, "progress-failed-input", Operation.SUBMIT_INPUT, SessionViewCommandOutcome.FAILED, {
      text: input,
      reason: "The harness stopped before processing the message.",
    }),
    command(7, "progress-noop-input", Operation.SUBMIT_INPUT, SessionViewCommandOutcome.NOOP, {
      reason: "Nothing to do",
      text: "Already handled.",
    }),
  ];
}

/** Local and remote pending inputs whose payload references are present but bodies are withheld. */
export function pendingInputEchoRows(sessionId: string): SessionViewEntity[] {
  const local = command(15, "locally-retained", Operation.SUBMIT_INPUT, SessionViewCommandOutcome.PENDING, {
    text: "This browser already knows the text it sent.",
  });
  const remote = command(16, "remote-pending", Operation.SUBMIT_INPUT, SessionViewCommandOutcome.PENDING, {
    text: "This text is still unknown here.",
  });
  payloadBodies.delete(payloadKey("locally-retained", SessionViewPayloadField.COMMAND_INPUT, "15"));
  payloadBodies.delete(payloadKey("remote-pending", SessionViewPayloadField.COMMAND_INPUT, "16"));
  return [inSession(sessionId, viewState(16, "t-input-echo")), local, remote];
}

/**
 * The statuses the main session fixture does not produce on its own: a standalone failed tool call, a
 * run whose reasoning is still streaming beside a tool call, and queued commands. Both runs render
 * folded, which is the point: a run's summary is where its streaming and failed indicators show.
 * The run's first step, at cursor 16, is its anchor. The existing nav/header chrome leaves little
 * vertical room at phone width, so the queued-input dot at the bottom falls off the page; the desktop
 * capture is where every state here is visible.
 */
export function statesRows(sessionId: string, outcomes = false): SessionViewEntity[] {
  const suspended = sessionId === SUSPENDED_SESSION;
  const rows = [
    viewState(28, suspended ? null : "t2", suspended ? SessionViewFeedStatus.ENDED : SessionViewFeedStatus.ACTIVE),
    item(7, "tool-0", ItemKind.TOOL_CALL, null, {
      sessionId,
      tool: "Bash",
      arguments: '{"command":"git branch -d stale"}',
      output: "fatal: branch 'stale' not found.",
      failed: true,
    }),
    item(10, "m-0", ItemKind.ASSISTANT_TEXT, "That branch does not exist.", { sessionId, turn: "t1" }),
    item(16, "r-0", ItemKind.REASONING, "Running the suite twice exposes flaky failures.", {
      sessionId,
      complete: false,
      turn: "t2",
    }),
    item(19, "tool-1", ItemKind.TOOL_CALL, null, {
      sessionId,
      tool: "Bash",
      arguments: '{"command":"bazel test //..."}',
      output: "42 passed",
      turn: "t2",
    }),
    command(
      24,
      "queued-model",
      Operation.CHANGE_MODEL,
      outcomes ? SessionViewCommandOutcome.FAILED : SessionViewCommandOutcome.PENDING,
      {
        reason: outcomes ? "Model unavailable" : undefined,
      }
    ),
    command(
      25,
      "queued-interrupt",
      Operation.INTERRUPT_TURN,
      outcomes ? SessionViewCommandOutcome.NOOP : SessionViewCommandOutcome.PENDING,
      { reason: outcomes ? "Target turn already ended" : undefined }
    ),
    // Admitted and still pending, so it renders inline as a pending message bubble rather than in
    // the pending-commands box below -- see conversation.tsx's pendingSentMessage.
    command(26, "queued-submit", Operation.SUBMIT_INPUT, SessionViewCommandOutcome.PENDING, {
      text: "Continue past the failing test once it lands.",
    }),
    command(27, "failed-submit", Operation.SUBMIT_INPUT, SessionViewCommandOutcome.FAILED, {
      reason: "Runner could not start this turn.",
      text: "Run the rejected input.",
    }),
    command(28, "noop-submit", Operation.SUBMIT_INPUT, SessionViewCommandOutcome.NOOP, {
      reason: "The harness was already stopping.",
      text: "Run the input that was not applied.",
    }),
  ];
  return scopeToSession(sessionId, rows);
}

/** Mirror the screenshot's order: assistant text, a folded run, then an unfinished assistant-text
 * item whose streaming badge renders before its body. Copy is synthetic; only the row states matter. */
export function streamingInterleavedRows(sessionId: string): SessionViewEntity[] {
  const activeTurn = "streaming-turn";
  let cursor = 1;
  const rows: SessionViewEntity[] = [];

  const appendAssistantText = (id: string, text: string, streaming: boolean): void => {
    rows.push(
      item(cursor++, id, ItemKind.ASSISTANT_TEXT, text, {
        sessionId,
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
            sessionId,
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
            sessionId,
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
  return scopeToSession(sessionId, rows);
}

/** Three mundane observations that collapse into one comma-joined row, then a prominent one
 * (harness lost) that stands alone, then one final mundane one -- lone, so it groups with nothing. */
export function lifecycleGroupRows(sessionId: string): SessionViewEntity[] {
  const rows = [
    viewState(50, null),
    lifecycle(10, fixtureEvent({ case: "turnStarted", value: { turnId: "turn-visual" } }), sessionId),
    lifecycle(20, fixtureEvent({ case: "harnessStarted", value: {} }), sessionId),
    lifecycle(
      30,
      fixtureEvent({ case: "turnCompleted", value: { turnId: "turn-visual", status: TurnStatus.COMPLETED } }),
      sessionId
    ),
    lifecycle(40, fixtureEvent({ case: "harnessLost", value: {} }), sessionId),
    lifecycle(50, fixtureEvent({ case: "harnessStarted", value: {} }), sessionId),
  ];
  return scopeToSession(sessionId, rows);
}

export function shortSessionSwitchRows(sessionId: string): SessionViewEntity[] {
  if (sessionId !== IDLE_SESSION && sessionId !== UNNAMED_STOPPED_SESSION) {
    return [inSession(sessionId, viewState(80, null))];
  }
  const rekey = (row: SessionViewEntity, id: string): SessionViewEntity => ({ ...row, entityId: id });
  return [
    inSession(sessionId, viewState(80, null)),
    rekey(lifecycle(1, fixtureEvent({ case: "setupStarted", value: {} }), sessionId), "visual-setup"),
    rekey(
      lifecycle(
        2,
        fixtureEvent({
          case: "setupOutput",
          value: { stream: { case: "stdout", value: new TextEncoder().encode("Workspace sync complete\n") } },
        }),
        sessionId
      ),
      "visual-setup-output"
    ),
    rekey(
      lifecycle(3, fixtureEvent({ case: "setupFinished", value: { exitCode: 0 } }), sessionId),
      "visual-setup-finished"
    ),
    rekey(
      lifecycle(10, fixtureEvent({ case: "turnStarted", value: { turnId: "visual-turn" } }), sessionId),
      "visual-lifecycle-before"
    ),
    rekey(lifecycle(11, fixtureEvent({ case: "harnessStarted", value: {} }), sessionId), "visual-harness-before"),
    confirmedInput(20, "visual-input", "visual-input", [], "Check the short session after switching.", { sessionId }),
    rekey(
      lifecycle(
        30,
        fixtureEvent({ case: "turnCompleted", value: { turnId: "visual-turn", status: TurnStatus.COMPLETED } }),
        sessionId
      ),
      "visual-lifecycle-after"
    ),
    rekey(lifecycle(31, fixtureEvent({ case: "harnessStarted", value: {} }), sessionId), "visual-harness-after"),
    item(40, "visual-reasoning", ItemKind.REASONING, "The history has seven compact rows.", { sessionId }),
    item(50, "visual-answer", ItemKind.ASSISTANT_TEXT, "The short session is ready.", { sessionId }),
    item(60, "visual-tool", ItemKind.TOOL_CALL, null, {
      sessionId,
      tool: "Read",
      arguments: '{"path":"notes.txt"}',
      output: "No additional history is needed.",
    }),
  ];
}

/** Finished long Bash calls amid variable-height messages, matching the browser integration
 * history's content and virtualizer load. Tests choose geometry and perform every gesture. */
export function collapsibleCommandRows(sessionId: string, below: number): SessionViewEntity[] {
  let cursor = 0;
  const message = (prefix: string, index: number) =>
    item(
      ++cursor,
      `${prefix}-${index}`,
      ItemKind.ASSISTANT_TEXT,
      `Window message ${String(index).padStart(3, "0")}: ` + "measured variable-height text ".repeat((index % 4) + 1),
      { sessionId }
    );
  const rows = [
    item(++cursor, "retained-prefix", ItemKind.ASSISTANT_TEXT, "Test retained prefix", { sessionId }),
    ...Array.from({ length: 25 }, (_, index) => message("above", index)),
    ...["a", "b", "c"].map((name) =>
      item(++cursor, `resize-tool-${name}`, ItemKind.TOOL_CALL, null, {
        sessionId,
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
  return [inSession(sessionId, viewState(cursor, null)), ...rows];
}

export function setupRows(sessionId: string, running = false): SessionViewEntity[] {
  const output = (cursor: number, channel: "stdout" | "stderr", text: string) =>
    lifecycle(
      cursor,
      fixtureEvent({
        case: "setupOutput",
        value: { stream: { case: channel, value: new TextEncoder().encode(text) } },
      }),
      sessionId
    );
  return [
    inSession(sessionId, viewState(7, null)),
    lifecycle(1, fixtureEvent({ case: "setupStarted", value: {} }), sessionId),
    output(2, "stderr", "Cloning into project...\nUpdating files: 10%\r"),
    output(3, "stdout", "Workspace ready\n"),
    output(4, "stderr", "Updating files: 80%\r"),
    output(5, "stderr", "Updating files: 100%\n"),
    ...(running
      ? []
      : [
          lifecycle(6, fixtureEvent({ case: "setupFinished", value: { exitCode: 0 } }), sessionId),
          lifecycle(7, fixtureEvent({ case: "harnessStarted", value: {} }), sessionId),
        ]),
  ];
}

/** A standalone reasoning body tall enough to scroll under its sticky heading. */
export function longStandaloneReasoningRows(sessionId: string): SessionViewEntity[] {
  const rows = [
    viewState(24, null),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "What should we try next?", {
      sessionId,
      turnId: "turn-visual",
    }),
    item(20, "r-solo", ItemKind.REASONING, LONG_REASONING_BODY, { sessionId }),
    item(24, "m-1", ItemKind.ASSISTANT_TEXT, "Let's fix the root cause.", { sessionId }),
  ];
  return scopeToSession(sessionId, rows);
}

/** Shell tool calls in the shapes the two harnesses record them: Claude's `Bash` with the model's
 * description, a script past the input's cap, and Codex's joined `bash -lc` command with output past
 * the output's. Neighbouring reasoning keeps them one run. */
export function shellCallRows(sessionId: string): SessionViewEntity[] {
  const calls = shellCallFixtureData();
  const rows = [
    viewState(60, null),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "Check the containers and the holdings.", {
      sessionId,
      turnId: "turn-visual",
    }),
    item(10, "claude-bash", ItemKind.TOOL_CALL, null, {
      sessionId,
      ...calls.containerList,
    }),
    item(20, "r-1", ItemKind.REASONING, "The containers are up, so the holdings query is next.", { sessionId }),
    item(30, "codex-command", ItemKind.TOOL_CALL, null, {
      sessionId,
      ...calls.holdings,
    }),
    item(40, "claude-script", ItemKind.TOOL_CALL, null, {
      sessionId,
      ...calls.failedScript,
    }),
    item(50, "claude-streaming", ItemKind.TOOL_CALL, null, {
      sessionId,
      ...calls.streaming,
    }),
    item(60, "m-1", ItemKind.ASSISTANT_TEXT, "The holdings query returned 24 rows.", { sessionId }),
  ];
  return scopeToSession(sessionId, rows);
}

/** Two reasoning steps with no neighbouring tool call, so each stands alone, both unfinished: one in
 * the turn the harness is running, which is streaming, and one in an earlier turn that ended without
 * finishing it, which is incomplete. */
export function unfinishedReasoningRows(sessionId: string): SessionViewEntity[] {
  const rows = [
    viewState(30, "turn-visual"),
    item(10, "r-stalled", ItemKind.REASONING, "A step its turn ended without finishing.", {
      sessionId,
      complete: false,
      turn: "turn-earlier",
    }),
    item(20, "m-1", ItemKind.ASSISTANT_TEXT, "Between the two steps.", { sessionId, turn: "turn-earlier" }),
    item(30, "r-running", ItemKind.REASONING, "A step the running turn is still working through.", {
      sessionId,
      complete: false,
      turn: "turn-visual",
    }),
  ];
  return scopeToSession(sessionId, rows);
}

/** What a recovery leaves on most of a finished turn: every item retained and finished, none badged. */
function quietRecoveryRows(sessionId: string): SessionViewEntity[] {
  const retained = { sessionId, recovery: RecoveryDisposition.RETAINED };
  const retainedTool = (cursor: number, id: string) =>
    item(cursor, id, ItemKind.TOOL_CALL, null, {
      ...retained,
      tool: "Retained tool",
      arguments: '{"outcome":"succeeded","context":"retained"}',
      output: "Succeeded and retained: no badge",
    });
  return [
    inSession(sessionId, viewState(50, null)),
    retainedTool(10, "retained-tool-1"),
    item(20, "retained-reasoning-in-run", ItemKind.REASONING, "Retained reasoning in a run: no badge", retained),
    retainedTool(30, "retained-tool-2"),
    item(40, "retained-text", ItemKind.ASSISTANT_TEXT, "Retained assistant text: no badge row above it", retained),
    item(50, "retained-reasoning-alone", ItemKind.REASONING, "Retained reasoning on its own: no badge", retained),
  ];
}

export function recoveryRows(sessionId: string, kind: "messages" | "tools" | "quiet"): SessionViewEntity[] {
  if (kind === "quiet") return quietRecoveryRows(sessionId);
  const rows =
    kind === "tools"
      ? [
          item(10, "revised-tool", ItemKind.TOOL_CALL, null, {
            sessionId,
            tool: "Bash",
            complete: false,
            recovery: RecoveryDisposition.REVISED,
            arguments: '{"command":"write-report"}',
          }),
          item(20, "discarded-tool", ItemKind.TOOL_CALL, null, {
            sessionId,
            tool: "Bash",
            output: "Succeeded, then discarded from context",
            recovery: RecoveryDisposition.ABSENT,
          }),
          item(30, "failed-tool", ItemKind.TOOL_CALL, null, {
            sessionId,
            tool: "Retained tool",
            output: "Failed, still in context",
            failed: true,
            recovery: RecoveryDisposition.RETAINED,
          }),
          item(40, "unknown-tool", ItemKind.TOOL_CALL, null, {
            sessionId,
            tool: "Bash",
            complete: false,
            recovery: RecoveryDisposition.UNKNOWN,
            recoveryReason: "The harness history could not be inspected.",
          }),
        ]
      : [
          item(10, "retained-text", ItemKind.ASSISTANT_TEXT, "Retained text, interrupted mid-reply", {
            sessionId,
            complete: false,
            recovery: RecoveryDisposition.RETAINED,
          }),
          item(20, "discarded-text", ItemKind.ASSISTANT_TEXT, "Remember the name in the margin", {
            sessionId,
            complete: false,
            recovery: RecoveryDisposition.ABSENT,
          }),
          item(30, "revised-text", ItemKind.ASSISTANT_TEXT, "This is the text retained for the next turn.", {
            sessionId,
            complete: false,
            recovery: RecoveryDisposition.REVISED,
          }),
          item(
            40,
            "unknown-text",
            ItemKind.ASSISTANT_TEXT,
            "Then she heard the bells of her city, ringing under the floor.",
            {
              sessionId,
              complete: false,
              recovery: RecoveryDisposition.UNKNOWN,
              recoveryReason: "The harness history could not be inspected.",
            }
          ),
        ];
  if (kind === "tools") {
    const { entity: revised } = rows[0];
    if (revised.case !== "item") throw new Error("the revised tool fixture is an item");
    revised.value.outputRef = payload(10, "revised-tool", SessionViewPayloadField.OUTPUT, "aborted");
  }
  return [inSession(sessionId, viewState(40, null)), ...rows];
}
