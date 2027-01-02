import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { count } from "../count";
import { nativeRead, type NativeRead } from "../rpc";

export const getSessionRead: NativeRead<typeof SessionDispatcherService.method.getSession> = nativeRead(
  SessionDispatcherService.method.getSession,
  { sessionId: true },
  ({ sessionId }) => `Session ${sessionId}`
);

export const getDispatchRead: NativeRead<typeof SessionDispatcherService.method.getDispatch> = nativeRead(
  SessionDispatcherService.method.getDispatch,
  { commandId: true },
  ({ commandId }) => `Delivery of input ${commandId}`
);

export const batchGetDispatchesRead: NativeRead<typeof SessionDispatcherService.method.batchGetDispatches> = nativeRead(
  SessionDispatcherService.method.batchGetDispatches,
  { sessionId: true, commandIds: true },
  ({ sessionId, commandIds }) => `Delivery of ${count(commandIds.length, "selected command")} for Session ${sessionId}`
);

export const listSessionDispatchesRead: NativeRead<typeof SessionDispatcherService.method.listSessionDispatches> =
  nativeRead(
    SessionDispatcherService.method.listSessionDispatches,
    { sessionId: true, limit: true, pageToken: true },
    ({ sessionId }) => `Retained command deliveries for Session ${sessionId}`
  );

export const listSessionsRead: NativeRead<typeof SessionDispatcherService.method.listSessions> = nativeRead(
  SessionDispatcherService.method.listSessions,
  // The limit and page token only shape the returned page, so the read names neither.
  { limit: true, pageToken: true },
  () => "All Sessions"
);

export const readMailboxRead: NativeRead<typeof SessionDispatcherService.method.readMailbox> = nativeRead(
  SessionDispatcherService.method.readMailbox,
  { sessionId: true, afterCursor: true, limit: true },
  ({ sessionId }) => `Entries in the inbox of Session ${sessionId}, without acknowledging them`
);

export const getMailboxStatusRead: NativeRead<typeof SessionDispatcherService.method.getMailboxStatus> = nativeRead(
  SessionDispatcherService.method.getMailboxStatus,
  { sessionId: true },
  ({ sessionId }) => `The inbox status of Session ${sessionId}`
);

export const getMailboxMessageRead: NativeRead<typeof SessionDispatcherService.method.getMailboxMessage> = nativeRead(
  SessionDispatcherService.method.getMailboxMessage,
  { messageId: true },
  ({ messageId }) => `Whether sent message ${messageId} was acknowledged`
);

export const getSubscriptionRead: NativeRead<typeof SessionDispatcherService.method.getSubscription> = nativeRead(
  SessionDispatcherService.method.getSubscription,
  { sessionId: true, subscriptionId: true },
  ({ sessionId, subscriptionId }) => `Subscription ${subscriptionId} of Session ${sessionId}`
);

// The Action does not expose include_provider_status; a request that sets it goes to full review.
export const listSubscriptionsRead: NativeRead<typeof SessionDispatcherService.method.listSubscriptions> = nativeRead(
  SessionDispatcherService.method.listSubscriptions,
  { sessionId: true, afterVersion: true, includeProviderStatus: false },
  ({ sessionId }) => `The subscriptions of Session ${sessionId}`
);
