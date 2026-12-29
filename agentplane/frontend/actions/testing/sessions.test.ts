import { presentations } from "./presentation_cases";

presentations("sessions", [
  {
    name: "create",
    arguments: {
      identity: { uid: "example-identity" },
      session_id: "81000000-0000-4000-8000-000000000001",
      spec: {
        placement: { environment_hosted: { environment_uid: "environment-1", harness: "HARNESS_CODEX" } },
        model: "gpt-5.4",
        cwd: "/workspace",
        instructions: "Use the project changelog for context.",
      },
      setup_script: "git status --short",
    },
    result: {
      session: {
        session_id: "81000000-0000-4000-8000-000000000001",
        status: { materialization: "MATERIALIZATION_WAITING" },
      },
    },
    resultText: "Session created · Waiting",
  },
  {
    name: "get_session",
    arguments: { session_id: "81000000-0000-4000-8000-000000000001" },
    result: {
      session: {
        session_id: "81000000-0000-4000-8000-000000000001",
        status: { materialization: "MATERIALIZATION_READY" },
      },
    },
    resultText: "Dispatcher Session record · Ready",
    compactCardExpands: false,
  },
  {
    name: "list_sessions",
    arguments: { limit: 20 },
    result: { sessions: [{ session_id: "81000000-0000-4000-8000-000000000001" }], next_page_token: "next-page" },
    resultText: "More Sessions available.",
    compactCardExpands: false,
  },
  {
    name: "get_dispatch",
    arguments: { command_id: "81000000-0000-4000-8000-000000000002" },
    result: {
      dispatch: {
        command_id: "81000000-0000-4000-8000-000000000002",
        session_id: "81000000-0000-4000-8000-000000000001",
        state: "DELIVERY_STATE_DELIVERING_TO_RUNNER",
      },
    },
    resultText: "Delivering to the runner",
    compactCardExpands: false,
  },
  {
    name: "submit_input",
    arguments: {
      target: { name: "review-box", uid: "environment-1" },
      session_id: "81000000-0000-4000-8000-000000000001",
      command_id: "81000000-0000-4000-8000-000000000002",
      text: "Review the deployment notes.",
    },
    result: {
      dispatch: { session_id: "81000000-0000-4000-8000-000000000001", state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER" },
    },
    resultText: "Queued for delivery",
  },
  {
    name: "cancel_dispatch",
    arguments: { command_id: "81000000-0000-4000-8000-000000000002" },
    result: {
      dispatch: { session_id: "81000000-0000-4000-8000-000000000001", state: "DELIVERY_STATE_CANCELLED_IN_DISPATCHER" },
    },
    resultText: "Cancelled before delivery",
  },
  {
    name: "interrupt_turn",
    arguments: {
      target: { name: "review-box", uid: "environment-1" },
      session_id: "81000000-0000-4000-8000-000000000001",
      command_id: "81000000-0000-4000-8000-000000000002",
      turn_id: "turn-5",
    },
    result: {
      dispatch: { session_id: "81000000-0000-4000-8000-000000000001", state: "DELIVERY_STATE_RUNNER_ADMITTED" },
    },
    resultText: "Recorded by the runner",
  },
  {
    name: "change_model",
    arguments: {
      target: { name: "review-box", uid: "environment-1" },
      session_id: "81000000-0000-4000-8000-000000000001",
      command_id: "81000000-0000-4000-8000-000000000002",
      model: "gpt-5.4",
    },
    result: {
      dispatch: { session_id: "81000000-0000-4000-8000-000000000001", state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER" },
    },
    resultText: "Queued for delivery",
  },
  {
    name: "change_reasoning_effort",
    arguments: {
      target: { name: "review-box", uid: "environment-1" },
      session_id: "81000000-0000-4000-8000-000000000001",
      command_id: "81000000-0000-4000-8000-000000000002",
      effort: "high",
    },
    result: {
      dispatch: { session_id: "81000000-0000-4000-8000-000000000001", state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER" },
    },
    resultText: "Queued for delivery",
  },
]);
