import { timestampAgo } from "../../testing/clock";
import { DeliveryState } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { Operation } from "../../../proto/command_pb";
import { RUNNING_SESSION } from "../testing/session_ids";
import { dispatchWorksets, dispatchDetails } from "../../testing/dispatch_fixtures";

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
  dispatchWorksets.set(RUNNING_SESSION, {
    active: [
      {
        commandId: queued,
        operation: Operation.SUBMIT_INPUT,
        state: DeliveryState.QUEUED_IN_DISPATCHER,
        reason: "environment_resuming",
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
    sessionId: RUNNING_SESSION,
    commandId: queued,
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.QUEUED_IN_DISPATCHER,
    command: {
      commandId: queued,
      operation: { case: "submitInput", value: { text: "Continue when the Environment is ready." } },
    },
  });
  dispatchDetails.set(issue.commandId, { ...issue, reason, sessionId: RUNNING_SESSION });
  if (withNoticeVersions) dispatchDetails.set(failed.commandId, { ...failed, sessionId: RUNNING_SESSION });
  return { queued, unknown, cancelled, failure: failed.commandId };
}
