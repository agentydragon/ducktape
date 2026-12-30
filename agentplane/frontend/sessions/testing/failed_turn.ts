import type { SessionListItem } from "../inventory";
import { TurnStatus } from "../../../proto/event_pb";
import { IDLE_SESSION } from "./session_ids";
import { failedRows } from "./session_rows";
import { archive } from "./session_history_routes";
import { sessionFixtures } from "./session_routes";

/** The `failedTurn` scenarios: the idle session's history ends in a failed turn, which is also its last completed one. */
function withFailedTurn(session: SessionListItem): SessionListItem {
  return session.metadata.sessionId === IDLE_SESSION
    ? {
        ...session,
        metadata: { ...session.metadata, name: "Failed-turn session" },
        summary: { ...session.summary, lastTurnStatus: TurnStatus.FAILED },
      }
    : session;
}

export function failedTurn(afterContent: boolean): void {
  sessionFixtures.mapSession = withFailedTurn;
  sessionFixtures.sessionViewRows = (id) => failedRows(id, afterContent);
  archive.failedTurn(afterContent);
}
