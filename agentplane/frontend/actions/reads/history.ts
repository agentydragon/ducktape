import {
  type EntityKey,
  HistoryService,
  type ReadSessionEventsRequest,
  SessionViewEntityKind,
} from "../../../history_service/api/history_service_pb";
import { count } from "../count";
import { nativeRead, type NativeRead } from "../rpc";

export const getSessionSummaryRead: NativeRead<typeof HistoryService.method.getSessionSummary> = nativeRead(
  HistoryService.method.getSessionSummary,
  { sessionId: true },
  ({ sessionId }) => `Summary of Session ${sessionId}`
);

// The read names the selected turns, items or commands. Entry and byte limits, cursor, kinds and view
// only shape the returned page.
export const readSessionEventsRead: NativeRead<typeof HistoryService.method.readSessionEvents> = nativeRead(
  HistoryService.method.readSessionEvents,
  { sessionId: true, select: true, limit: true, maxBytes: true, view: true, kinds: true },
  ({ sessionId, select }) => `${selectedEvents(select)} of Session ${sessionId}`
);

export const listSessionTurnsRead: NativeRead<typeof HistoryService.method.listSessionTurns> = nativeRead(
  HistoryService.method.listSessionTurns,
  { sessionId: true, limit: true, beforeTurnId: true },
  // The limit and starting turn only shape the returned page.
  ({ sessionId }) => `Turns of Session ${sessionId}`
);

const methods: typeof HistoryService.method = HistoryService.method;

export const readEventBodiesRead: NativeRead<typeof methods.readEventBodies> = nativeRead(
  methods.readEventBodies,
  { sessionId: true, reads: true, maxBytes: true },
  ({ sessionId, reads }) => `${count(reads.length, "selected event body")} from Session ${sessionId}`
);

export const readSessionObservationsRead: NativeRead<typeof methods.readSessionObservations> = nativeRead(
  methods.readSessionObservations,
  { sessionId: true, beforeCursor: true, afterCursor: true, limit: true },
  ({ sessionId }) => `Observations of Session ${sessionId}`
);

export const batchGetSessionSummariesRead: NativeRead<typeof methods.batchGetSessionSummaries> = nativeRead(
  methods.batchGetSessionSummaries,
  { sessionIds: true },
  ({ sessionIds }) => `Summaries for ${count(sessionIds.length, "selected Session")}`
);

export const findSessionsRead: NativeRead<typeof methods.findSessions> = nativeRead(
  methods.findSessions,
  { environmentUid: true, limit: true, afterSessionId: true },
  ({ environmentUid }) => `Sessions associated with Environment ${environmentUid}`
);

function historyEntityName(kind: SessionViewEntityKind): string {
  switch (kind) {
    case SessionViewEntityKind.VIEW_STATE:
      return "view state";
    case SessionViewEntityKind.ITEM:
      return "item";
    case SessionViewEntityKind.CONFIRMED_INPUT:
      return "confirmed input";
    case SessionViewEntityKind.LIFECYCLE:
      return "lifecycle event";
    case SessionViewEntityKind.COMMAND:
      return "command";
    default:
      return "History record";
  }
}

export function evidenceTarget(entity: EntityKey | undefined): string {
  return entity ? `${historyEntityName(entity.entityKind)} ${entity.entityId}` : "unspecified History record";
}

export const readEntityEvidenceRead: NativeRead<typeof methods.readEntityEvidence> = nativeRead(
  methods.readEntityEvidence,
  { sessionId: true, entity: true, projectionEpoch: true, afterCursor: true, limit: true },
  ({ sessionId, entity }) => `Evidence for ${evidenceTarget(entity)} in Session ${sessionId}`
);

export const readNativeFramesRead: NativeRead<typeof methods.readNativeFrames> = nativeRead(
  methods.readNativeFrames,
  { sessionId: true, entity: true, observationCursor: true, projectionEpoch: true, afterSequence: true, limit: true },
  ({ sessionId, entity }) => `Native frames for ${evidenceTarget(entity)} in Session ${sessionId}`
);

/** Which of a Session's events a ReadSessionEvents call reads, as the start of a sentence. */
export function selectedEvents(select: ReadSessionEventsRequest["select"]): string {
  switch (select.case) {
    case "turns":
      return `Events from ${count(select.value.turnIds.length, "turn")}`;
    case "items":
      return `Events of ${count(select.value.itemIds.length, "item")}`;
    case "commands":
      return `Events of ${count(select.value.commandIds.length, "command")}`;
    // A cursor only says where the page starts.
    case "beforeCursor":
    case "afterCursor":
    case undefined:
      return "Events";
  }
}
