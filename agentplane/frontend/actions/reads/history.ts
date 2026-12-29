import * as z from "zod";

import { HistoryService, type ReadSessionEventsRequest } from "../../../history_service/api/history_service_pb";
import { nativeRead, type NativeRead } from "../rpc";

export const getSessionSummaryRead: NativeRead<typeof HistoryService.method.getSessionSummary> = nativeRead(
  HistoryService.method.getSessionSummary,
  { sessionId: true },
  ({ sessionId }) => `Summary of Session ${sessionId}`
);

// The read names which turns, items or commands it reads. The limit, cursor, kinds and view options only shape the
// returned page, so it names none of them.
export const readSessionEventsRead: NativeRead<typeof HistoryService.method.readSessionEvents> = nativeRead(
  HistoryService.method.readSessionEvents,
  { sessionId: true, select: true, limit: true, view: true, kinds: true },
  ({ sessionId, select }) => `${selectedEvents(select)} of Session ${sessionId}`
);

export const listSessionTurnsRead: NativeRead<typeof HistoryService.method.listSessionTurns> = nativeRead(
  HistoryService.method.listSessionTurns,
  { sessionId: true, limit: true, beforeTurnId: true },
  // The limit and starting turn only shape the returned page.
  ({ sessionId }) => `Turns of Session ${sessionId}`
);

// `wait_for_turn` is the Action Service's own wait, not a reflected RPC, so its arguments have no generated type.
export const waitForTurnArguments: z.ZodType<{
  session_id: string;
  after_cursor?: string | undefined;
  wait_seconds: number;
}> = z.strictObject({
  session_id: z.string().min(1),
  after_cursor: z
    .string()
    .regex(/^(0|[1-9][0-9]{0,19})$/)
    .optional(),
  wait_seconds: z.number().positive().max(30),
});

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
