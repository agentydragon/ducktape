import type { SessionSummary, SessionSummaryUpdate } from "../../../history_service/api/history/history_service_pb";

/**
 * Fields needed by navigation and status indicators, shared by all visible Threads.
 */
export const THREAD_SUMMARY_FIELDS = [
  "last_turn_status",
  "projection_epoch",
  "sandbox",
  "attached.spec.model",
  "attached.spec.reasoning_effort",
  "attached.spec.placement",
  "attached.historical_harness",
] as const;

/** Extra fields used by a detailed list or by the open conversation. */
export const THREAD_LIST_ACTIVITY_FIELDS = ["last_event_at"] as const;
export const OPEN_THREAD_ACTIVITY_FIELDS = ["last_model_activity_at", "idle_since"] as const;

/** A summary as the Thread views see it: reading a top-level field outside the set above is a type error. */
export type ThreadSummary = Pick<
  SessionSummary,
  | "sessionId"
  | "lastEventAt"
  | "lastModelActivityAt"
  | "idleSince"
  | "lastTurnStatus"
  | "projectionEpoch"
  | "sandbox"
  | "attached"
>;

/** Apply the server's top-level replacement mask, including fields cleared to absence. */
export function applySummaryUpdate(previous: ThreadSummary, update: SessionSummaryUpdate): ThreadSummary {
  const value = update.summary;
  if (!value || value.sessionId !== previous.sessionId || update.changedFields.length === 0)
    throw new Error("History returned an invalid summary update.");
  const next = { ...previous };
  for (const field of update.changedFields) {
    switch (field) {
      case "last_event_at":
        next.lastEventAt = value.lastEventAt;
        break;
      case "last_model_activity_at":
        next.lastModelActivityAt = value.lastModelActivityAt;
        break;
      case "idle_since":
        next.idleSince = value.idleSince;
        break;
      case "last_turn_status":
        next.lastTurnStatus = value.lastTurnStatus;
        break;
      case "projection_epoch":
        next.projectionEpoch = value.projectionEpoch;
        break;
      case "sandbox":
        next.sandbox = value.sandbox;
        break;
      case "attached":
        next.attached = value.attached;
        break;
      default:
        throw new Error(`History returned an unexpected summary field: ${field}`);
    }
  }
  return next;
}
