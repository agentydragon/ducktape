import "@mantine/core/styles.css";

import { timestampAgo } from "../../testing/clock";
import { DeliveryState } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { SessionViewCommandOutcome } from "../../../history_service/api/history_service_pb";
import { Operation } from "../../../proto/command_pb";
import { ItemKind } from "../../../proto/event_pb";
import { RUNNING_SESSION, SUSPENDED_SESSION } from "../testing/session_ids";
import { command, commandProgressRows, confirmedInput, item, viewState } from "../testing/session_rows";
import {
  rememberDispatch as rememberForSession,
  commandFlags,
  queuedReasons,
  dispatchWorksets,
  dispatchDetails,
  rememberDispatched,
} from "../../testing/dispatch_fixtures";
import { registerRoutes } from "../../testing/fetch_mock";
import { ageOutage } from "../../testing/outage";
import { pendingCommands, rememberPendingInput } from "../../testing/session_scenes";
import { sessionFixtures } from "../testing/session_routes";
import { mountSession, sessionScreenRoutes } from "../testing/session_screen";
import { dispatchWorkset } from "./dispatch_workset";
import { enableSuspendedEnvironmentWakeOnMessage } from "../../environments/testing/environment_states";

registerRoutes(...sessionScreenRoutes);

function outstandingCommandConversation(): {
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
    { text: ".", reason: "environment_deleted" },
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
      sessionId: RUNNING_SESSION,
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
    reason: "environment_resuming",
    updatedAt: timestampAgo(500),
  };
  const archiveTestInput =
    "Review the deployment once the Environment is ready. Include build status and the last deployment result in the report.";
  dispatchDetails.set(queuedId, {
    ...queued,
    sessionId: RUNNING_SESSION,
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
    sessionId: RUNNING_SESSION,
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
  dispatchWorksets.set(RUNNING_SESSION, {
    active: [queued],
    recentIssues: [...issues, pendingHistoryIssue],
    recentAdmittedOrCancelled: admissions,
    moreRecentAdmittedOrCancelledAvailable: true,
  });
  const original = sessionFixtures.sessionViewRows;
  sessionFixtures.sessionViewRows = (id) =>
    id === RUNNING_SESSION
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
          command(37, projectedId, Operation.SUBMIT_INPUT, SessionViewCommandOutcome.PENDING, {
            text: "Save a deployment summary.",
          }),
        ]
      : original(id);
  return { phase: projectedId, queued: queuedId, continuation: issues[2].commandId, model: issues[9].commandId };
}

/** A short message puts its wake failure indicator near the right edge. */
async function rememberShortRefusedWake(): Promise<void> {
  const commandId = "short-wake-refused";
  const reason = "environment_wake_failed";
  queuedReasons.set(commandId, reason);
  await rememberDispatched(RUNNING_SESSION, commandId, "Short", { state: DeliveryState.QUEUED_IN_DISPATCHER, reason });
}

async function rememberFailedAndUnknownDispatches(): Promise<void> {
  await rememberDispatched(
    RUNNING_SESSION,
    "wake-deadline-dispatch",
    "Please start the Environment when capacity is available.",
    {
      state: DeliveryState.FAILED,
      reason: "wake_deadline_expired: Ready=False/Unschedulable: 0/2 nodes are available: PVC is not bound",
    }
  );
  await rememberDispatched(RUNNING_SESSION, "unknown-dispatch", "Continue when you can.", {
    state: DeliveryState.UNKNOWN,
    reason: "Connection to the runner closed before it returned a receipt",
  });
  await rememberDispatched(RUNNING_SESSION, "runner-refused-dispatch", "Input the runner refused.", {
    state: DeliveryState.FAILED,
    reason: "runner FailedPrecondition: session is blocked. Check the session status and history for recovery details",
  });
}

async function savedDeliveryIssueOutsideWorkset(): Promise<string> {
  const commandId = "73343335-0000-4000-8000-000000000001";
  const state = DeliveryState.FAILED;
  const reason = "Dispatcher could not deliver the saved input.";
  await rememberDispatched(RUNNING_SESSION, commandId, "Please keep the original text.", { state, reason });
  dispatchWorksets.set(RUNNING_SESSION, { moreRecentIssuesAvailable: true });
  dispatchDetails.set(commandId, {
    commandId,
    sessionId: RUNNING_SESSION,
    operation: Operation.SUBMIT_INPUT,
    state,
    reason,
    updatedAt: timestampAgo(1_000),
    receiptVersion: 9007199254740993n,
  });
  return commandId;
}

function rememberDispatch(suspended = false): Promise<void> {
  return rememberForSession(suspended ? SUSPENDED_SESSION : RUNNING_SESSION);
}
function setWatchUnavailable(on: boolean): void {
  commandFlags.set("dispatchWatchUnavailable", on);
}
function commandProgress(): void {
  sessionFixtures.sessionViewRows = commandProgressRows;
}

declare global {
  interface Window {
    deliveryControls: {
      outstandingCommandConversation: typeof outstandingCommandConversation;
      rememberShortRefusedWake: typeof rememberShortRefusedWake;
      rememberFailedAndUnknownDispatches: typeof rememberFailedAndUnknownDispatches;
      savedDeliveryIssueOutsideWorkset: typeof savedDeliveryIssueOutsideWorkset;
      rememberDispatch: typeof rememberDispatch;
      setWatchUnavailable: typeof setWatchUnavailable;
      commandProgress: typeof commandProgress;
      ageOutage: typeof ageOutage;
      mountSession: typeof mountSession;
      pendingCommands: typeof pendingCommands;
      rememberPendingInput: typeof rememberPendingInput;
      dispatchWorkset: typeof dispatchWorkset;
      enableSuspendedEnvironmentWakeOnMessage: typeof enableSuspendedEnvironmentWakeOnMessage;
    };
  }
}
window.deliveryControls = {
  outstandingCommandConversation,
  rememberShortRefusedWake,
  rememberFailedAndUnknownDispatches,
  savedDeliveryIssueOutsideWorkset,
  rememberDispatch,
  setWatchUnavailable,
  commandProgress,
  ageOutage,
  mountSession,
  pendingCommands,
  rememberPendingInput,
  dispatchWorkset,
  enableSuspendedEnvironmentWakeOnMessage,
};
