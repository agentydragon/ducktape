import { HistoryService } from "../../../history_service/api/history_service_pb";
import {
  getSessionSummaryRead,
  listSessionTurnsRead,
  readSessionEventsRead,
  waitForTurnArguments,
} from "../schemas/session_reads";
import { actionGroup } from "../rpc";
import { fixedActionNotification, readDecision } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = HistoryService.method;

export const historyActionGroup: string = actionGroup(HistoryService);

export const historyNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  [methods.getSessionSummary.name, fixedActionNotification("Read Session summary")],
  [methods.readSessionEvents.name, fixedActionNotification("Read Session events")],
  [methods.listSessionTurns.name, fixedActionNotification("List Session turns")],
  ["wait_for_turn", fixedActionNotification("Wait for a Session turn")],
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
