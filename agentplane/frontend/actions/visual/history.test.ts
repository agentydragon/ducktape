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
    resultText: "Turn turn-8 COMPLETED",
    compactCardExpands: false,
  }),
  rpcExample(methods.getSessionSummary, {
    arguments: { sessionId: EXAMPLE_SESSION },
    result: {
      summary: { sessionId: EXAMPLE_SESSION, committedCursor: 47n, lastTurnStatus: TurnStatus.COMPLETED },
    },
    resultText: "Last turn COMPLETED",
    compactCardExpands: false,
  }),
]);
