import { HistoryService } from "../../../history_service/api/history_service_pb";
import { getSessionSummaryRead, listSessionTurnsRead, readSessionEventsRead } from "../reads/history";
import { rpcEntries } from "../rpc";
import { readDecision, rpcNotification, sessionReference } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = HistoryService.method;

export const historyEntries = <T>(handlers: T): [string, T][] => rpcEntries(HistoryService, handlers);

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
]);

const reads = [getSessionSummaryRead, readSessionEventsRead, listSessionTurnsRead];

export function historyReadDecision(name: string, input: unknown): ActionReadDecision {
  return readDecision(reads, name, input, "not-read");
}
