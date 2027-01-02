import { Code, ConnectError } from "@connectrpc/connect";
import { historyServiceClient } from "../transport/history_service_client";
import { required } from "../transport/response_fields";
import {
  SessionViewEntityKind,
  type SessionViewEntity,
  type ReadEntityEvidenceRequest,
  type ReadEntityEvidenceResponse,
  type ReadNativeFramesRequest,
  type ReadNativeFramesResponse,
  type ReadSessionEventsRequest,
  type ReadSessionEventsResponse,
  type ReadSessionObservationsRequest,
  type ReadSessionObservationsResponse,
  type FindSessionsResponse,
  type SessionSummary,
} from "../../history_service/api/history_service_pb";

export async function getSessionSummary(sessionId: string, signal?: AbortSignal): Promise<SessionSummary> {
  return required((await historyServiceClient.getSessionSummary({ sessionId }, { signal })).summary, "summary");
}

export function findEnvironmentSessions(
  environmentUid: string,
  afterSessionId: string,
  limit: number,
  signal: AbortSignal
): Promise<FindSessionsResponse> {
  return historyServiceClient.findSessions({ environmentUid, afterSessionId, limit }, { signal });
}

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
export async function sessionObservationEntry(
  request: ReadSessionEventsRequest,
  signal?: AbortSignal
): Promise<ReadSessionEventsResponse> {
  if (request.select.case !== "afterCursor" || request.limit !== 1) {
    throw new Error("Chronological observation entry requests must read after a cursor with limit 1");
  }
  const requestedCursor = request.select.value + 1n;
  if (requestedCursor < 1n) {
    throw new ConnectError(`no observation at ${requestedCursor} in this sessionItem`, Code.NotFound);
  }

  const { sessionId } = request;
  const summary = await getSessionSummary(sessionId, signal);
  const watermark = await historyServiceClient.readSessionObservations({ sessionId, limit: 1 }, { signal });
  if (requestedCursor > watermark.lastCursor) {
    if (requestedCursor <= summary.foldedThrough) {
      throw new Error(`History Service has not committed cursor ${requestedCursor} used by its fold`);
    }
    throw new ConnectError(`no observation at ${requestedCursor} in this sessionItem`, Code.NotFound);
  }

  const page = await historyServiceClient.readSessionEvents(request, { signal });
  const unstored = [...page.settlements.flatMap((settlement) => settlement.ranges), ...page.removed];
  if (nextStored(requestedCursor - 1n, unstored) !== requestedCursor) {
    throw new ConnectError(`no observation at ${requestedCursor} in this sessionItem`, Code.NotFound);
  }
  if (page.entries.length !== 1 || page.entries[0]!.cursor !== requestedCursor) {
    throw new Error(`History Service did not return requested cursor ${requestedCursor}`);
  }
  return page;
}

export async function sessionObservations(
  request: ReadSessionObservationsRequest,
  signal?: AbortSignal
): Promise<ReadSessionObservationsResponse> {
  const response = await historyServiceClient.readSessionObservations(request, { signal });
  validateObservationPage(response, request);
  return response;
}

export function sessionEvidence(
  request: ReadEntityEvidenceRequest,
  signal?: AbortSignal
): Promise<ReadEntityEvidenceResponse> {
  return historyServiceClient.readEntityEvidence(request, { signal });
}

export function sessionNativeFrames(
  request: ReadNativeFramesRequest,
  signal?: AbortSignal
): Promise<ReadNativeFramesResponse> {
  return historyServiceClient.readNativeFrames(request, { signal });
}

export async function readSessionViewCommands(
  sessionId: string,
  commandIds: readonly string[],
  signal: AbortSignal
): Promise<SessionViewEntity[]> {
  if (!commandIds.length) return [];
  const response = await historyServiceClient.readSessionViewEntities(
    {
      sessionId,
      window: {
        case: "keys",
        value: { keys: commandIds.map((entityId) => ({ entityKind: SessionViewEntityKind.COMMAND, entityId })) },
      },
    },
    { signal }
  );
  return response.entities.filter((row) => row.sessionId === sessionId && row.entity.case === "command");
}
