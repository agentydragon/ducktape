import { binaryClient } from "../transport/connect";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import { getSession } from "./session_client";
import type { MailboxSubscription } from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import {
  ThreadService,
  type Message,
  type ReadThreadResponse,
  type Thread,
} from "../../../thread_service/api/threads/threads_pb";

const threads = binaryClient(ThreadService, "/upstream/threads");

export const pendingThread = (session: string): string => "agentplane:authored:pending:" + session;
export const threadPath = (id: string, session: string): string =>
  "/t/" + encodeURIComponent(id) + "?session=" + encodeURIComponent(session);

export async function setupThread(id: string, sessionId: string): Promise<void> {
  if (sessionStorage.getItem(pendingThread(sessionId)) !== id)
    throw new Error("No pending Thread setup for this Session.");
  const { identity } = await getSession(sessionId);
  if (!identity?.uid) throw new Error("Waiting for the Session Identity.");
  await threads.createThread({ threadId: id, agent: { name: identity.name, uid: identity.uid } });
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

export function deliveryStopped(s: MailboxSubscription): boolean {
  return s.cancelled || (!!s.expiresAt && Number(s.expiresAt.seconds) * 1000 <= Date.now());
}

export function currentAttachment(items: MailboxSubscription[]): MailboxSubscription | undefined {
  return items.find((s) => !deliveryStopped(s) && s.accepted !== false);
}

export function attachedID(s: MailboxSubscription): string | undefined {
  const provider = s.source?.provider;
  return provider?.case === "threads" ? provider.value.threadId : undefined;
}

export async function listThreads(after: string): Promise<Thread[]> {
  return (await threads.listThreads({ afterThreadId: after, limit: 10 })).threads;
}
export function readThread(threadId: string, before?: bigint, limit = 50): Promise<ReadThreadResponse> {
  return threads.readThread({
    threadId,
    limit,
    cursor: before === undefined ? undefined : { case: "beforePosition", value: before },
  });
}
export async function revision(threadId: string, m: Message, revision: bigint): Promise<Message | undefined> {
  return (await threads.readThreadMessage({ threadId, messageId: m.messageId, revision })).message;
}
export async function publish(
  threadId: string,
  idempotencyKey: string,
  body: string,
  edit: Message | null
): Promise<void> {
  if (edit) {
    await threads.editThreadMessage({
      threadId,
      messageId: edit.messageId,
      idempotencyKey,
      body,
      expectedRevision: edit.revision,
    });
  } else {
    await threads.postThreadMessage({ threadId, idempotencyKey, body });
  }
}
