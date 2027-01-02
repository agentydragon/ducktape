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
const EXAMPLE_SESSION_LABEL = "81000000";
const methods = SessionDispatcherService.method;
const dispatch = (state: DeliveryState) => ({ dispatch: { sessionId: EXAMPLE_SESSION, state } });
const inbox = (cursors: { acknowledged: bigint; covered?: bigint }) => ({
  sessionId: EXAMPLE_SESSION,
  mailboxId: "test-mailbox",
  lastCursor: 6n,
  covered: 6n,
  ...cursors,
});
const acceptedSubscription = {
  subscriptionId: "accepted-subscription",
  sessionId: EXAMPLE_SESSION,
  source: { provider: { case: "github", value: { repository: "example/repository" } } },
  version: 3n,
  accepted: true,
} as const;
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
      identityUid: "81000000-0000-4000-8000-000000000003",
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
    resultText: "Waiting for the placement owner",
  }),
  rpcExample(methods.getSession, {
    scopedRead: true,
    compact: [EXAMPLE_SESSION_LABEL],
    arguments: { sessionId: EXAMPLE_SESSION },
    result: {
      session: { sessionId: EXAMPLE_SESSION, status: { materialization: SessionStatus_Materialization.ACCEPTED } },
    },
    resultText: "Accepted by the placement owner",
    compactCardExpands: false,
  }),
  rpcExample(methods.listSessions, {
    scopedRead: true,
    compact: ["All Sessions"],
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
    resultText: "DELIVERING_TO_RUNNER",
    compactCardExpands: false,
  }),
  rpcExample(methods.batchGetDispatches, {
    copy: { title: "Check the last delivery", description: "Read the selected command's delivery record." },
    scopedRead: true,
    compact: ["One selected command"],
    arguments: { sessionId: EXAMPLE_SESSION, commandIds: [EXAMPLE_COMMAND] },
    result: {
      results: [
        {
          commandId: EXAMPLE_COMMAND,
          result: {
            case: "dispatch",
            value: {
              commandId: EXAMPLE_COMMAND,
              sessionId: EXAMPLE_SESSION,
              state: DeliveryState.DELIVERING_TO_RUNNER,
            },
          },
        },
      ],
    },
    resultText: "DELIVERING_TO_RUNNER",
    compactCardExpands: false,
  }),
  rpcExample(methods.listSessionDispatches, {
    copy: { title: "Check recent deliveries", description: "Read retained deliveries for this Session." },
    scopedRead: true,
    compact: ["Retained deliveries"],
    arguments: { sessionId: EXAMPLE_SESSION, limit: 12, pageToken: "test-page" },
    result: {
      dispatches: [{ commandId: EXAMPLE_COMMAND, sessionId: EXAMPLE_SESSION, state: DeliveryState.RUNNER_ADMITTED }],
    },
    resultText: "RUNNER_ADMITTED",
    compactCardExpands: false,
  }),
  rpcExample(methods.submitInput, {
    arguments: { sessionId: EXAMPLE_SESSION, commandId: EXAMPLE_COMMAND, text: "Review the deployment notes." },
    result: dispatch(DeliveryState.QUEUED_IN_DISPATCHER),
    resultText: "QUEUED_IN_DISPATCHER",
  }),
  rpcExample(methods.cancelDispatch, {
    arguments: { commandId: EXAMPLE_COMMAND },
    result: dispatch(DeliveryState.CANCELLED_IN_DISPATCHER),
    resultText: "CANCELLED_IN_DISPATCHER",
  }),
  rpcExample(methods.interruptTurn, {
    arguments: { sessionId: EXAMPLE_SESSION, commandId: EXAMPLE_COMMAND, turnId: "turn-5" },
    result: dispatch(DeliveryState.RUNNER_ADMITTED),
    resultText: "RUNNER_ADMITTED",
  }),
  rpcExample(methods.changeModel, {
    ...changeSettings,
    arguments: { sessionId: EXAMPLE_SESSION, commandId: EXAMPLE_COMMAND, model: "gpt-5.4" },
    result: dispatch(DeliveryState.QUEUED_IN_DISPATCHER),
    resultText: "QUEUED_IN_DISPATCHER",
  }),
  rpcExample(methods.changeReasoningEffort, {
    ...changeSettings,
    arguments: { sessionId: EXAMPLE_SESSION, commandId: EXAMPLE_COMMAND, effort: "high" },
    result: dispatch(DeliveryState.QUEUED_IN_DISPATCHER),
    resultText: "QUEUED_IN_DISPATCHER",
  }),
  rpcExample(methods.readMailbox, {
    scopedRead: true,
    compact: ["Entries in the inbox of", "without acknowledging them."],
    arguments: { sessionId: EXAMPLE_SESSION, afterCursor: 4n, limit: 20 },
    result: {
      mailbox: inbox({ acknowledged: 4n }),
      entries: [
        {
          cursor: 5n,
          content: {
            case: "message",
            value: { messageId: "unacknowledged-message", sender: { name: "test-sender", uid: "test-sender-uid" } },
          },
        },
        {
          cursor: 6n,
          content: {
            case: "event",
            value: { provider: "github", sourceEventKey: "test-event", subscriptionIds: ["accepted-subscription"] },
          },
        },
      ],
    },
    resultText: "Entry 5 is a message from test-sender.",
    compactCardExpands: false,
  }),
  rpcExample(methods.getMailboxStatus, {
    scopedRead: true,
    arguments: { sessionId: EXAMPLE_SESSION },
    result: {
      status: { mailbox: inbox({ acknowledged: 4n, covered: 5n }), unannouncedCount: 1n, unacknowledgedCount: 2n },
    },
    resultText: "2 entries awaiting acknowledgement, 1 entry not yet announced.",
    compactCardExpands: false,
  }),
  rpcExample(methods.getMailboxMessage, {
    scopedRead: true,
    compact: ["Whether sent message announced-message was acknowledged"],
    arguments: { messageId: "announced-message" },
    result: {
      message: {
        messageId: "announced-message",
        sessionId: EXAMPLE_SESSION,
        idempotencyKey: "test-key",
        covered: true,
      },
    },
    resultText: "was told about it and has not acknowledged it yet.",
    compactCardExpands: false,
  }),
  rpcExample(methods.acknowledgeMailbox, {
    arguments: { sessionId: EXAMPLE_SESSION, throughCursor: 6n },
    pendingText: ["Acknowledges the inbox of", "through entry 6."],
    result: { mailbox: inbox({ acknowledged: 6n }) },
    resultText: "Acknowledged through entry 6; the newest is entry 6.",
  }),
  rpcExample(methods.getSubscription, {
    scopedRead: true,
    compact: ["Subscription accepted-subscription of"],
    arguments: { sessionId: EXAMPLE_SESSION, subscriptionId: "accepted-subscription" },
    result: { subscription: acceptedSubscription },
    resultText: "GitHub subscription accepted-subscription is active.",
    compactCardExpands: false,
  }),
  rpcExample(methods.listSubscriptions, {
    scopedRead: true,
    compact: ["The subscriptions of"],
    arguments: { sessionId: EXAMPLE_SESSION, afterVersion: 2n },
    result: {
      subscriptions: [
        acceptedSubscription,
        {
          subscriptionId: "cancelled-subscription",
          sessionId: EXAMPLE_SESSION,
          source: { provider: { case: "threads", value: { threadId: "test-thread" } } },
          version: 4n,
          cancelled: true,
        },
      ],
    },
    resultText: "Threads subscription cancelled-subscription was cancelled for test-thr.",
    async checkResult(surface) {
      await expect(surface.getByRole("link", { name: "test-thr", exact: true })).toHaveAttribute(
        "href",
        "/threads/test-thread"
      );
    },
    compactCardExpands: false,
  }),
]);
