import { sessionReads, sessionReadScope } from "../schemas/session_reads/sessions";
import { fixedActionNotification } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const writesRequiringFullReview = new Set(["change_model", "change_reasoning_effort"]);

export const sessionNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  ["create", fixedActionNotification("Create Session")],
  ["submit_input", fixedActionNotification("Submit Session input")],
  ["cancel_input", fixedActionNotification("Cancel Session input")],
  ["get_session", fixedActionNotification("Read Dispatcher Session")],
  ["list_sessions", fixedActionNotification("List Sessions")],
  ["get_dispatch", fixedActionNotification("Read input delivery")],
  ["interrupt_turn", fixedActionNotification("Interrupt Session turn")],
  ["change_model", fixedActionNotification("Change Session model")],
  ["change_reasoning_effort", fixedActionNotification("Change Session reasoning effort")],
]);

export function sessionReadDecision(name: string, input: unknown): ActionReadDecision {
  if (writesRequiringFullReview.has(name)) return { kind: "invalid" };
  if (!Object.hasOwn(sessionReads, name)) return { kind: "not-read" };
  const scope = sessionReadScope(name, input);
  return scope === undefined ? { kind: "invalid" } : { kind: "scoped", scope };
}
