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
import { CommandSchema, Operation } from "../../proto/command_pb";
import { RUNNING_SESSION } from "../sessions/testing/session_ids";
import { SESSIONS } from "../sessions/testing/session_fixtures";
import { AppService, type CommandNoticeRevision } from "../../app/api/app_service_pb";
import { rpcRoute, UNANSWERED } from "./fetch_mock";
import { rpcWatch } from "./network";
import type { RpcRoute } from "./connect_fetch";

const COMMAND_TARGET: { environmentUid: string } = {
  environmentUid: "0f9c1d2e-0000-4000-8000-00000000a1b2",
};

export const queuedReasons: Map<string, string> = new Map();
export const dispatchWorksets: Map<string, MessageInitShape<typeof DispatchWorksetSchema>> = new Map();
export const dispatchDetails: Map<string, MessageInitShape<typeof DispatchSchema>> = new Map();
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
      acknowledgements: (noticeAcknowledgements.get(input.sessionId) ?? []).filter(({ notice }) =>
        input.executionFailures ? notice.outcomeCursor !== undefined : notice.receiptVersion !== undefined
      ),
    })),
    rpcRoute(AppService.method.batchGetCommandNoticeAcknowledgements, (input) => {
      const acknowledgements = (noticeAcknowledgements.get(input.sessionId) ?? []).filter(({ notice }) =>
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

      noticeAcknowledgements.set(input.sessionId, [
        { notice: input.notice, acknowledgedAt: timestampAgo(0) },
        ...(noticeAcknowledgements.get(input.sessionId) ?? []),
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
                  // The Dispatcher's default bounds.
                  activeLimit: 1024,
                  recentPerCategoryLimit: 20,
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
                  reason: queuedReasons.get(commandId) ?? "environment_resuming",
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
  await new LocalCommands(SESSIONS[2].metadata.sessionId).remember(
    create(CommandSchema, { commandId: "locally-retained", operation: { case: "submitInput", value: { text } } })
  );
}

export async function rememberSettledCommands(): Promise<void> {
  // A settled command shows while the browser that sent it still holds it.
  const local = new LocalCommands(SESSIONS[2].metadata.sessionId);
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
export async function rememberDispatched(
  sessionId: string,
  commandId: string,
  text: string,
  { state, reason }: { state: DeliveryState; reason: string }
): Promise<void> {
  const command = create(CommandSchema, { commandId, operation: { case: "submitInput", value: { text } } });
  const local = new LocalCommands(sessionId);
  await local.remember(command);
  await local.acknowledgeDispatch(
    command,
    create(DispatchSchema, {
      commandId,
      sessionId,
      ...COMMAND_TARGET,
      operation: Operation.SUBMIT_INPUT,
      state,
      reason,
      updatedAt: timestampAgo(1_000),
    })
  );
}

export function recordDispatchCoverageLoss(sessionId: string): Promise<void> {
  return new LocalCommands(sessionId).recordDispatchWatchCoverageLoss();
}

export async function rememberDispatch(sessionId: string = RUNNING_SESSION): Promise<void> {
  await rememberDispatched(sessionId, "queued-dispatch", "Continue when the Environment is ready.", {
    state: DeliveryState.QUEUED_IN_DISPATCHER,
    reason: "environment_resuming",
  });
}
