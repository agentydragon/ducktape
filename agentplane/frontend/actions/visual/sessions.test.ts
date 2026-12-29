import { expect } from "playwright/test";
import {
  DeliveryState,
  SessionDispatcherService,
  SessionStatus_Materialization,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { Harness } from "../../../proto/session_pb";
import { type Example, presentations, rpcExample } from "./presentation_cases";

const EXAMPLE_SESSION = "81000000-0000-4000-8000-000000000001";
const EXAMPLE_COMMAND = "81000000-0000-4000-8000-000000000002";
// The gallery mounts no directory, so a Session is named by its short ID.
const EXAMPLE_SESSION_LABEL = "Session 81000000";
const methods = SessionDispatcherService.method;
const dispatch = (state: DeliveryState) => ({ dispatch: { sessionId: EXAMPLE_SESSION, state } });
const changeSettings = {
  async checkPending(pending, example) {
    if (example.name === "ChangeModel") {
      await expect(pending).toContainText(`Use ${example.arguments.model} for future turns`);
    } else {
      await expect(pending).toContainText(`Set reasoning effort to ${example.arguments.effort} for future turns`);
    }
    const sessionLink = pending.getByRole("link", { name: EXAMPLE_SESSION_LABEL, exact: true });
    await expect(sessionLink).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
  },
  async checkReceipt(receipt) {
    const sessionLinks = receipt.getByRole("link", { name: EXAMPLE_SESSION_LABEL, exact: true });
    await expect(sessionLinks).toHaveCount(2);
    for (const index of [0, 1]) {
      await expect(sessionLinks.nth(index)).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
    }
  },
} satisfies Partial<Example>;

presentations("sessions", [
  rpcExample(methods.createSession, {
    arguments: {
      identity: { uid: "example-identity" },
      sessionId: EXAMPLE_SESSION,
      spec: {
        placement: {
          kind: { case: "environmentHosted", value: { environmentUid: "environment-1", harness: Harness.CODEX } },
        },
        model: "gpt-5.4",
        cwd: "/workspace",
        instructions: "Use the project changelog for context.",
      },
      setupScript: "git status --short",
    },
    result: {
      session: { sessionId: EXAMPLE_SESSION, status: { materialization: SessionStatus_Materialization.WAITING } },
    },
    resultText: "Session created · Waiting",
  }),
  rpcExample(methods.getSession, {
    scopedRead: true,
    compact: [EXAMPLE_SESSION_LABEL],
    arguments: { sessionId: EXAMPLE_SESSION },
    result: {
      session: { sessionId: EXAMPLE_SESSION, status: { materialization: SessionStatus_Materialization.ACCEPTED } },
    },
    resultText: "Dispatcher Session record · Accepted",
    compactCardExpands: false,
  }),
  rpcExample(methods.listSessions, {
    scopedRead: true,
    compact: ["Up to 20 Sessions"],
    async checkReceipt(receipt) {
      const sessionLink = receipt.getByRole("link", { name: EXAMPLE_SESSION_LABEL, exact: true });
      await expect(sessionLink).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
    },
    arguments: { limit: 20 },
    result: { sessions: [{ sessionId: EXAMPLE_SESSION }], nextPageToken: "next-page" },
    resultText: "More Sessions available.",
    compactCardExpands: false,
  }),
  rpcExample(methods.getDispatch, {
    arguments: { commandId: EXAMPLE_COMMAND },
    result: {
      dispatch: { commandId: EXAMPLE_COMMAND, sessionId: EXAMPLE_SESSION, state: DeliveryState.DELIVERING_TO_RUNNER },
    },
    resultText: "Delivering to the runner",
    compactCardExpands: false,
  }),
  rpcExample(methods.submitInput, {
    arguments: { sessionId: EXAMPLE_SESSION, commandId: EXAMPLE_COMMAND, text: "Review the deployment notes." },
    result: dispatch(DeliveryState.QUEUED_IN_DISPATCHER),
    resultText: "Queued for delivery",
  }),
  rpcExample(methods.cancelDispatch, {
    arguments: { commandId: EXAMPLE_COMMAND },
    result: dispatch(DeliveryState.CANCELLED_IN_DISPATCHER),
    resultText: "Cancelled before delivery",
  }),
  rpcExample(methods.interruptTurn, {
    arguments: { sessionId: EXAMPLE_SESSION, commandId: EXAMPLE_COMMAND, turnId: "turn-5" },
    result: dispatch(DeliveryState.RUNNER_ADMITTED),
    resultText: "Recorded by the runner",
  }),
  rpcExample(methods.changeModel, {
    ...changeSettings,
    arguments: { sessionId: EXAMPLE_SESSION, commandId: EXAMPLE_COMMAND, model: "gpt-5.4" },
    result: dispatch(DeliveryState.QUEUED_IN_DISPATCHER),
    resultText: "Queued for delivery",
  }),
  rpcExample(methods.changeReasoningEffort, {
    ...changeSettings,
    arguments: { sessionId: EXAMPLE_SESSION, commandId: EXAMPLE_COMMAND, effort: "high" },
    result: dispatch(DeliveryState.QUEUED_IN_DISPATCHER),
    resultText: "Queued for delivery",
  }),
]);
