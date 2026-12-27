import { binaryClient } from "../transport/connect";
import { followFrames, type FrameHandlers } from "../transport/stream_reader";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import { getSession } from "./session_client";
import type { MailboxSubscription } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { ThreadService, type Message, type ReadThreadResponse, type Thread } from "../../thread_service/api/threads_pb";

const threads = binaryClient(ThreadService, "/upstream/threads");

export const pendingThread = (session: string): string => "agentplane:authored:pending:" + session;
export const threadPath = (id: string, session: string): string =>
  "/threads/" + encodeURIComponent(id) + "?session=" + encodeURIComponent(session);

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

export const THREAD_PAGE_SIZE = 10;
export async function renameAuthoredThread(threadId: string, title: string | null): Promise<Thread> {
  const { thread } = await threads.renameThread({ threadId, title: title ?? "" });
  if (!thread) throw new Error("Missing renamed Thread");
  return thread;
}
export async function listThreads(after: string): Promise<Thread[]> {
  return (await threads.listThreads({ afterThreadId: after, limit: THREAD_PAGE_SIZE })).threads;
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

// Seed the requested window on every connection. A checkpoint commits all
// subsequent edits and the participant state together, including revocation.
export function followMessages(
  id: string,
  limit: number,
  handlers: FrameHandlers<{ thread: Thread; messages: Message[] }>
): () => void {
  return followFrames(
    async (signal, deliver) => {
      const initial = await threads.readThread({ threadId: id, limit: 50 }, { signal });
      if (!initial.thread) throw new Error("Thread missing");
      const rows = initial.messages;
      while (rows.length < limit && (rows.at(-1)?.position ?? 1n) > 1n) {
        const older = await threads.readThread(
          { threadId: id, limit: 50, cursor: { case: "beforePosition", value: rows.at(-1)!.position } },
          { signal }
        );
        if (!older.messages.length) break;
        rows.push(...older.messages);
      }
      const window = new Map(rows.map((m) => [m.position, m]));
      const first = rows.at(-1)?.position ?? 1n;
      for await (const frame of threads.watchThread(
        { threadId: id, afterChange: initial.thread.lastChange, includeThread: true },
        { signal }
      )) {
        if (frame.message && frame.message.position >= first) window.set(frame.message.position, frame.message);
        if (frame.thread) {
          if (frame.thread.threadId !== id) throw new Error("Thread changed");
          await deliver({
            thread: frame.thread,
            messages: [...window.values()].sort((a, b) => Number(a.position - b.position)),
          });
        }
      }
    },
    { ...handlers, initialFrameTimeoutMs: 20000 }
  );
}
