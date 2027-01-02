import { actions, actionClient, operatorActions, previews } from "../transport/actions_client";
import { fetchWithLogin, type Fetcher } from "../transport/client";
import { required } from "../transport/response_fields";
import type { StreamConnection } from "../transport/stream_reader";
import { followConnect } from "../transport/connect";
import {
  ActionState,
  Verdict,
  type WatchActionGroupsResponse,
  type WatchActionRequestsResponse,
  type ActionGroup,
  type ActionRequest,
  type Decision,
  type QueryActionRequestsResponse,
  QueryActionRequestsRequest_Order,
} from "../../action_service/api/action_service_pb";
import { ExecutorKind } from "../../action_service/api/executor_kind_pb";
import {
  type GetGitHubLabelSummariesResponse,
  type GetGitHubPushFilesPreviewResponse,
  type GetGmailResourceSummariesResponse,
  type GetGoogleCalendarEventPreviewResponse,
  type GrocyReferenceSummary,
  type GetShellCommandPreviewResponse,
} from "../../action_service/api/operator_action_service_pb";

function validateDecision(value: Decision): void {
  switch (value.verdict) {
    case Verdict.ALLOW:
    case Verdict.DENY:
      break;
    default:
      throw new Error(`The Action Service returned an unknown verdict (${value.verdict}).`);
  }
  required(value.decidedAt, "Decision.decided_at");
  switch (value.decider.case) {
    case "operator":
      required(value.decider.value.operator, "OperatorDecision.operator");
      break;
    case "policy":
      break;
    default:
      throw new Error("The Action Service omitted Decision.decider.");
  }
}

function validateActionRequest(value: ActionRequest): ActionRequest {
  required(value.action, "ActionRequest.action");
  if (value.caller !== undefined && value.callerIdentity !== undefined) {
    throw new Error("The Action Service returned an ActionRequest with multiple callers.");
  }
  if (value.callerIdentity !== undefined) {
    if (value.callerIdentity.name === "") {
      throw new Error("The Action Service returned an Identity caller without a name.");
    }
    if (value.callerIdentity.uid === "") {
      throw new Error("The Action Service returned an Identity caller without a UID.");
    }
  }
  required(value.createdAt, "ActionRequest.created_at");
  required(value.updatedAt, "ActionRequest.updated_at");
  switch (value.state) {
    case ActionState.DECISION_PENDING:
    case ActionState.ALLOWED:
    case ActionState.DENIED:
    case ActionState.DISPATCHING:
    case ActionState.RUNNING:
    case ActionState.SUCCEEDED:
    case ActionState.FAILED:
    case ActionState.CANCELLED:
    case ActionState.EXECUTION_UNKNOWN:
      break;
    default:
      throw new Error(`The Action Service returned an unknown request state (${value.state}).`);
  }
  if (value.decision !== undefined) validateDecision(value.decision);
  if (value.execution !== undefined) required(value.execution.createdAt, "Execution.created_at");
  return value;
}

// The service's largest page of QueryActionRequests.
const QUERY_PAGE_SIZE = 128;

/** Every request in `state` (or in any state), following the service's pages to the last. */
export async function listActionRequests(
  state?: ActionState,
  fetcher: Fetcher = fetchWithLogin
): Promise<ActionRequest[]> {
  const client = actionClient(fetcher);
  const requests: ActionRequest[] = [];
  let cursor: string | undefined;
  do {
    const response = await client.queryActionRequests({
      limit: QUERY_PAGE_SIZE,
      states: state === undefined ? [] : [state],
      page: cursor === undefined ? { case: undefined } : { case: "cursor", value: cursor },
    });
    requests.push(...response.actionRequests.map(validateActionRequest));
    cursor = response.nextCursor;
  } while (cursor !== undefined);
  return requests;
}

/** Whether at least one request in `state` exists, without fetching any additional rows or pages. */
export async function hasActionRequests(state: ActionState, fetcher: Fetcher = fetchWithLogin): Promise<boolean> {
  const response = await actionClient(fetcher).queryActionRequests({
    limit: 1,
    states: [state],
    page: { case: undefined },
  });
  return response.actionRequests.length > 0;
}

/** Counts every request in `state`, retaining only the first `retainedLimit` requests. */
export async function summarizeActionRequests(
  state: ActionState,
  retainedLimit: number,
  fetcher: Fetcher = fetchWithLogin
): Promise<{ requests: ActionRequest[]; count: number }> {
  if (!Number.isSafeInteger(retainedLimit) || retainedLimit < 0) {
    throw new RangeError("The retained Action request count must be a non-negative safe integer.");
  }
  const client = actionClient(fetcher);
  const requests: ActionRequest[] = [];
  let count = 0;
  let cursor: string | undefined;
  do {
    const response = await client.queryActionRequests({
      limit: QUERY_PAGE_SIZE,
      states: [state],
      page: cursor === undefined ? { case: undefined } : { case: "cursor", value: cursor },
    });
    count += response.actionRequests.length;
    for (const request of response.actionRequests) {
      if (requests.length >= retainedLimit) break;
      requests.push(validateActionRequest(request));
    }
    cursor = response.nextCursor;
  } while (cursor !== undefined);
  return { requests, count };
}

export async function listActionGroups(): Promise<ActionGroup[]> {
  const response = await actions.listActionGroups({});
  return response.actionGroups;
}

export async function getAction(requestId: string, fetcher: Fetcher = fetchWithLogin): Promise<ActionRequest> {
  const response = await actionClient(fetcher).getActionRequest({ requestId });
  return validateActionRequest(required(response.actionRequest, "request"));
}

/** Live display metadata for a saved receipt. These optional reads never redirect to login. */
export async function getIntegrationPreviewNames(
  kind: "gmail" | "tana",
  requestId: string,
  signal?: AbortSignal
): Promise<ReadonlyMap<string, string>> {
  const timeout = AbortSignal.timeout(3000);
  const options = { signal: signal ? AbortSignal.any([signal, timeout]) : timeout };
  if (kind === "gmail") {
    const { threads } = await previews.getGmailThreadSummaries({ requestId }, options);
    return new Map(threads.map(({ threadId, subject }) => [threadId, subject]));
  }
  const { nodes, workspace } = await previews.getTanaNodeSummaries({ requestId }, options);
  const names = new Map(nodes.map(({ nodeId, name }) => [nodeId, name]));
  if (workspace !== undefined) names.set(workspace.workspaceId, workspace.name);
  return names;
}

export async function getGoogleCalendarPreview(
  requestId: string,
  signal: AbortSignal
): Promise<GetGoogleCalendarEventPreviewResponse> {
  return previews.getGoogleCalendarEventPreview(
    { requestId },
    { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) }
  );
}

export async function getGitHubLabelSummaries(
  requestId: string,
  signal: AbortSignal
): Promise<GetGitHubLabelSummariesResponse> {
  return previews.getGitHubLabelSummaries(
    { requestId },
    { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) }
  );
}

export async function getGitHubPushFilesPreview(
  requestId: string,
  signal: AbortSignal
): Promise<GetGitHubPushFilesPreviewResponse> {
  return previews.getGitHubPushFilesPreview(
    { requestId },
    { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) }
  );
}

/** The backend's redrawn shell for a command Action: the same bytes a reviewer can trust, laid
 * out so a nested `sh -c` payload reads as a script. Absent for a call the backend will not redraw. */
export async function getShellCommandPreview(
  requestId: string,
  signal: AbortSignal
): Promise<GetShellCommandPreviewResponse> {
  return previews.getShellCommandPreview(
    { requestId },
    { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) }
  );
}

export async function getGmailResourceSummaries(
  requestId: string,
  signal: AbortSignal
): Promise<GetGmailResourceSummariesResponse> {
  return previews.getGmailResourceSummaries(
    { requestId },
    { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) }
  );
}

export async function getGrocyReferenceSummaries(
  requestId: string,
  signal: AbortSignal
): Promise<ReadonlyMap<string, GrocyReferenceSummary>> {
  const options = { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) };
  const { references } = await previews.getGrocyReferenceSummaries({ requestId }, options);
  return new Map(references.map((summary) => [summary.key, summary]));
}

export async function actionHistory(cursor?: string, includeAutoAllowed = true): Promise<QueryActionRequestsResponse> {
  const response = await actions.queryActionRequests({
    limit: 50,
    order: QueryActionRequestsRequest_Order.LEFT_PENDING,
    excludePolicyAllowed: !includeAutoAllowed,
    page: cursor === undefined ? { case: undefined } : { case: "cursor", value: cursor },
  });
  response.actionRequests.forEach(validateActionRequest);
  return response;
}

export async function decideActionById(
  requestId: string,
  expectedVersion: bigint,
  verdict: Verdict,
  fetcher: Fetcher = fetchWithLogin
): Promise<ActionRequest> {
  if (expectedVersion < 1n) throw new Error("The reviewed Action version must be positive.");
  const response = await operatorActions(fetcher).decideActionRequest({
    requestId,
    verdict,
    expectedVersion,
    idempotencyKey: crypto.randomUUID(),
  });
  return validateActionRequest(required(response.actionRequest, "decided request"));
}

export function followActionRequests(handlers: {
  onOpen: () => void;
  onFrame: (frame: WatchActionRequestsResponse) => void;
  onConnection: (connection: StreamConnection) => void;
}): () => void {
  return followConnect((options) => actions.watchActionRequests({ state: [ActionState.DECISION_PENDING] }, options), {
    ...handlers,
    onFrame: (message) => {
      switch (message.frame.case) {
        case "upsert":
          validateActionRequest(message.frame.value);
          break;
        case undefined:
          throw new Error("The Action Service returned an empty request watch frame.");
      }
      handlers.onFrame(message);
    },
  });
}

export function followMcpActionGroups(handlers: {
  onOpen: () => void;
  onFrame: (frame: WatchActionGroupsResponse["frame"]) => void;
  onConnection: (connection: StreamConnection) => void;
}): () => void {
  return followConnect((options) => actions.watchActionGroups({ executorKinds: [ExecutorKind.MCP] }, options), {
    ...handlers,
    onFrame: (message) => {
      if (message.frame.case === undefined) throw new Error("The Action Service returned an empty group watch frame.");
      handlers.onFrame(message.frame);
    },
  });
}
