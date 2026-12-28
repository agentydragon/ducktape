import { Code, ConnectError } from "@connectrpc/connect";
import { displayableError, readIfFound } from "../transport/client";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import {
  type BatchGetDispatchesResponse,
  type BatchGetDispatchesResponse_Result,
  DeliveryState,
  ListSessionDispatchesResponse_Coverage,
  type ListSessionDispatchesResponse,
  type Dispatch,
  type Session,
  type HistoricalSession,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { sessionEnvironmentUid } from "./placement";

export async function getSession(sessionId: string): Promise<Session> {
  const { session } = await sessionDispatcherClient.getSession({ sessionId });
  if (!session) throw new Error("Dispatcher returned no Session");
  if (session.sessionId !== sessionId) {
    throw new Error(`Dispatcher returned Session ${session.sessionId} for requested Session ${sessionId}`);
  }
  return session;
}

export function sessionNotVisible(error: unknown): boolean {
  return error instanceof ConnectError && (error.code === Code.NotFound || error.code === Code.Unavailable);
}

/** Read every Dispatcher page before claiming that no other Session names an Identity. */
export async function listIdentitySessions(): Promise<Session[]> {
  const sessions: Session[] = [];
  const visited = new Set<string>();
  let token = "";
  do {
    const response = await sessionDispatcherClient.listSessions({ limit: 100, pageToken: token });
    sessions.push(...response.sessions);
    token = response.nextPageToken;
    if (token && visited.has(token)) throw new Error("Dispatcher repeated a Session page token");
    visited.add(token);
  } while (token);
  return sessions;
}

/** An explicit Dispatcher rejection of this request, not a durable admission receipt. */
export class CommandSubmissionRefused extends Error {}

const deliveryStateNumbers = new Set(
  Object.values(DeliveryState).filter((value) => typeof value === "number") as number[]
);
/** Map a value from a newer or older Dispatcher binary to the named unknown variant. */
export function normalizeDeliveryState(state: DeliveryState): DeliveryState {
  if (state === DeliveryState.UNSPECIFIED || !deliveryStateNumbers.has(state)) return DeliveryState.UNKNOWN;
  return state;
}

const COMMAND_REFUSAL_CODES = new Set([
  Code.InvalidArgument,
  Code.AlreadyExists,
  Code.PermissionDenied,
  Code.Unauthenticated,
]);

/** A timeout, lost response, stale destination, or missing Environment does not prove an earlier
 * attempt was never admitted. Only invariant/auth rejections are known refusals. */
async function dispatcherCommand(
  send: () => Promise<{ dispatch?: Dispatch }>,
  sessionId: string,
  commandId: string
): Promise<Dispatch> {
  let receipt;
  try {
    receipt = await send();
  } catch (cause) {
    if (cause instanceof ConnectError && COMMAND_REFUSAL_CODES.has(cause.code)) {
      throw new CommandSubmissionRefused(displayableError(cause), { cause });
    }
    throw new Error(`Command admission unconfirmed: ${displayableError(cause)}`, { cause });
  }
  return confirmedDispatch(receipt.dispatch, sessionId, commandId);
}

function confirmedDispatch(dispatch: Dispatch | undefined, sessionId: string, commandId: string): Dispatch {
  if (!dispatch) throw new Error("Command receipt could not be verified: missing Dispatch");
  const state = normalizeDeliveryState(dispatch.state);
  if (
    dispatch.commandId !== commandId ||
    dispatch.sessionId !== sessionId ||
    dispatch.state === DeliveryState.UNSPECIFIED
  )
    throw new Error("Command receipt could not be verified: mismatched Dispatcher destination or command");
  return { ...dispatch, state };
}

export async function listSessionDispatches(
  sessionId: string,
  { pageToken = "", limit = 25, signal }: { pageToken?: string; limit?: number; signal?: AbortSignal } = {}
): Promise<ListSessionDispatchesResponse> {
  const page = await sessionDispatcherClient.listSessionDispatches({ sessionId, pageToken, limit }, { signal });
  const ids = new Set(page.dispatches.map((row) => row.commandId));
  if (
    page.coverage !== ListSessionDispatchesResponse_Coverage.RETAINED_DISPATCH_ROWS ||
    page.dispatches.length > limit ||
    ids.size !== page.dispatches.length ||
    page.dispatches.some((row) => row.sessionId !== sessionId || !row.commandId)
  )
    throw new Error("Dispatcher returned an invalid receipt page");
  return page;
}

export const MAX_DISPATCH_BATCH = 16;

/** Read complete, ordered results for selected receipts in one Session. */
export async function batchGetDispatches(
  sessionId: string,
  ids: readonly string[],
  signal: AbortSignal
): Promise<BatchGetDispatchesResponse_Result[]> {
  if (!ids.length || ids.length > MAX_DISPATCH_BATCH || ids.includes("") || new Set(ids).size !== ids.length)
    throw new Error("Invalid receipt IDs");
  let response: BatchGetDispatchesResponse;
  try {
    response = await sessionDispatcherClient.batchGetDispatches({ sessionId, commandIds: [...ids] }, { signal });
  } catch (error) {
    // Large originals can exceed the aggregate transport limit. Split the read without changing its order.
    if (ids.length < 2 || !(error instanceof ConnectError) || error.code !== Code.ResourceExhausted) throw error;
    const middle = Math.ceil(ids.length / 2);
    const first = await batchGetDispatches(sessionId, ids.slice(0, middle), signal);
    return [...first, ...(await batchGetDispatches(sessionId, ids.slice(middle), signal))];
  }
  const { results } = response;
  if (results.length !== ids.length) throw new Error("Incomplete Dispatcher batch");
  for (const [index, row] of results.entries()) {
    if (row.commandId !== ids[index]) throw new Error("Unexpected command in Dispatcher batch");
    if (row.result.case === "notFound") continue;
    if (row.result.case !== "dispatch") throw new Error("Missing Dispatcher result");
    const receipt = confirmedDispatch(row.result.value, sessionId, row.commandId);
    if ((receipt.receiptVersion ?? 0n) <= 0n) throw new Error("Dispatcher omitted a receipt revision");
    row.result.value = receipt;
  }
  return results;
}

/** A missing current receipt leaves any earlier submission unconfirmed. */
export async function getDispatch(
  sessionId: string,
  commandId: string,
  signal?: AbortSignal
): Promise<Dispatch | null> {
  const receipt = await readIfFound(() => sessionDispatcherClient.getDispatch({ commandId }, { signal }));
  return receipt === null ? null : confirmedDispatch(receipt.dispatch, sessionId, commandId);
}

export async function attachSession(sessionId: string, expectedGeneration: bigint, uid: string): Promise<void> {
  const { session } = await sessionDispatcherClient.attachSession({
    sessionId,
    expectedGeneration,
    environmentUid: uid,
  });
  if (
    session?.sessionId !== sessionId ||
    session.placementGeneration !== expectedGeneration + 1n ||
    sessionEnvironmentUid(session) !== uid
  )
    throw new Error("Attachment unconfirmed. Check this Session before retrying.");
}

export function submitInput(sessionId: string, commandId: string, text: string): Promise<Dispatch> {
  return dispatcherCommand(
    () => sessionDispatcherClient.submitInput({ sessionId, commandId, text }),
    sessionId,
    commandId
  );
}

export function changeModel(sessionId: string, commandId: string, model: string): Promise<Dispatch> {
  return dispatcherCommand(
    () => sessionDispatcherClient.changeModel({ sessionId, commandId, model }),
    sessionId,
    commandId
  );
}

export function changeReasoningEffort(sessionId: string, commandId: string, effort: string): Promise<Dispatch> {
  return dispatcherCommand(
    () => sessionDispatcherClient.changeReasoningEffort({ sessionId, commandId, effort }),
    sessionId,
    commandId
  );
}

export function interruptTurn(sessionId: string, commandId: string, turnId: string): Promise<Dispatch> {
  return dispatcherCommand(
    () => sessionDispatcherClient.interruptTurn({ sessionId, commandId, turnId }),
    sessionId,
    commandId
  );
}

/** Closes or reopens the Session's admission. Closing stops its current turn and holds queued commands. */
export async function setSessionAdmission(sessionId: string, action: "close" | "reopen"): Promise<void> {
  try {
    const request = { sessionId };
    if (action === "close") await sessionDispatcherClient.closeSession(request);
    else await sessionDispatcherClient.reopenSession(request);
  } catch (cause) {
    const outcome = cause instanceof ConnectError && cause.code !== Code.Unknown ? "refused" : "unconfirmed";
    throw new Error(`Session ${action} ${outcome}: ${displayableError(cause)}`, { cause });
  }
}

export async function archiveSession(
  sessionId: string,
  archived: boolean,
  historical = false
): Promise<HistoricalSession | undefined> {
  const action = archived ? "archive" : "unarchive";
  const request = { sessionId };
  if (!historical) {
    if (archived) await sessionDispatcherClient.archiveSession(request);
    else await sessionDispatcherClient.unarchiveSession(request);
    return undefined;
  }
  const { session: sessionItem } = await (archived
    ? sessionDispatcherClient.archiveHistoricalSession(request)
    : sessionDispatcherClient.unarchiveHistoricalSession(request));
  if (!sessionItem || sessionItem.sessionId !== sessionId || sessionItem.archived !== archived) {
    throw new Error(`Dispatcher returned an invalid historical Session after ${action}`);
  }
  return sessionItem;
}
