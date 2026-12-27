import type * as z from "zod";

import { sessionReads } from "../schemas/session_reads";
import { fixedActionNotification, readDecision } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const writesRequiringFullReview = new Set(["change_model", "change_reasoning_effort"]);

export const sessionNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  ["create", fixedActionNotification("Create Session")],
  ["submit_input", fixedActionNotification("Submit Session input")],
  ["cancel_dispatch", fixedActionNotification("Cancel Session command")],
  ["get_session", fixedActionNotification("Read Dispatcher Session")],
  ["list_sessions", fixedActionNotification("List Sessions")],
  ["get_dispatch", fixedActionNotification("Read command delivery")],
  ["interrupt_turn", fixedActionNotification("Interrupt Session turn")],
  ["change_model", fixedActionNotification("Change Session model")],
  ["change_reasoning_effort", fixedActionNotification("Change Session reasoning effort")],
]);

const scopes: Record<keyof typeof sessionReads, z.ZodType<string>> = {
  get_session: sessionReads.get_session.transform(({ session_id }) => `Session ${session_id}`),
  get_dispatch: sessionReads.get_dispatch.transform(({ command_id }) => `Input ${command_id}`),
  list_sessions: sessionReads.list_sessions.transform(
    ({ limit, page_token }) => `Sessions · up to ${limit || 50}${page_token ? " · next page" : ""}`
  ),
};

export function sessionReadDecision(name: string, input: unknown): ActionReadDecision {
  if (writesRequiringFullReview.has(name)) return { kind: "invalid" };
  return readDecision(scopes, name, input, "not-read");
}
