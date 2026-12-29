import { presentations } from "./presentation_cases";

presentations("history", [
  {
    name: "read_session_events",
    arguments: { session_id: "81000000-0000-4000-8000-000000000001", after_cursor: "12", limit: 50 },
    result: { entries: [], last_cursor: "12" },
    resultText: "Returned 0 events",
    compactCardExpands: false,
  },
  {
    name: "list_session_turns",
    scopedRead: true,
    compact: ["81000000-0000-4000-8000-000000000001", "Up to 20 turns before turn turn-9"],
    arguments: { session_id: "81000000-0000-4000-8000-000000000001", limit: 20, before_turn_id: "turn-9" },
    result: {
      turns: [
        { turn_id: "turn-8", first_cursor: "40", completed_cursor: "47", status: "TURN_STATUS_COMPLETED" },
        { turn_id: "turn-7", first_cursor: "31" },
      ],
      through_cursor: "52",
    },
    resultText: "Completed · turn turn-8",
    compactCardExpands: false,
  },
  {
    name: "wait_for_turn",
    scopedRead: true,
    compact: ["81000000-0000-4000-8000-000000000001", "Wait up to 15 seconds", "After cursor 12"],
    arguments: { session_id: "81000000-0000-4000-8000-000000000001", after_cursor: "12", wait_seconds: 15 },
    result: {
      completed: true,
      turn: { turn_id: "turn-5", status: "TURN_STATUS_SUCCEEDED" },
      resume_after_cursor: "47",
    },
    resultText: "Succeeded · turn turn-5",
    compactCardExpands: false,
  },
  {
    name: "get_session_summary",
    arguments: { session_id: "81000000-0000-4000-8000-000000000001" },
    result: {
      summary: {
        session_id: "81000000-0000-4000-8000-000000000001",
        committed_cursor: "47",
        last_turn_status: "TURN_STATUS_SUCCEEDED",
      },
    },
    resultText: "Last turn Succeeded",
    compactCardExpands: false,
  },
]);
