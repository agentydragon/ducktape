import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import { getSession } from "../sessions/dispatcher_client";
import type { MailboxSubscription } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { threads } from "../threads/client";

export const pendingThread = (session: string): string => "agentplane:authored:pending:" + session;
// Only unfinished launches have no backend attachment to discover yet.
export function pendingSession(id: string): string | undefined {
  const prefix = pendingThread("");
  const key = Object.keys(sessionStorage).find((key) => key.startsWith(prefix) && sessionStorage.getItem(key) === id);
  return key?.slice(prefix.length);
}

export const threadPath = (id: string): string => "/threads/" + encodeURIComponent(id);

export async function setupThread(id: string, sessionId: string): Promise<void> {
  if (sessionStorage.getItem(pendingThread(sessionId)) !== id)
    throw new Error("No pending Thread setup for this Session.");
  const { identity } = await getSession(sessionId);
  if (!identity?.uid) throw new Error("Waiting for the Session Identity.");
  await threads.createThread({ threadId: id, agent: { uid: identity.uid } });
  await sessionDispatcherClient.setupThreadSubscription({ sessionId, expectedIdentityUid: identity.uid, threadId: id });
  sessionStorage.removeItem(pendingThread(sessionId));
}

export async function attachments(sessionId: string, signal?: AbortSignal): Promise<MailboxSubscription[]> {
  const all: MailboxSubscription[] = [];
  let afterVersion = 0n;
  for (;;) {
    const { subscriptions } = await sessionDispatcherClient.listSubscriptions({ sessionId, afterVersion }, { signal });
    all.push(...subscriptions.filter((s) => s.source?.provider.case === "threads"));
    if (subscriptions.length < 128) return all;
    const last = subscriptions.at(-1);
    if (!last || last.version <= afterVersion) throw new Error("Invalid subscription page");
    afterVersion = last.version;
  }
}

export function deliveryStopped(s: MailboxSubscription, now: number = Date.now()): boolean {
  return s.cancelled || (!!s.expiresAt && Number(s.expiresAt.seconds) * 1000 <= now);
}

export function currentAttachment(items: MailboxSubscription[]): MailboxSubscription | undefined {
  return items.find((s) => !deliveryStopped(s) && s.accepted !== false);
}

export function attachedID(s: MailboxSubscription): string | undefined {
  const provider = s.source?.provider;
  return provider?.case === "threads" ? provider.value.threadId : undefined;
}
