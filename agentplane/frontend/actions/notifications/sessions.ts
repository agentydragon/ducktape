import type * as z from "zod";

import { sessionReads } from "../schemas/session_reads";
import { withCompatibilityAliases } from "../presentation";
import { fixedActionNotification, readDecision } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const writesRequiringFullReview = new Set([
  "ChangeModel",
  "ChangeReasoningEffort",
  "change_model",
  "change_reasoning_effort",
]);

export const sessionNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = withCompatibilityAliases(
  new Map([
    ["CreateSession", fixedActionNotification("Create Session")],
    ["SubmitInput", fixedActionNotification("Submit Session input")],
    ["CancelDispatch", fixedActionNotification("Cancel Session command")],
    ["GetSession", fixedActionNotification("Read Dispatcher Session")],
    ["ListSessions", fixedActionNotification("List Sessions")],
    ["GetDispatch", fixedActionNotification("Read command delivery")],
    ["InterruptTurn", fixedActionNotification("Interrupt Session turn")],
    ["ChangeModel", fixedActionNotification("Change Session model")],
    ["ChangeReasoningEffort", fixedActionNotification("Change Session reasoning effort")],
  ]),
  [
    ["create", "CreateSession"],
    ["submit_input", "SubmitInput"],
    ["cancel_dispatch", "CancelDispatch"],
    ["get_session", "GetSession"],
    ["list_sessions", "ListSessions"],
    ["get_dispatch", "GetDispatch"],
    ["interrupt_turn", "InterruptTurn"],
    ["change_model", "ChangeModel"],
    ["change_reasoning_effort", "ChangeReasoningEffort"],
  ]
);

const getSessionScope = sessionReads.GetSession.transform(({ session_id }) => `Session ${session_id}`);
const getDispatchScope = sessionReads.GetDispatch.transform(({ command_id }) => `Input ${command_id}`);
const listSessionsScope = sessionReads.ListSessions.transform(
  ({ limit, page_token }) => `Sessions · up to ${limit || 50}${page_token ? " · next page" : ""}`
);
const scopes: Record<string, z.ZodType<string>> = {
  GetSession: getSessionScope,
  get_session: getSessionScope,
  GetDispatch: getDispatchScope,
  get_dispatch: getDispatchScope,
  ListSessions: listSessionsScope,
  list_sessions: listSessionsScope,
};

export function sessionReadDecision(name: string, input: unknown): ActionReadDecision {
  if (writesRequiringFullReview.has(name)) return { kind: "invalid" };
  return readDecision(scopes, name, input, "not-read");
}
