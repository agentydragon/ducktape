import { type SessionSummary, SessionSummarySchema } from "../../../history_service/api/history/history_service_pb";

// The same keys determine what the client requests and reads.
const groups = {
  common: ["lastTurnStatus", "projectionEpoch", "environmentName", "environmentUid", "attached"],
  detailed: ["lastEventAt"],
  open: ["lastModelActivityAt", "idleSince"],
} as const;
type SummaryKey = (typeof groups)[keyof typeof groups][number];

export type ThreadSummary = Pick<SessionSummary, "sessionId" | SummaryKey>;

function protoName(key: SummaryKey): string {
  return SessionSummarySchema.field[key].name;
}

// History replaces the selected parts of attached together. Requesting the whole
// field would also subscribe every visible Thread to changes in its live cursor.
export const THREAD_SUMMARY_FIELDS: readonly string[] = groups.common.flatMap((key) =>
  key === "attached"
    ? [
        "attached.spec.model",
        "attached.spec.reasoning_effort",
        "attached.spec.placement",
        "attached.historical_harness",
      ]
    : [protoName(key)]
);
export const THREAD_LIST_ACTIVITY_FIELDS: readonly string[] = groups.detailed.map(protoName);
export const OPEN_THREAD_ACTIVITY_FIELDS: readonly string[] = groups.open.map(protoName);
