import { HistoryService } from "../../../history_service/api/history_service_pb";
import { actionArguments } from "../presentation";
import {
  getSessionSummaryRead,
  listSessionTurnsRead,
  readSessionEventsRead,
  waitForTurnArguments,
} from "../schemas/session_reads";
import { actionGroup } from "../rpc";
import { describedNotification, readDecision, rpcNotification, sessionReference } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = HistoryService.method;

export const historyActionGroup: string = actionGroup(HistoryService);

// wait_for_turn is the Action Service's own Action, not an RPC, so its arguments have no generated message.
const waitForTurnNotification: ActionNotificationFormatter = async (request, _previews, records) => {
  const parsed = waitForTurnArguments.safeParse(actionArguments(request));
  if (!parsed.success) return null;
  return describedNotification(
    request,
    `Wait for a turn of ${await sessionReference(parsed.data.session_id, records)}`
  );
};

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
  ["wait_for_turn", waitForTurnNotification],
]);

const reads = [getSessionSummaryRead, readSessionEventsRead, listSessionTurnsRead];

export function historyReadDecision(name: string, input: unknown): ActionReadDecision {
  if (name === "wait_for_turn") {
    const parsed = waitForTurnArguments.safeParse(input);
    if (!parsed.success) return { kind: "invalid" };
    const args = parsed.data;
    return {
      kind: "scoped",
      scope: `Session ${args.session_id} · wait ${args.wait_seconds}s after ${args.after_cursor ?? "0"}`,
    };
  }
  return readDecision(reads, name, input, "not-read");
}
