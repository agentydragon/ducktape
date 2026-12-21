import { fetchWithLogin, type Fetcher } from "../transport/client";
import { required } from "../transport/response_fields";
import type { StreamConnection } from "../transport/stream_reader";
import { binaryClient, followConnect } from "../transport/connect";
import {
  ActionService,
  ActionState,
  Verdict,
  type WatchActionGroupsResponse,
  type WatchActionRequestsResponse,
  type ActionGroup,
  type ActionRequest,
  type Decision,
  type ListActionRequestHistoryResponse,
} from "../../../action_service/api/contracts/action_service_pb";
import { ExecutorKind } from "../../../action_service/api/contracts/executor_kind_pb";
import {
  OperatorActionService,
  type GetGitHubLabelSummariesResponse,
  type GetGitHubPushFilesPreviewResponse,
  type GetGmailResourceSummariesResponse,
  type GetGoogleCalendarEventPreviewResponse,
  type GrocyReferenceSummary,
  type GetShellCommandPreviewResponse,
} from "../../../action_service/api/contracts/operator_action_service_pb";

const ACTIONS_PATH = "/upstream/actions";
const actions = binaryClient(ActionService, ACTIONS_PATH);
const operatorActions = (fetcher: Fetcher = fetchWithLogin) =>
  binaryClient(OperatorActionService, ACTIONS_PATH, fetcher);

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

// The service's largest page of ListActionRequests.
const LIST_PAGE_SIZE = 128;

/** Every request in `state` (or in any state), following the service's pages to the last. */
export async function listActionRequests(
  state?: ActionState,
  fetcher: Fetcher = fetchWithLogin
): Promise<ActionRequest[]> {
  const requests: ActionRequest[] = [];
  let cursor: string | undefined;
  do {
    const response = await binaryClient(ActionService, ACTIONS_PATH, fetcher).listActionRequests({
      limit: LIST_PAGE_SIZE,
      state: state === undefined ? [] : [state],
      cursor,
    });
    requests.push(...response.actionRequests.map(validateActionRequest));
    cursor = response.nextCursor;
  } while (cursor !== undefined);
  return requests;
}

export async function listActionGroups(): Promise<ActionGroup[]> {
  const response = await actions.listActionGroups({});
  return response.actionGroups;
}

export async function getAction(requestId: string, fetcher: Fetcher = fetchWithLogin): Promise<ActionRequest> {
  const response = await binaryClient(ActionService, ACTIONS_PATH, fetcher).getActionRequest({ requestId });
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
    const { threads } = await operatorActions(fetch).getGmailThreadSummaries({ requestId }, options);
    return new Map(threads.map(({ threadId, subject }) => [threadId, subject]));
  }
  const { nodes, workspace } = await operatorActions(fetch).getTanaNodeSummaries({ requestId }, options);
  const names = new Map(nodes.map(({ nodeId, name }) => [nodeId, name]));
  if (workspace !== undefined) names.set(workspace.workspaceId, workspace.name);
  return names;
}

export async function getGoogleCalendarPreview(
  requestId: string,
  signal: AbortSignal
): Promise<GetGoogleCalendarEventPreviewResponse> {
  return operatorActions(fetch).getGoogleCalendarEventPreview(
    { requestId },
    { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) }
  );
}

export async function getGitHubLabelSummaries(
  requestId: string,
  signal: AbortSignal
): Promise<GetGitHubLabelSummariesResponse> {
  return operatorActions(fetch).getGitHubLabelSummaries(
    { requestId },
    { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) }
  );
}

export async function getGitHubPushFilesPreview(
  requestId: string,
  signal: AbortSignal
): Promise<GetGitHubPushFilesPreviewResponse> {
  return operatorActions(fetch).getGitHubPushFilesPreview(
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
  return operatorActions(fetch).getShellCommandPreview(
    { requestId },
    { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) }
  );
}

export async function getGmailResourceSummaries(
  requestId: string,
  signal: AbortSignal
): Promise<GetGmailResourceSummariesResponse> {
  return operatorActions(fetch).getGmailResourceSummaries(
    { requestId },
    { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) }
  );
}

export async function getGrocyReferenceSummaries(
  requestId: string,
  signal: AbortSignal
): Promise<ReadonlyMap<string, GrocyReferenceSummary>> {
  const options = { signal: AbortSignal.any([signal, AbortSignal.timeout(3000)]) };
  const { references } = await operatorActions(fetch).getGrocyReferenceSummaries({ requestId }, options);
  return new Map(references.map((summary) => [summary.key, summary]));
}

export async function actionHistory(
  cursor?: string,
  includeAutoAllowed = true
): Promise<ListActionRequestHistoryResponse> {
  const response = await actions.listActionRequestHistory({ limit: 50, includeAutoAllowed, cursor });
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
        case "snapshot":
          message.frame.value.actionRequests.forEach(validateActionRequest);
          break;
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
