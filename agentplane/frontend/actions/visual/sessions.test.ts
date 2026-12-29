import { expect } from "playwright/test";
import { type Example, presentations } from "./presentation_cases";

const EXAMPLE_ENVIRONMENT = { name: "review-box", uid: "environment-1" };
const EXAMPLE_SESSION = "81000000-0000-4000-8000-000000000001";
const changeSettings = {
  async checkPending(pending, example) {
    await expect(pending).toContainText(EXAMPLE_ENVIRONMENT.name);
    await expect(pending).toContainText(`Sandbox UID ${EXAMPLE_ENVIRONMENT.uid}`);
    if (example.name === "change_model") {
      await expect(pending).toContainText(`Use ${example.arguments.model} for future turns`);
    } else {
      await expect(pending).toContainText(`Set reasoning effort to ${example.arguments.effort} for future turns`);
    }
    const sessionLink = pending.getByRole("link", { name: "Open Session", exact: true });
    await expect(sessionLink).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
  },
  async checkReceipt(receipt) {
    const sessionLinks = receipt.getByRole("link", { name: "Open Session", exact: true });
    await expect(sessionLinks).toHaveCount(2);
    for (const index of [0, 1]) {
      await expect(sessionLinks.nth(index)).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
    }
  },
} satisfies Partial<Example>;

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
    scopedRead: true,
    compact: ["81000000-0000-4000-8000-000000000001"],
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
    scopedRead: true,
    compact: ["Up to 20 Sessions"],
    async checkReceipt(receipt) {
      const sessionLink = receipt.getByRole("link", { name: EXAMPLE_SESSION, exact: true });
      await expect(sessionLink).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
    },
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
    ...changeSettings,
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
    ...changeSettings,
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
