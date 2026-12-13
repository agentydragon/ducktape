import { historyReads, historyReadScope } from "../schemas/session_reads/history";
import { fixedActionNotification } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

export const historyNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  ["get_session_summary", fixedActionNotification("Read Session summary")],
  ["read_session_events", fixedActionNotification("Read Session events")],
  ["read_turns", fixedActionNotification("Read Session turns")],
  ["wait_for_turn", fixedActionNotification("Wait for a Session turn")],
]);

export function historyReadDecision(name: string, input: unknown): ActionReadDecision {
  if (!Object.hasOwn(historyReads, name)) return { kind: "not-read" };
  const scope = historyReadScope(name, input);
  return scope === undefined ? { kind: "invalid" } : { kind: "scoped", scope };
}
