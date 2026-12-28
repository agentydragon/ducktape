import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampAgo } from "./clock";
import { LocalCommands } from "../sessions/commands/local_commands";
import {
  SessionDispatcherService,
  DispatchSchema,
  DispatchWorksetSchema,
  DeliveryState,
  ListSessionDispatchesResponse_Coverage,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { ThreadCommandOutcome, type ThreadEntity } from "../../history_service/api/history_service_pb";
import { CommandSchema, Operation } from "../../proto/command_pb";
import { ItemKind } from "../../proto/event_pb";
import { RUNNING_THREAD } from "./thread_ids";
import { THREADS } from "./threads";
import { command, confirmedInput, item, viewState } from "./thread_rows";
import { AppService, type CommandNoticeRevision } from "../../app/api/app_service_pb";
import { rpcRoute, UNANSWERED } from "./fetch_mock";
import { rpcWatch } from "./network";
import type { RpcRoute } from "./connect_fetch";

const COMMAND_TARGET: { environmentUid: string } = {
  environmentUid: "0f9c1d2e-0000-4000-8000-00000000a1b2",
};

const queuedReasons: Map<string, string> = new Map();
const dispatchWorksets: Map<string, MessageInitShape<typeof DispatchWorksetSchema>> = new Map();
const dispatchDetails: Map<string, MessageInitShape<typeof DispatchSchema>> = new Map();
const noticeAcknowledgements: Map<
  string,
  Array<{ notice: CommandNoticeRevision; acknowledgedAt: Timestamp }>
> = new Map();

/** RPC fixtures for command admission and Dispatcher delivery state. */
export function commandRoutes(flags: ReadonlySet<string>): RpcRoute[] {
  return [
    rpcRoute(SessionDispatcherService.method.batchGetDispatches, (input) => ({
      results: input.commandIds.map((commandId) => {
        const detail = dispatchDetails.get(commandId);
        if (!detail || detail.sessionId !== input.sessionId)
          return { commandId, result: { case: "notFound" as const, value: {} } };
        const receipt = { ...detail, receiptVersion: detail.receiptVersion ?? 1n };
        const value = create(DispatchSchema, { ...COMMAND_TARGET, ...receipt });
        return {
          commandId,
          result: { case: "dispatch" as const, value },
        };
      }),
    })),
    // These scenes seed browser-local commands with no corresponding stored records.
    rpcRoute(SessionDispatcherService.method.listSessionDispatches, ({ sessionId }) => {
      const dispatches = [...dispatchDetails.values()]
        .filter((row) => row.sessionId === sessionId && String(row.commandId).startsWith("4d396206-"))
        .reverse()
        .map((row) => {
          const { command: _original, ...summary } = row;
          return create(DispatchSchema, { ...COMMAND_TARGET, ...summary });
        });
      return { coverage: ListSessionDispatchesResponse_Coverage.RETAINED_DISPATCH_ROWS, dispatches };
    }),
    rpcRoute(SessionDispatcherService.method.getDispatch, (input) => ({
      dispatch: create(DispatchSchema, { ...COMMAND_TARGET, ...dispatchDetails.get(input.commandId) }),
    })),
    rpcRoute(AppService.method.listCommandNoticeAcknowledgements, (input) => ({
      acknowledgements: (noticeAcknowledgements.get(input.threadId) ?? []).filter(({ notice }) =>
        input.executionFailures ? notice.outcomeCursor !== undefined : notice.receiptVersion !== undefined
      ),
    })),
    rpcRoute(AppService.method.batchGetCommandNoticeAcknowledgements, (input) => {
      const acknowledgements = (noticeAcknowledgements.get(input.threadId) ?? []).filter(({ notice }) =>
        input.notices.some(
          (item) =>
            item.commandId === notice.commandId &&
            item.receiptVersion === notice.receiptVersion &&
            item.outcomeCursor === notice.outcomeCursor
        )
      );
      return { acknowledgements };
    }),
    rpcRoute(AppService.method.acknowledgeCommandNotice, (input) => {
      if (!input.notice) throw new Error("Acknowledgement requires a notice");

      noticeAcknowledgements.set(input.threadId, [
        { notice: input.notice, acknowledgedAt: timestampAgo(0) },
        ...(noticeAcknowledgements.get(input.threadId) ?? []),
      ]);
      return {};
    }),
    rpcRoute(SessionDispatcherService.method.watchDispatches, (input, signal) => {
      const worksetId = input.worksetSessionId;
      if (worksetId) {
        return rpcWatch(
          [
            {
              frame: {
                case: "workset" as const,
                value: create(DispatchWorksetSchema, {
                  sessionId: worksetId,
                  ...dispatchWorksets.get(worksetId),
                }),
              },
              resumeToken: "visual-workset",
            },
          ],
          signal
        );
      }
      if (flags.has("dispatchWatchUnavailable")) {
        throw new ConnectError("Dispatcher temporarily unavailable", Code.Unavailable);
      }
      return rpcWatch(
        [
          ...(input.filter?.commandIds ?? []).map((commandId) => ({
            frame: {
              case: "dispatch" as const,
              value: create(
                DispatchSchema,
                dispatchDetails.get(commandId) ?? {
                  commandId,
                  sessionId: input.filter?.scope.case === "sessionId" ? input.filter.scope.value : undefined,
                  ...COMMAND_TARGET,
                  state: DeliveryState.QUEUED_IN_DISPATCHER,
                  reason: queuedReasons.get(commandId) ?? "sandbox_resuming",
                  updatedAt: timestampAgo(1_000),
                }
              ),
            },
            resumeToken: `visual-dispatch-${commandId}`,
          })),
          { frame: { case: "caughtUp" as const, value: {} }, resumeToken: "visual-dispatch-checkpoint" },
        ],
        signal
      );
    }),
    // No runner here admits a command, so one the page delivers on load stays unadmitted.
    ...[
      SessionDispatcherService.method.submitInput,
      SessionDispatcherService.method.changeModel,
      SessionDispatcherService.method.changeReasoningEffort,
      SessionDispatcherService.method.interruptTurn,
    ].map((method) =>
      rpcRoute(method, () => {
        if (flags.has("commandAdmissionTimedOut")) {
          throw new ConnectError("deadline exceeded", Code.DeadlineExceeded);
        }
        if (flags.has("commandSubmissionRefused")) {
          throw new ConnectError("Permission denied by Dispatcher", Code.PermissionDenied);
        }
        return UNANSWERED;
      })
    ),
  ];
}

export async function rememberInput(text: string): Promise<void> {
  await new LocalCommands(THREADS[2].metadata.threadId).remember(
    create(CommandSchema, { commandId: "locally-retained", operation: { case: "submitInput", value: { text } } })
  );
}

export async function rememberSettledCommands(): Promise<void> {
  // A settled command shows while the browser that sent it still holds it.
  const local = new LocalCommands(THREADS[2].metadata.threadId);
  await local.remember(
    create(CommandSchema, {
      commandId: "queued-model",
      operation: { case: "changeModel", value: { model: "next-model" } },
    })
  );
  await local.remember(
    create(CommandSchema, {
      commandId: "queued-interrupt",
      operation: { case: "interruptTurn", value: { turnId: "t2" } },
    })
  );
}

/** An input command the browser sent, and the state and reason the Dispatcher reports for it. */
async function rememberDispatched(
  threadId: string,
  commandId: string,
  text: string,
  { state, reason }: { state: DeliveryState; reason: string }
): Promise<void> {
  const command = create(CommandSchema, { commandId, operation: { case: "submitInput", value: { text } } });
  const local = new LocalCommands(threadId);
  await local.remember(command);
  await local.acknowledgeDispatch(
    command,
    create(DispatchSchema, {
      commandId,
      sessionId: threadId,
      ...COMMAND_TARGET,
      operation: Operation.SUBMIT_INPUT,
      state,
      reason,
      updatedAt: timestampAgo(1_000),
    })
  );
}

export function recordDispatchCoverageLoss(threadId: string): Promise<void> {
  return new LocalCommands(threadId).recordDispatchWatchCoverageLoss();
}

export async function rememberDispatch(threadId: string = RUNNING_THREAD): Promise<void> {
  await rememberDispatched(threadId, "queued-dispatch", "Continue when the Environment is ready.", {
    state: DeliveryState.QUEUED_IN_DISPATCHER,
    reason: "sandbox_resuming",
  });
}

export function dispatchWorkset(withNoticeVersions = false): {
  queued: string;
  unknown: string;
  cancelled: string;
  failure: string;
} {
  const queued = "7988d401-0000-4000-8000-000000000002";
  const cancelled = "2e08b63a-0000-4000-8000-000000000003";
  const unknown = "5034baaf-0000-4000-8000-000000000001";
  const reason =
    "Runner connection was lost while setting the model. The Runtime recorded the command, but the Dispatcher could not obtain an outcome before the Environment became unavailable. A later History update may still establish the result. The last response mentioned the disconnected execution stream.";
  const issue = {
    commandId: unknown,
    operation: Operation.CHANGE_MODEL,
    state: DeliveryState.UNKNOWN,
    updatedAt: timestampAgo(1_000),
    ...(withNoticeVersions ? { receiptVersion: 9007199254740993n } : {}),
  };
  const failed = {
    commandId: "ef4ce91a-0000-4000-8000-000000000004",
    operation: Operation.CHANGE_REASONING_EFFORT,
    state: DeliveryState.FAILED,
    reason: "Runner refused the reasoning effort change.",
    updatedAt: timestampAgo(2_000),
    receiptVersion: 9007199254740992n,
  };
  dispatchWorksets.set(RUNNING_THREAD, {
    active: [
      {
        commandId: queued,
        operation: Operation.SUBMIT_INPUT,
        state: DeliveryState.QUEUED_IN_DISPATCHER,
        reason: "sandbox_resuming",
      },
    ],
    recentIssues: [
      { ...issue, journalAdmitted: true, reason: reason.slice(0, 256), reasonTruncated: true },
      ...(withNoticeVersions ? [failed] : []),
    ],
    recentAdmittedOrCancelled: [
      {
        commandId: cancelled,
        operation: Operation.INTERRUPT_TURN,
        state: DeliveryState.CANCELLED_IN_DISPATCHER,
      },
    ],
    moreRecentIssuesAvailable: true,
  });
  dispatchDetails.set(queued, {
    sessionId: RUNNING_THREAD,
    commandId: queued,
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.QUEUED_IN_DISPATCHER,
    command: {
      commandId: queued,
      operation: { case: "submitInput", value: { text: "Continue when the Environment is ready." } },
    },
  });
  dispatchDetails.set(issue.commandId, { ...issue, reason, sessionId: RUNNING_THREAD });
  if (withNoticeVersions) dispatchDetails.set(failed.commandId, { ...failed, sessionId: RUNNING_THREAD });
  return { queued, unknown, cancelled, failure: failed.commandId };
}

type ThreadEntityRows = (threadId: string) => ThreadEntity[];
type ThreadEntityRowsState = { threadEntityRows: ThreadEntityRows };

export function outstandingCommandConversation(state: ThreadEntityRowsState): {
  phase: string;
  queued: string;
  continuation: string;
  model: string;
} {
  const cannotApply = "runner FailedPrecondition: session cannot apply this operation";
  const descriptions = [
    { text: ".", reason: cannotApply },
    { text: ".", reason: cannotApply },
    { text: "continue", reason: cannotApply },
    { text: ".", reason: "sandbox_deleted" },
    {
      text: ".",
      reason:
        "runner FailedPrecondition: selected model is no longer configured; the conversation cannot continue with this model",
    },
    { model: "chatgpt-sub/oai-responses/gpt-6-astra", reason: cannotApply },
    { model: "chatgpt-sub/oai-responses/gpt-6.2-astra", reason: cannotApply },
    { model: "chatgpt-sub/oai-responses/gpt-6.2-sol", reason: cannotApply },
    { model: "chatgpt-sub/oai-responses/gpt-6.2-sol", reason: cannotApply },
    {
      model: "chatgpt-sub/oai-responses/gpt-6.2-sol",
      reason:
        "runner FailedPrecondition: cannot change model: the current model configuration is no longer available for compatibility checking",
    },
  ];
  const issues = descriptions.map(({ text, model, reason }, index) => {
    const commandId = `4d396206-d814-4443-8978-${String(index + 1).padStart(12, "0")}`;
    const row = {
      commandId,
      operation: text === undefined ? Operation.CHANGE_MODEL : Operation.SUBMIT_INPUT,
      state: DeliveryState.UNKNOWN,
      reason,
      updatedAt: timestampAgo((10 - index) * 1000),
      receiptVersion: BigInt(index + 1),
      journalAdmitted: index === 0,
    };
    dispatchDetails.set(commandId, {
      ...row,
      sessionId: RUNNING_THREAD,
      command: {
        commandId,
        operation:
          text === undefined ? { case: "changeModel", value: { model } } : { case: "submitInput", value: { text } },
      },
    });
    return row;
  });
  const queuedId = "4d396206-d814-4443-8978-000000000011";
  const projectedId = "4d396206-d814-4443-8978-000000000012";
  const queued = {
    commandId: queuedId,
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.QUEUED_IN_DISPATCHER,
    reason: "sandbox_resuming",
    updatedAt: timestampAgo(500),
  };
  const archiveTestInput =
    "Review the deployment once the Environment is ready. Include build status and the last deployment result in the report.";
  dispatchDetails.set(queuedId, {
    ...queued,
    sessionId: RUNNING_THREAD,
    command: { commandId: queuedId, operation: { case: "submitInput", value: { text: archiveTestInput } } },
  });
  const pendingHistoryIssue = {
    commandId: projectedId,
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.UNKNOWN,
    reason: "Dispatcher did not receive an outcome before the runner disconnected.",
    updatedAt: timestampAgo(12_000),
    receiptVersion: 25n,
    journalAdmitted: true,
  };
  dispatchDetails.set(projectedId, {
    ...pendingHistoryIssue,
    sessionId: RUNNING_THREAD,
    command: {
      commandId: projectedId,
      operation: { case: "submitInput", value: { text: "Save a deployment summary." } },
    },
  });
  const admissions = Array.from({ length: 7 }, (_, index) => ({
    commandId: `ad710000-0000-4000-8000-${String(index + 1).padStart(12, "0")}`,
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.RUNNER_ADMITTED,
    updatedAt: timestampAgo(15_000 + index * 1000),
  }));
  dispatchWorksets.set(RUNNING_THREAD, {
    active: [queued],
    recentIssues: [...issues, pendingHistoryIssue],
    recentAdmittedOrCancelled: admissions,
    moreRecentAdmittedOrCancelledAvailable: true,
  });
  const original = state.threadEntityRows;
  state.threadEntityRows = (id) =>
    id === RUNNING_THREAD
      ? [
          viewState(45, "turn-visual"),
          confirmedInput(
            34,
            "user-earlier",
            "user-earlier",
            admissions.slice(0, 3).map((row) => row.commandId),
            "Continue the repository review."
          ),
          item(
            35,
            "last-reply",
            ItemKind.ASSISTANT_TEXT,
            "The previous deployment is healthy. I can check the pending changes next."
          ),
          command(37, projectedId, Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
            text: "Save a deployment summary.",
          }),
        ]
      : original(id);
  return { phase: projectedId, queued: queuedId, continuation: issues[2].commandId, model: issues[9].commandId };
}

/** A short message puts its wake failure indicator near the right edge. */
export async function rememberShortRefusedWake(): Promise<void> {
  const commandId = "short-wake-refused";
  const reason = "sandbox_wake_failed";
  queuedReasons.set(commandId, reason);
  await rememberDispatched(RUNNING_THREAD, commandId, "Short", { state: DeliveryState.QUEUED_IN_DISPATCHER, reason });
}

export async function rememberFailedAndUnknownDispatches(): Promise<void> {
  await rememberDispatched(
    RUNNING_THREAD,
    "wake-deadline-dispatch",
    "Please start the Environment when capacity is available.",
    {
      state: DeliveryState.FAILED,
      reason: "wake_deadline_expired: Ready=False/Unschedulable: 0/2 nodes are available: PVC is not bound",
    }
  );
  await rememberDispatched(RUNNING_THREAD, "unknown-dispatch", "Continue when you can.", {
    state: DeliveryState.UNKNOWN,
    reason: "Connection to the runner closed before it returned a receipt",
  });
  await rememberDispatched(RUNNING_THREAD, "runner-refused-dispatch", "Input the runner refused.", {
    state: DeliveryState.FAILED,
    reason: "runner FailedPrecondition: session is blocked. Check the session status and history for recovery details",
  });
}

export async function savedDeliveryIssueOutsideWorkset(): Promise<string> {
  const commandId = "73343335-0000-4000-8000-000000000001";
  const state = DeliveryState.FAILED;
  const reason = "Dispatcher could not deliver the saved input.";
  await rememberDispatched(RUNNING_THREAD, commandId, "Please keep the original text.", { state, reason });
  dispatchWorksets.set(RUNNING_THREAD, { moreRecentIssuesAvailable: true });
  dispatchDetails.set(commandId, {
    commandId,
    sessionId: RUNNING_THREAD,
    operation: Operation.SUBMIT_INPUT,
    state,
    reason,
    updatedAt: timestampAgo(1_000),
    receiptVersion: 9007199254740993n,
  });
  return commandId;
}
