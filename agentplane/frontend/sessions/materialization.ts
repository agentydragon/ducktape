import { SessionStatus_Materialization } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";

/** How far the placement owner has taken a new Session. */
export function materializationLabel(state: SessionStatus_Materialization | undefined): string {
  switch (state) {
    case SessionStatus_Materialization.WAITING:
      return "Waiting for the placement owner";
    case SessionStatus_Materialization.IN_PROGRESS:
      return "Creating the Session";
    case SessionStatus_Materialization.ACCEPTED:
      return "Accepted by the placement owner";
    case SessionStatus_Materialization.FAILED:
      return "Session creation failed";
    case SessionStatus_Materialization.UNKNOWN:
      return "Session creation outcome unavailable";
    default:
      return "Waiting for Session status";
  }
}
