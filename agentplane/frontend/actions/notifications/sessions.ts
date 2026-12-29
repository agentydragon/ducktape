import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { getDispatchRead, getSessionRead, listSessionsRead } from "../schemas/session_reads";
import { actionGroup } from "../rpc";
import { fixedActionNotification, readDecision } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = SessionDispatcherService.method;

export const sessionActionGroup: string = actionGroup(SessionDispatcherService);

const writesRequiringFullReview = new Set([methods.changeModel.name, methods.changeReasoningEffort.name]);

export const sessionNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  [methods.createSession.name, fixedActionNotification("Create Session")],
  [methods.submitInput.name, fixedActionNotification("Submit Session input")],
  [methods.cancelDispatch.name, fixedActionNotification("Cancel Session command")],
  [methods.getSession.name, fixedActionNotification("Read Dispatcher Session")],
  [methods.listSessions.name, fixedActionNotification("List Sessions")],
  [methods.getDispatch.name, fixedActionNotification("Read command delivery")],
  [methods.interruptTurn.name, fixedActionNotification("Interrupt Session turn")],
  [methods.changeModel.name, fixedActionNotification("Change Session model")],
  [methods.changeReasoningEffort.name, fixedActionNotification("Change Session reasoning effort")],
]);

const reads = [getSessionRead, getDispatchRead, listSessionsRead];

export function sessionReadDecision(name: string, input: unknown): ActionReadDecision {
  if (writesRequiringFullReview.has(name)) return { kind: "invalid" };
  return readDecision(reads, name, input, "not-read");
}
