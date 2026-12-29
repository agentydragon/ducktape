import { HistoryService } from "../../../history_service/api/history_service_pb";
import { TurnStatus } from "../../../proto/event_pb";
import { presentations, rpcExample } from "./presentation_cases";

const EXAMPLE_SESSION = "81000000-0000-4000-8000-000000000001";
const methods = HistoryService.method;
// The gallery mounts no directory, so a Session is named by its short ID.
const SESSION_LABEL = "81000000";

presentations("history", [
  rpcExample(methods.readSessionEvents, {
    arguments: { sessionId: EXAMPLE_SESSION, select: { case: "afterCursor", value: 12n }, limit: 50 },
    result: { entries: [], lastCursor: 12n },
    resultText: "Returned 0 events",
    compactCardExpands: false,
  }),
  rpcExample(methods.listSessionTurns, {
    scopedRead: true,
    compact: [`Turns of ${SESSION_LABEL}`],
    arguments: { sessionId: EXAMPLE_SESSION, limit: 20, beforeTurnId: "turn-9" },
    result: {
      turns: [
        { turnId: "turn-8", firstCursor: 40n, completedCursor: 47n, status: TurnStatus.COMPLETED },
        { turnId: "turn-7", firstCursor: 31n },
      ],
      throughCursor: 52n,
    },
    resultText: "Turn completed (turn-8)",
    compactCardExpands: false,
  }),
  // A handwritten Action with no proto messages: its arguments and result are the Action Service's own JSON.
  {
    name: "wait_for_turn",
    scopedRead: true,
    compact: [`Next turn of ${SESSION_LABEL}`],
    arguments: { session_id: EXAMPLE_SESSION, after_cursor: "12", wait_seconds: 15 },
    result: {
      completed: true,
      turn: { turn_id: "turn-5", status: "TURN_STATUS_COMPLETED" },
      resume_after_cursor: "47",
    },
    resultText: "Turn completed (turn-5)",
    compactCardExpands: false,
  },
  rpcExample(methods.getSessionSummary, {
    arguments: { sessionId: EXAMPLE_SESSION },
    result: {
      summary: { sessionId: EXAMPLE_SESSION, committedCursor: 47n, lastTurnStatus: TurnStatus.COMPLETED },
    },
    resultText: "Its last turn completed.",
    compactCardExpands: false,
  }),
]);
