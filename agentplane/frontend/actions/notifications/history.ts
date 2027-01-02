import { HistoryService } from "../../../history_service/api/history_service_pb";
import {
  batchGetSessionSummariesRead,
  findSessionsRead,
  getSessionSummaryRead,
  listSessionTurnsRead,
  readEntityEvidenceRead,
  readEventBodiesRead,
  readNativeFramesRead,
  readSessionEventsRead,
  readSessionObservationsRead,
} from "../reads/history";
import { rpcEntry } from "../rpc";
import { environmentReference, readDecision, rpcNotification, sessionReference } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = HistoryService.method;

export const historyEntry = <T>(handlers: T): [string, T] => rpcEntry(HistoryService, handlers);

export const historyNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  rpcNotification(
    methods.getSessionSummary,
    async ({ sessionId }, records) => `Read the summary of ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.readSessionEvents,
    async ({ sessionId }, records) => `Read the events of ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.listSessionTurns,
    async ({ sessionId }, records) => `List the turns of ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.readEventBodies,
    async ({ sessionId }, records) => `Read selected event bodies from ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.readSessionObservations,
    async ({ sessionId }, records) => `Read observations of ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(methods.batchGetSessionSummaries, () => "Read selected Session summaries"),
  rpcNotification(
    methods.findSessions,
    async ({ environmentUid }, records) => `Find Sessions of ${await environmentReference(environmentUid, records)}`
  ),
  rpcNotification(
    methods.readEntityEvidence,
    async ({ sessionId }, records) => `Read History evidence of ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.readNativeFrames,
    async ({ sessionId }, records) => `Read native History frames of ${await sessionReference(sessionId, records)}`
  ),
]);

const reads = [
  getSessionSummaryRead,
  readSessionEventsRead,
  listSessionTurnsRead,
  readEventBodiesRead,
  readSessionObservationsRead,
  batchGetSessionSummariesRead,
  findSessionsRead,
  readEntityEvidenceRead,
  readNativeFramesRead,
];

export function historyReadDecision(name: string, input: unknown): ActionReadDecision {
  return readDecision(reads, name, input, "not-read");
}
