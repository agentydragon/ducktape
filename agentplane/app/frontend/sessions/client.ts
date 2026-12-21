import { create, fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { appServiceClient } from "../transport/app_service_client";
import { displayableError } from "../transport/client";
import { historyServiceClient } from "../transport/history_service_client";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import { TurnStatusSchema } from "../../../proto/event_pb";
import { type ExactEnvironment, Harness, HarnessSchema } from "../../../proto/session_pb";
import { ThreadMetadataSchema, type ThreadMetadata } from "../../app_service_pb";
import {
  SessionSummarySchema,
  ThreadEntityKind,
  type ThreadEntity,
  type ReadEntityEvidenceRequest,
  type ReadEntityEvidenceResponse,
  type ReadNativeFramesRequest,
  type ReadNativeFramesResponse,
  type ReadSessionEventsRequest,
  type ReadSessionEventsResponse,
  type ReadSessionObservationsRequest,
  type ReadSessionObservationsResponse,
  type ReadThreadEntitiesResponse,
} from "../../../history_service/api/history/history_service_pb";
import {
  type BatchGetDispatchesResponse,
  type BatchGetDispatchesResponse_Result,
  DeliveryState,
  DispatchSchema,
  ListSessionDispatchesResponse_Coverage,
  type ListSessionDispatchesResponse,
  type Dispatch,
  type Session,
  type HistoricalThread,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import type { ThreadSummary } from "./summary_fields";

/** App metadata and its History projection stay in their generated wire shapes. */
export interface ThreadView {
  metadata: ThreadMetadata & { archived: boolean };
  summary: ThreadSummary;
  session?: Session;
  /** This row is retained history without a Dispatcher Session and has no runtime controls. */
  historical?: boolean;
}
export interface ThreadListing {
  limit: number;
  search: string | null;
  includeArchived: boolean;
  sandboxUID?: string;
}
export type ThreadWindow = { threads: ThreadView[]; more: boolean; archived_count: number };

export function nextStored(cursor: bigint, ranges: ReadonlyArray<{ first: bigint; last: bigint }>): bigint {
  let following = cursor + 1n;
  for (const range of [...ranges].sort((left, right) =>
    left.first < right.first ? -1 : left.first > right.first ? 1 : 0
  )) {
    if (range.first <= following && following <= range.last) following = range.last + 1n;
  }
  return following;
}

function validateObservationPage(
  response: ReadSessionObservationsResponse,
  request: ReadSessionObservationsRequest
): void {
  const cursors = response.observations.map((observation) => observation.cursor);
  let walk = cursors;
  let within: boolean;
  let shortOk: boolean;
  if (request.afterCursor !== undefined) {
    if (request.afterCursor > response.lastCursor)
      throw new Error("History observation cursor exceeds the History watermark");
    walk = [request.afterCursor, ...cursors];
    const last = walk.at(-1)!;
    within = cursors.length === 0 || cursors.at(-1)! <= response.lastCursor;
    shortOk = nextStored(last, response.settled) > response.lastCursor;
  } else {
    let end = response.lastCursor;
    if (request.beforeCursor !== undefined && request.beforeCursor <= end) {
      end = request.beforeCursor === 0n ? 0n : request.beforeCursor - 1n;
    }
    within = cursors.length === 0 || (cursors.at(-1)! <= end && end < nextStored(cursors.at(-1)!, response.settled));
    shortOk =
      cursors.length > 0 ? nextStored(0n, response.settled) === cursors[0] : nextStored(0n, response.settled) > end;
  }
  let contiguous = true;
  for (let index = 1; index < walk.length; index++) {
    if (walk[index] !== nextStored(walk[index - 1]!, response.settled)) {
      contiguous = false;
      break;
    }
  }
  if (!within || !contiguous || (cursors.length !== request.limit && !shortOk)) {
    throw new Error("History Service returned an invalid observation page");
  }
}
export async function threadObservationEntry(
  request: ReadSessionEventsRequest,
  signal?: AbortSignal
): Promise<ReadSessionEventsResponse> {
  const requestedCursor = request.afterCursor + 1n;
  if (request.limit !== 1) throw new Error("Chronological observation entry requests must have limit 1");
  if (requestedCursor < 1n) {
    throw new ConnectError(`no observation at ${requestedCursor} in this thread`, Code.NotFound);
  }

  const { sessionId } = request;
  const summary = await historyServiceClient.getSessionSummary({ sessionId }, { signal });
  const watermark = await historyServiceClient.readSessionObservations({ sessionId, limit: 1 }, { signal });
  if (requestedCursor > watermark.lastCursor) {
    if (requestedCursor <= summary.foldedThrough) {
      throw new Error(`History Service has not committed cursor ${requestedCursor} used by its fold`);
    }
    throw new ConnectError(`no observation at ${requestedCursor} in this thread`, Code.NotFound);
  }

  const page = await historyServiceClient.readSessionEvents(request, { signal });
  const unstored = [...page.settlements.flatMap((settlement) => settlement.ranges), ...page.removed];
  if (nextStored(requestedCursor - 1n, unstored) !== requestedCursor) {
    throw new ConnectError(`no observation at ${requestedCursor} in this thread`, Code.NotFound);
  }
  if (page.entries.length !== 1 || page.entries[0]!.cursor !== requestedCursor) {
    throw new Error(`History Service did not return requested cursor ${requestedCursor}`);
  }
  return page;
}

export async function threadObservations(
  request: ReadSessionObservationsRequest,
  signal?: AbortSignal
): Promise<ReadSessionObservationsResponse> {
  const response = await historyServiceClient.readSessionObservations(request, { signal });
  validateObservationPage(response, request);
  return response;
}

export function threadEvidence(
  request: ReadEntityEvidenceRequest,
  signal?: AbortSignal
): Promise<ReadEntityEvidenceResponse> {
  return historyServiceClient.readEntityEvidence(request, { signal });
}

export function threadNativeFrames(
  request: ReadNativeFramesRequest,
  signal?: AbortSignal
): Promise<ReadNativeFramesResponse> {
  return historyServiceClient.readNativeFrames(request, { signal });
}

/** An explicit Dispatcher rejection of this request, not a durable admission receipt. */
export class CommandSubmissionRefused extends Error {}

const deliveryStateNumbers = new Set(
  Object.values(DeliveryState).filter((value) => typeof value === "number") as number[]
);
const deliveryStateNames = new Set(
  Object.keys(DeliveryState)
    .filter((value) => Number.isNaN(Number(value)))
    .map((value) => `DELIVERY_STATE_${value}`)
);

/** Map a value from a newer or older Dispatcher binary to the named unknown variant. */
export function normalizeDeliveryState(state: DeliveryState): DeliveryState {
  if (state === DeliveryState.UNSPECIFIED || !deliveryStateNumbers.has(state)) return DeliveryState.UNKNOWN;
  return state;
}

function normalizeDispatchJson(value: unknown): JsonValue {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return value as JsonValue;
  // CLEANUP(added 2026-12-15): Drop this mapping after 2027-03-01, once older
  // tabs' saved Dispatches have expired.
  const row = { ...(value as Record<string, unknown>) };
  if (!row.environmentUid && row.sandboxUid) row.environmentUid = row.sandboxUid;
  delete row.sandbox;
  delete row.sandboxUid;
  const state = row.state;
  if (typeof state === "string") {
    const normalizedState =
      deliveryStateNames.has(state) && state !== "DELIVERY_STATE_UNSPECIFIED" ? state : "DELIVERY_STATE_UNKNOWN";
    return { ...row, state: normalizedState } as JsonValue;
  }
  if (typeof state === "number") {
    return { ...row, state: normalizeDeliveryState(state as DeliveryState) } as JsonValue;
  }
  return row as JsonValue;
}

function decodeDispatchFromJson(value: unknown, requireDestination: boolean): Dispatch {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new Error("Session Dispatcher returned an invalid Dispatch");
  }
  const normalized = normalizeDispatchJson(value);
  const row = normalized as Record<string, unknown>;
  if (
    (requireDestination && (typeof row.commandId !== "string" || typeof row.sessionId !== "string")) ||
    (typeof row.state !== "string" && typeof row.state !== "number")
  ) {
    throw new Error("Session Dispatcher returned a Dispatch without its command, Session or state");
  }
  const dispatch = fromJson(DispatchSchema, normalized);
  return { ...dispatch, state: normalizeDeliveryState(dispatch.state) };
}

export function dispatchFromJson(value: unknown): Dispatch {
  return decodeDispatchFromJson(value, true);
}

/** Older local interrupt receipts omitted the command and Session fields. */
export function savedInterruptResultFromJson(value: unknown): Dispatch {
  return decodeDispatchFromJson(value, false);
}

const COMMAND_REFUSAL_CODES = new Set([
  Code.InvalidArgument,
  Code.AlreadyExists,
  Code.PermissionDenied,
  Code.Unauthenticated,
]);

/** A timeout, lost response, stale destination, or missing Sandbox does not prove an earlier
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

function confirmedDispatch(dispatch: Dispatch | undefined, threadId: string, commandId: string): Dispatch {
  if (!dispatch) throw new Error("Command receipt could not be verified: missing Dispatch");
  const state = normalizeDeliveryState(dispatch.state);
  if (
    dispatch.commandId !== commandId ||
    dispatch.sessionId !== threadId ||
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
    if (row.result.case !== "dispatch" && row.result.case !== "legacyDeletionReceipt")
      throw new Error("Missing Dispatcher result");
    const receipt = confirmedDispatch(row.result.value, sessionId, row.commandId);
    if ((receipt.receiptVersion ?? 0n) <= 0n) throw new Error("Dispatcher omitted a receipt revision");
    if (row.result.case === "legacyDeletionReceipt" && (receipt.environmentUid || receipt.command))
      throw new Error("Invalid legacy deletion receipt");
    row.result.value = receipt;
  }
  return results;
}

/** A missing current receipt leaves any earlier submission unconfirmed. */
export async function getDispatch(threadId: string, commandId: string, signal?: AbortSignal): Promise<Dispatch | null> {
  const receipt = await readIfFound(() => sessionDispatcherClient.getDispatch({ commandId }, { signal }));
  return receipt === null ? null : confirmedDispatch(receipt.dispatch, threadId, commandId);
}

export async function attachSession(
  sessionId: string,
  expectedGeneration: bigint,
  name: string,
  uid: string
): Promise<void> {
  const { session } = await sessionDispatcherClient.attachSession({
    sessionId,
    expectedGeneration,
    destination: { name, uid },
  });
  if (
    session?.sessionId !== sessionId ||
    session.placementGeneration !== expectedGeneration + 1n ||
    sessionEnvironment(session)?.uid !== uid
  )
    throw new Error("Attachment unconfirmed. Check this Session before retrying.");
}

export function submitInput(threadId: string, commandId: string, text: string): Promise<Dispatch> {
  return dispatcherCommand(
    () => sessionDispatcherClient.submitInput({ sessionId: threadId, commandId, text }),
    threadId,
    commandId
  );
}

export function changeModel(threadId: string, commandId: string, model: string): Promise<Dispatch> {
  return dispatcherCommand(
    () => sessionDispatcherClient.changeModel({ sessionId: threadId, commandId, model }),
    threadId,
    commandId
  );
}

export function changeReasoningEffort(threadId: string, commandId: string, effort: string): Promise<Dispatch> {
  return dispatcherCommand(
    () => sessionDispatcherClient.changeReasoningEffort({ sessionId: threadId, commandId, effort }),
    threadId,
    commandId
  );
}

export function interruptTurn(threadId: string, commandId: string, turnId: string): Promise<Dispatch> {
  return dispatcherCommand(
    () => sessionDispatcherClient.interruptTurn({ sessionId: threadId, commandId, turnId }),
    threadId,
    commandId
  );
}

/** Closes or reopens the Session's admission. Closing stops its current turn and holds queued commands. */
export async function setSessionAdmission(threadId: string, action: "close" | "reopen"): Promise<void> {
  try {
    const request = { sessionId: threadId };
    if (action === "close") await sessionDispatcherClient.closeSession(request);
    else await sessionDispatcherClient.reopenSession(request);
  } catch (cause) {
    const outcome = cause instanceof ConnectError && cause.code !== Code.Unknown ? "refused" : "unconfirmed";
    throw new Error(`Session ${action} ${outcome}: ${displayableError(cause)}`, { cause });
  }
}

/** The Session or its fold may not have materialized. The caller's WatchSessionSummaries subscription
 * will observe when either becomes available. */
export async function threadScope(
  threadId: string,
  signal?: AbortSignal
): Promise<(ReadThreadEntitiesResponse & { cacheAccount: string | null }) | null> {
  let cacheAccount: string | null = null;
  const response = await readIfFound(() =>
    historyServiceClient.readThreadEntities(
      {
        sessionId: threadId,
        window: { case: "range", value: { startEntityIndex: 0n, limit: 1 } },
      },
      {
        signal,
        onHeader: (headers) => {
          cacheAccount = headers.get("Agentplane-Cache-Account");
        },
      }
    )
  );
  return response === null ? null : { ...response, cacheAccount };
}

export async function readThreadCommands(
  threadId: string,
  commandIds: readonly string[],
  signal: AbortSignal
): Promise<ThreadEntity[]> {
  if (!commandIds.length) return [];
  const response = await historyServiceClient.readThreadEntities(
    {
      sessionId: threadId,
      window: {
        case: "keys",
        value: { keys: commandIds.map((entityId) => ({ entityKind: ThreadEntityKind.COMMAND, entityId })) },
      },
    },
    { signal }
  );
  return response.entities.filter((row) => row.sessionId === threadId && row.entity.case === "command");
}

export async function getThread(threadId: string): Promise<ThreadView> {
  const thread = await findThread(threadId);
  if (!thread) throw new Error(`Thread ${threadId} not found`);
  return thread;
}

/** Join app-owned metadata with History's generated Session summary at the browser boundary. */
export async function findThread(threadId: string, signal?: AbortSignal): Promise<ThreadView | null> {
  const [metadata, summary] = await Promise.all([
    readIfFound(() => appServiceClient.getThreadMetadata({ threadId }, { signal })),
    readIfFound(() => historyServiceClient.getSessionSummary({ sessionId: threadId }, { signal })),
  ]);
  if (!metadata || !summary || !summary.environmentName) return null;
  validateThread(metadata, summary);
  return { metadata: { ...metadata, archived: false }, summary };
}

async function readIfFound<T>(read: () => Promise<T>): Promise<T | null> {
  try {
    return await read();
  } catch (error) {
    if (error instanceof ConnectError && error.code === Code.NotFound) return null;
    throw error;
  }
}

function assertKnownEnum(
  value: number,
  schema: { values: readonly { number: number; name: string }[] },
  label: string
): void {
  if (!schema.values.some((member) => member.number === value)) {
    throw new Error(`History Service returned an unknown ${label}: ${value}`);
  }
}

function validateThread(metadata: ThreadMetadata, summary: ThreadSummary): void {
  if (!metadata.createdAt) throw new Error("App returned Thread metadata without created_at");
  validateSummary(summary);
}

/** Read all App-owned metadata pages. */
export async function listThreadMetadata(signal?: AbortSignal): Promise<Map<string, ThreadMetadata>> {
  const metadata = new Map<string, ThreadMetadata>();
  const tokens = new Set<string>();
  let token = "";
  for (;;) {
    const page = await appServiceClient.listThreadMetadata({ limit: 200, pageToken: token }, { signal });
    for (const row of page.threads) metadata.set(row.threadId, row);
    if (!page.nextPageToken) break;
    if (tokens.has(page.nextPageToken)) throw new Error("Thread metadata page token did not advance");
    token = page.nextPageToken;
    tokens.add(token);
  }
  return metadata;
}

export function selectThreadWindow(
  listing: ThreadListing,
  openThreadId: string | null,
  sessions: readonly Session[],
  metadata: ReadonlyMap<string, ThreadMetadata>,
  summaries: ReadonlyMap<string, ThreadSummary>,
  historical: ReadonlyMap<string, HistoricalThread> = new Map(),
  historicalOverrides: ReadonlyMap<string, boolean> = new Map()
): ThreadWindow {
  const search = listing.search?.toLowerCase() ?? null;
  const sessionIds = new Set(sessions.map((session) => session.sessionId));
  const liveCandidates: ThreadView[] = sessions.map((session) => {
    const row = {
      ...(metadata.get(session.sessionId) ??
        create(ThreadMetadataSchema, { threadId: session.sessionId, createdAt: session.createdAt })),
      archived: session.status?.archived ?? false,
    };
    const summary = summaries.get(session.sessionId) ?? create(SessionSummarySchema, { sessionId: session.sessionId });
    validateThread(row, summary);
    return { metadata: row, summary, session } satisfies ThreadView;
  });
  const historicalCandidates: ThreadView[] = [...historical.values()]
    .filter((record) => !sessionIds.has(record.sessionId))
    .map((record) => {
      const row = {
        ...(metadata.get(record.sessionId) ?? create(ThreadMetadataSchema, { threadId: record.sessionId })),
        archived: historicalOverrides.get(record.sessionId) ?? record.archived,
      };
      const summary = summaries.get(record.sessionId) ?? create(SessionSummarySchema, { sessionId: record.sessionId });
      if (row.createdAt) validateThread(row, summary);
      else validateSummary(summary);
      return { metadata: row, summary, historical: true } satisfies ThreadView;
    });
  const candidates = [...liveCandidates, ...historicalCandidates].filter((thread) => {
    const id = thread.metadata.threadId;
    const environment = sessionEnvironment(thread.session);
    if (listing.sandboxUID && environment?.uid !== listing.sandboxUID) return false;
    return (
      search === null ||
      id.toLowerCase().startsWith(search) ||
      thread.metadata.name?.toLowerCase().includes(search) ||
      environment?.name.toLowerCase().includes(search)
    );
  });
  candidates.sort((left, right) => {
    const l = left.session?.createdAt ?? left.metadata.createdAt,
      r = right.session?.createdAt ?? right.metadata.createdAt;
    if (l?.seconds !== r?.seconds) return (l?.seconds ?? 0n) > (r?.seconds ?? 0n) ? -1 : 1;
    return (r?.nanos ?? 0) - (l?.nanos ?? 0) || right.metadata.threadId.localeCompare(left.metadata.threadId);
  });
  const archivedCount = candidates.filter((thread) => thread.metadata.archived).length;
  const filtered = candidates.filter((thread) => listing.includeArchived || !thread.metadata.archived);
  const visible = filtered.slice(0, listing.limit);
  const opened = [...liveCandidates, ...historicalCandidates].find(
    (thread) => thread.metadata.threadId === openThreadId
  );
  if (opened && !visible.some((thread) => thread.metadata.threadId === opened.metadata.threadId)) visible.push(opened);
  const threads = visible.map((thread) => {
    if (thread.historical) return thread;
    const session = thread.session!;
    const row = {
      ...thread.metadata,
    };
    validateThread(row, thread.summary);
    return { metadata: row, summary: thread.summary, session };
  });
  return { threads, more: filtered.length > listing.limit, archived_count: archivedCount };
}

function validateSummary(summary: ThreadSummary): void {
  const attachment = summary.attached;
  const spec = attachment?.spec;
  if (spec?.placement?.kind.case === "environmentHosted") {
    const harness = spec.placement.kind.value.harness;
    assertKnownEnum(harness, HarnessSchema, "Harness");
    if (harness === Harness.UNSPECIFIED) throw new Error("History Service returned an unspecified Harness");
  } else if (attachment && attachment.historicalHarness !== Harness.UNSPECIFIED) {
    assertKnownEnum(attachment.historicalHarness, HarnessSchema, "historical Harness");
  }
  if (summary.lastTurnStatus !== undefined) assertKnownEnum(summary.lastTurnStatus, TurnStatusSchema, "TurnStatus");
}

/** The environment History recorded for a Thread, absent until History records its name. */
export function summaryEnvironment(
  summary: Pick<ThreadSummary, "environmentName" | "environmentUid">
): { name: string; uid?: string } | undefined {
  return summary.environmentName === undefined
    ? undefined
    : { name: summary.environmentName, uid: summary.environmentUid };
}

export function sessionEnvironment(session: Session | undefined): ExactEnvironment | undefined {
  const placement = session?.placement?.kind;
  switch (placement?.case) {
    case "environmentHosted":
      return placement.value.environment;
    case "centralSamplerV1":
      return placement.value.executorEnvironment;
    default:
      return undefined;
  }
}

/** Set or clear the operator-managed name. */
export function renameThread(threadId: string, name: string | null): Promise<ThreadMetadata> {
  return appServiceClient.renameThread({ threadId, name: name ?? undefined });
}

export async function archiveThread(
  threadId: string,
  archived: boolean,
  historical = false
): Promise<HistoricalThread | undefined> {
  const action = archived ? "archive" : "unarchive";
  const request = { sessionId: threadId };
  if (!historical) {
    if (archived) await sessionDispatcherClient.archiveSession(request);
    else await sessionDispatcherClient.unarchiveSession(request);
    return undefined;
  }
  const { thread } = await (archived
    ? sessionDispatcherClient.archiveHistoricalThread(request)
    : sessionDispatcherClient.unarchiveHistoricalThread(request));
  if (!thread || thread.sessionId !== threadId || thread.archived !== archived) {
    throw new Error(`Dispatcher returned an invalid historical Thread after ${action}`);
  }
  return thread;
}
