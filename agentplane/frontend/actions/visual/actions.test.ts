import { expect } from "playwright/test";
import { ActionService, ActionState } from "../../../action_service/api/action_service_pb";
import { presentations, rpcExample } from "./presentation_cases";

const methods = ActionService.method;
const identityUid = "93000000-0000-4000-8000-000000000001";
const requestId = "93000000-0000-4000-8000-000000000002";
presentations("actions", [
  rpcExample(methods.getActionPolicy, {
    copy: { title: "Check the review worker's policy", description: "Read the worker's current auto-approval rules." },
    scopedRead: true,
    compact: ["93000000"],
    arguments: { identityUid },
    result: { actionPolicy: { synced: true } },
    resultText: "0 auto-approval rules.",
    compactCardExpands: false,
  }),
  rpcExample(methods.listActionRequestEvents, {
    copy: { title: "Trace a pending review", description: "Read the request's retained state changes." },
    scopedRead: true,
    compact: [requestId.slice(0, 8)],
    async checkCompact(sidebar) {
      await expect(sidebar.getByRole("link", { name: requestId.slice(0, 8) })).toHaveAttribute(
        "href",
        `/actions/${requestId}`
      );
    },
    arguments: { requestId, afterSequence: 3n },
    result: { events: [{ sequence: 4n, state: ActionState.DECISION_PENDING }] },
    resultText: "DECISION_PENDING",
    compactCardExpands: false,
  }),
  rpcExample(methods.queryActionRequests, {
    copy: {
      title: "Find the worker's recent inventory requests",
      description: "Read the worker's requests for the inventory Action.",
    },
    scopedRead: true,
    compact: ["test-group/ListItems", "93000000"],
    arguments: { group: "test-group", name: "ListItems", callerIdentityUids: [identityUid], limit: 10 },
    result: { actionRequests: [{ id: requestId, title: "Read sample inventory", state: ActionState.SUCCEEDED }] },
    resultText: "Read sample inventory",
    compactCardExpands: false,
  }),
]);
