/** Mock Action requests, their history and decisions. */
import { create, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  ActionRequestSchema,
  ActionService,
  ActionState,
  QueryActionRequestsResponseSchema,
  Verdict,
  type ActionRequest,
} from "../../../action_service/api/action_service_pb";
import { OperatorActionService } from "../../../action_service/api/operator_action_service_pb";
import { rpcRoute, type Route } from "../../testing/fetch_mock";
import { liveRpcWatch, rpcWatch } from "../../testing/network";
import { SceneFlags } from "../../testing/scene_flags";
import { ACTIONS, GMAIL_DRAFT_ACTION, MCP_GROUPS, pendingActions } from "./action_fixtures";
import { actionIntegrationSummaryRoutes, actionPreview, type ActionKey } from "./visual_fixtures";

export const actionFlags: SceneFlags<
  | "pendingActions"
  | "profiledAction"
  | "namedOperatorAction"
  | "namedOperatorRead"
  | "unprofiledNativeRead"
  | "pendingActionOverflow"
  | "compactPodAction"
  | "gmailDraftHistory"
  | "pagedActionHistory"
  | "actionGroupsUnavailable"
  | "actionsWaiting"
> = new SceneFlags();

let previewAction: ActionRequest | null = null;
let actionIntegrationSummaries: Record<string, JsonValue> | null = null;

export function showActionPreview(
  action: ActionKey,
  args: NonNullable<ActionRequest["arguments"]>,
  summaries: Record<string, JsonValue> | null
): void {
  previewAction = actionPreview(action, args);
  actionIntegrationSummaries = summaries;
}

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

const caughtUp = { frame: { case: "caughtUp", value: {} } } as const;

export const actionRoutes: Route[] = [
  rpcRoute(ActionService.method.watchActionRequests, (_input, signal) => {
    if (actionFlags.has("actionsWaiting")) return rpcWatch([], signal);
    return liveRpcWatch(
      ActionService.method.watchActionRequests,
      [
        ...pendingActions(actionFlags, previewAction).map((value) => ({ frame: { case: "upsert" as const, value } })),
        caughtUp,
      ],
      () => pendingActions(actionFlags, previewAction).map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal
    );
  }),
  rpcRoute(ActionService.method.queryActionRequests, (input) => {
    const past = actionFlags.has("gmailDraftHistory")
      ? [GMAIL_DRAFT_ACTION]
      : ACTIONS.filter((request) => request.state !== ActionState.DECISION_PENDING);
    const filtered = input.excludePolicyAllowed
      ? past.filter(
          (request) => !(request.decision?.verdict === Verdict.ALLOW && request.decision.decider.case === "policy")
        )
      : past;
    const page =
      actionFlags.has("pagedActionHistory") && input.page.case !== "cursor"
        ? create(QueryActionRequestsResponseSchema, {
            actionRequests: filtered.slice(0, 2),
            nextCursor: "second-page",
          })
        : create(QueryActionRequestsResponseSchema, {
            actionRequests: actionFlags.has("pagedActionHistory") ? filtered.slice(2) : filtered,
          });
    return page;
  }),
  rpcRoute(ActionService.method.getActionRequest, (input) => {
    const request =
      pendingActions(actionFlags, previewAction).find((item) => item.id === input.requestId) ??
      ACTIONS.find((item) => item.id === input.requestId);
    return request ? { actionRequest: request } : fail(Code.NotFound, "Action request not found");
  }),
  rpcRoute(OperatorActionService.method.decideActionRequest, (input) => {
    const request = ACTIONS.find((item) => item.id === input.requestId);
    return request
      ? { actionRequest: create(ActionRequestSchema, { ...request, state: ActionState.ALLOWED, version: 2n }) }
      : fail(Code.NotFound, "Action request not found");
  }),
  // The Settings modal mounts all three tabs at once (Mantine keepMounted), so MCP servers and
  // Notifications fetch on mount even while the OAuth clients tab is the one shown in the shot.
  rpcRoute(ActionService.method.listActionGroups, () => {
    if (actionFlags.has("actionGroupsUnavailable")) {
      return fail(Code.Unavailable, "the Action Service did not answer: connection refused");
    }
    return { actionGroups: [...MCP_GROUPS] };
  }),
  ...actionIntegrationSummaryRoutes(() => actionIntegrationSummaries),
];
