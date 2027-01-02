import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import {
  batchGetDispatchesRead,
  getDispatchRead,
  getMailboxMessageRead,
  getMailboxStatusRead,
  getSessionRead,
  getSubscriptionRead,
  listSessionDispatchesRead,
  listSessionsRead,
  listSubscriptionsRead,
  readMailboxRead,
} from "../reads/sessions";
import { rpcEntry } from "../rpc";
import { readDecision, rpcNotification, sessionReference } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = SessionDispatcherService.method;

export const sessionEntry = <T>(handlers: T): [string, T] => rpcEntry(SessionDispatcherService, handlers);

const writesRequiringFullReview = new Set([methods.changeModel.name, methods.changeReasoningEffort.name]);

export const sessionNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  rpcNotification(methods.createSession, () => "Create Session"),
  rpcNotification(
    methods.submitInput,
    async ({ sessionId }, records) => `Send input to ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(methods.cancelDispatch, () => "Cancel Session command"),
  rpcNotification(
    methods.getSession,
    async ({ sessionId }, records) => `Read ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(methods.listSessions, () => "List Sessions"),
  rpcNotification(methods.getDispatch, () => "Read command delivery"),
  rpcNotification(
    methods.batchGetDispatches,
    async ({ sessionId }, records) =>
      `Read selected command deliveries for ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.listSessionDispatches,
    async ({ sessionId }, records) => `List command deliveries for ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.interruptTurn,
    async ({ sessionId }, records) => `Interrupt a turn of ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.changeModel,
    async ({ sessionId, model }, records) => `Switch ${await sessionReference(sessionId, records)} to ${model}`
  ),
  rpcNotification(
    methods.changeReasoningEffort,
    async ({ sessionId, effort }, records) =>
      `Set the reasoning effort of ${await sessionReference(sessionId, records)} to ${effort}`
  ),
  rpcNotification(
    methods.readMailbox,
    async ({ sessionId }, records) => `Read the inbox of ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.getMailboxStatus,
    async ({ sessionId }, records) => `Check the inbox of ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(methods.getMailboxMessage, () => "Check the status of a sent message"),
  rpcNotification(
    methods.acknowledgeMailbox,
    async ({ sessionId, throughCursor }, records) =>
      `Acknowledge the inbox of ${await sessionReference(sessionId, records)} through entry ${throughCursor}`
  ),
  rpcNotification(
    methods.getSubscription,
    async ({ sessionId }, records) => `Inspect a subscription of ${await sessionReference(sessionId, records)}`
  ),
  rpcNotification(
    methods.listSubscriptions,
    async ({ sessionId }, records) => `List the subscriptions of ${await sessionReference(sessionId, records)}`
  ),
]);

const reads = [
  getSessionRead,
  getDispatchRead,
  batchGetDispatchesRead,
  listSessionDispatchesRead,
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
