import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import {
  getDispatchRead,
  getMailboxMessageRead,
  getMailboxStatusRead,
  getSessionRead,
  getSubscriptionRead,
  listSessionsRead,
  listSubscriptionsRead,
  readMailboxRead,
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

const methods = SessionDispatcherService.method;

export const sessionActionGroup: string = actionGroup(SessionDispatcherService);

const writesRequiringFullReview = new Set([methods.changeModel.name, methods.changeReasoningEffort.name]);

const session: NotificationTarget = { kind: "session", field: "session_id" };

const titles: NotificationTitles = new Map([
  // The Session ID is the one the new Session will take, so there is no record to name yet.
  [methods.createSession.name, ["Create Session"]],
  [methods.submitInput.name, ["Submit Session input", session]],
  [methods.cancelDispatch.name, ["Cancel Session command", session]],
  [methods.getSession.name, ["Read Dispatcher Session", session]],
  [methods.listSessions.name, ["List Sessions"]],
  [methods.getDispatch.name, ["Read command delivery"]],
  [methods.interruptTurn.name, ["Interrupt Session turn", session]],
  [methods.changeModel.name, ["Change Session model", session]],
  [methods.changeReasoningEffort.name, ["Change Session reasoning effort", session]],
  [methods.readMailbox.name, ["Read Session inbox", session]],
  [methods.getMailboxStatus.name, ["Check Session inbox", session]],
  [methods.getMailboxMessage.name, ["Check sent message"]],
  [methods.acknowledgeMailbox.name, ["Acknowledge Session inbox", session]],
  [methods.getSubscription.name, ["Inspect Session subscription", session]],
  [methods.listSubscriptions.name, ["List Session subscriptions", session]],
]);

export const sessionNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> =
  titledNotifications(titles);
export const sessionNotificationTargets: ReadonlyMap<string, NotificationTarget> = notificationTargets(titles);

const reads = [
  getSessionRead,
  getDispatchRead,
  listSessionsRead,
  readMailboxRead,
  getMailboxStatusRead,
  getMailboxMessageRead,
  getSubscriptionRead,
  listSubscriptionsRead,
];

export function sessionReadDecision(name: string, input: unknown): ActionReadDecision {
  if (writesRequiringFullReview.has(name)) return { kind: "invalid" };
  return readDecision(reads, name, input, "not-read");
}
