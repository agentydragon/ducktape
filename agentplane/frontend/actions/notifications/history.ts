import { HistoryService } from "../../../history_service/api/history_service_pb";
import {
  getSessionSummaryRead,
  listSessionTurnsRead,
  readSessionEventsRead,
  waitForTurnArguments,
} from "../schemas/session_reads";
import { actionGroup } from "../rpc";
import {
  type NotificationTarget,
  type NotificationTitles,
  notificationTargets,
  readDecision,
  titledNotifications,
} from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = HistoryService.method;

export const historyActionGroup: string = actionGroup(HistoryService);

const session: NotificationTarget = { kind: "session", field: "session_id" };

const titles: NotificationTitles = new Map([
  [methods.getSessionSummary.name, ["Read Session summary", session]],
  [methods.readSessionEvents.name, ["Read Session events", session]],
  [methods.listSessionTurns.name, ["List Session turns", session]],
  ["wait_for_turn", ["Wait for a Session turn", session]],
]);

export const historyNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> =
  titledNotifications(titles);
export const historyNotificationTargets: ReadonlyMap<string, NotificationTarget> = notificationTargets(titles);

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
