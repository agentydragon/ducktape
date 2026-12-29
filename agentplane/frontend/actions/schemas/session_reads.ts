import * as z from "zod";

import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { HistoryService, type ReadSessionEventsRequest } from "../../../history_service/api/history_service_pb";
import { nativeRead, type NativeRead } from "../rpc";

export const getSessionRead: NativeRead<typeof SessionDispatcherService.method.getSession> = nativeRead(
  SessionDispatcherService.method.getSession,
  { sessionId: true },
  ({ sessionId }) => `Session ${sessionId}`
);

export const getDispatchRead: NativeRead<typeof SessionDispatcherService.method.getDispatch> = nativeRead(
  SessionDispatcherService.method.getDispatch,
  { commandId: true },
  ({ commandId }) => `Input ${commandId}`
);

export const listSessionsRead: NativeRead<typeof SessionDispatcherService.method.listSessions> = nativeRead(
  SessionDispatcherService.method.listSessions,
  { limit: true, pageToken: true },
  ({ limit, pageToken }) => `Sessions · up to ${limit || 50}${pageToken ? " · next page" : ""}`
);

export const readMailboxRead: NativeRead<typeof SessionDispatcherService.method.readMailbox> = nativeRead(
  SessionDispatcherService.method.readMailbox,
  { sessionId: true, afterCursor: true, limit: true },
  ({ sessionId, afterCursor, limit }) =>
    `Session ${sessionId} inbox · up to ${limit || 50} entries after cursor ${afterCursor}`
);

export const getMailboxStatusRead: NativeRead<typeof SessionDispatcherService.method.getMailboxStatus> = nativeRead(
  SessionDispatcherService.method.getMailboxStatus,
  { sessionId: true },
  ({ sessionId }) => `Session ${sessionId} inbox status`
);

export const getMailboxMessageRead: NativeRead<typeof SessionDispatcherService.method.getMailboxMessage> = nativeRead(
  SessionDispatcherService.method.getMailboxMessage,
  { messageId: true },
  ({ messageId }) => `Sent message ${messageId}`
);

export const getSubscriptionRead: NativeRead<typeof SessionDispatcherService.method.getSubscription> = nativeRead(
  SessionDispatcherService.method.getSubscription,
  { sessionId: true, subscriptionId: true },
  ({ sessionId, subscriptionId }) => `Session ${sessionId} subscription ${subscriptionId}`
);

// The Action does not expose include_provider_status; a request that sets it goes to full review.
export const listSubscriptionsRead: NativeRead<typeof SessionDispatcherService.method.listSubscriptions> = nativeRead(
  SessionDispatcherService.method.listSubscriptions,
  { sessionId: true, afterVersion: true, includeProviderStatus: false },
  ({ sessionId, afterVersion }) =>
    `Session ${sessionId} subscriptions${afterVersion ? ` after version ${afterVersion}` : ""}`
);

export const getSessionSummaryRead: NativeRead<typeof HistoryService.method.getSessionSummary> = nativeRead(
  HistoryService.method.getSessionSummary,
  { sessionId: true },
  ({ sessionId }) => `Session ${sessionId}`
);

// The card names the kinds and whether long bodies are cut; the other view options only shape the returned page.
export const readSessionEventsRead: NativeRead<typeof HistoryService.method.readSessionEvents> = nativeRead(
  HistoryService.method.readSessionEvents,
  { sessionId: true, select: true, limit: true, view: true, kinds: true },
  (args) => `Session ${args.sessionId} · up to ${args.limit} events ${eventSelection(args)}`
);

export const listSessionTurnsRead: NativeRead<typeof HistoryService.method.listSessionTurns> = nativeRead(
  HistoryService.method.listSessionTurns,
  { sessionId: true, limit: true, beforeTurnId: true },
  (args) =>
    `Session ${args.sessionId} · up to ${args.limit} turns${args.beforeTurnId ? ` before turn ${args.beforeTurnId}` : ""}`
);

// `wait_for_turn` is the Action Service's own wait, not a reflected RPC, so its arguments have no generated type.
export const waitForTurnArguments: z.ZodType<{
  session_id: string;
  after_cursor?: string | undefined;
  wait_seconds: number;
}> = z.strictObject({
  session_id: z.string().min(1),
  after_cursor: z
    .string()
    .regex(/^(0|[1-9][0-9]{0,19})$/)
    .optional(),
  wait_seconds: z.number().positive().max(30),
});

function count(n: number, noun: string): string {
  return n === 1 ? `1 ${noun}` : `${n} ${noun}s`;
}

// Where a ReadSessionEvents page starts, in a few words.
export function eventSelection(args: ReadSessionEventsRequest): string {
  const select = args.select;
  switch (select.case) {
    case "turns":
      return `from ${count(select.value.turnIds.length, "turn")}`;
    case "items":
      return `from ${count(select.value.itemIds.length, "item")}`;
    case "commands":
      return `from ${count(select.value.commandIds.length, "command")}`;
    case "beforeCursor":
      return `before cursor ${select.value}`;
    case "afterCursor":
      return `after cursor ${select.value}`;
    case undefined:
      return "after cursor 0";
  }
}
