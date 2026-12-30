import { HistoryService, type ReadSessionEventsRequest } from "../../../history_service/api/history_service_pb";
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

function count(n: number, noun: string): string {
  return n === 1 ? `1 ${noun}` : `${n} ${noun}s`;
}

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
