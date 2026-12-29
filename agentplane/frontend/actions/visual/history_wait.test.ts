import { presentations } from "./presentation_cases";

const EXAMPLE_SESSION = "81000000-0000-4000-8000-000000000001";
// The gallery mounts no directory, so a Session is named by its short ID.
const SESSION_LABEL = "81000000";

presentations("history_wait", [
  // A hand-written Action with no proto messages: its arguments and result are the Action Service's own JSON.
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
    resultText: "Turn turn-5 COMPLETED",
    compactCardExpands: false,
  },
]);
