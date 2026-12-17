import {
  type SessionSummary,
  SessionSummarySchema,
  type SessionSummaryUpdate,
} from "../../../history_service/api/history/history_service_pb";

// The same keys determine what the client requests, reads and accepts in updates.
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

const updateKeys = new Map(
  Object.values(groups)
    .flat()
    .map((key) => [protoName(key), key] as const)
);

/** Apply the server's top-level replacement mask, including fields cleared to absence. */
export function applySummaryUpdate(previous: ThreadSummary, update: SessionSummaryUpdate): ThreadSummary {
  const value = update.summary;
  if (!value || value.sessionId !== previous.sessionId || update.changedFields.length === 0)
    throw new Error("History returned an invalid summary update.");
  const next = { ...previous };
  for (const field of update.changedFields) {
    const key = updateKeys.get(field);
    if (!key) throw new Error(`History returned an unexpected summary field: ${field}`);
    Object.assign(next, { [key]: value[key] });
  }
  return next;
}
