import { fromJson } from "@bufbuild/protobuf";
import { fetchJson } from "../transport/client";
import { dispatcherSessionPath } from "../transport/session_dispatcher_client";
import { getSession } from "./session_client";
import {
  ListSubscriptionsResponseSchema,
  type MailboxSubscription,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import {
  ListThreadsResponseSchema,
  ReadThreadResponseSchema,
  ReadThreadMessageResponseSchema,
  type Message,
  type ReadThreadResponse,
  type Thread,
} from "../../../thread_service/api/threads/threads_pb";

const base = "/upstream/threads/v1/threads";
const path = (id: string) => base + "/" + encodeURIComponent(id);
const post = (url: string, body: object) =>
  fetchJson(url, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });

export const pendingThread = (session: string): string => "agentplane:authored:pending:" + session;
export const threadPath = (id: string, session: string): string =>
  "/t/" + encodeURIComponent(id) + "?session=" + encodeURIComponent(session);

export async function setupThread(id: string, sessionId: string): Promise<void> {
  if (sessionStorage.getItem(pendingThread(sessionId)) !== id)
    throw new Error("No pending Thread setup for this Session.");
  const { identity } = await getSession(sessionId);
  if (!identity?.uid) throw new Error("Waiting for the Session Identity.");
  await post(base, { threadId: id, agent: { name: identity.name, uid: identity.uid } });
  await post(dispatcherSessionPath(sessionId) + "/subscriptions:setupThread", {
    expectedIdentityUid: identity.uid,
    threadId: id,
  });
  sessionStorage.removeItem(pendingThread(sessionId));
}

export async function attachments(session: string, signal?: AbortSignal): Promise<MailboxSubscription[]> {
  const all: MailboxSubscription[] = [];
  let after = 0n;
  for (;;) {
    const { subscriptions } = fromJson(
      ListSubscriptionsResponseSchema,
      await fetchJson(dispatcherSessionPath(session) + "/subscriptions?after_version=" + after.toString(), { signal })
    );
    all.push(...subscriptions.filter((s) => s.source?.provider.case === "threads"));
    if (subscriptions.length < 128) return all;
    const last = subscriptions.at(-1);
    if (!last || last.version <= after) throw new Error("Invalid subscription page");
    after = last.version;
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
  return fromJson(
    ListThreadsResponseSchema,
    await fetchJson(base + "?limit=10&after_thread_id=" + encodeURIComponent(after))
  ).threads;
}
export async function readThread(id: string, before?: bigint, limit = 50): Promise<ReadThreadResponse> {
  const url =
    path(id) + "?limit=" + String(limit) + (before === undefined ? "" : "&before_position=" + before.toString());
  return fromJson(ReadThreadResponseSchema, await fetchJson(url));
}
export async function revision(id: string, m: Message, v: bigint): Promise<Message | undefined> {
  return fromJson(
    ReadThreadMessageResponseSchema,
    await fetchJson(path(id) + "/messages/" + encodeURIComponent(m.messageId) + "?revision=" + v.toString())
  ).message;
}
export async function publish(id: string, key: string, body: string, edit: Message | null): Promise<void> {
  const url = path(id) + "/messages";
  if (edit)
    await post(url + "/" + encodeURIComponent(edit.messageId) + ":edit", {
      idempotencyKey: key,
      body,
      expectedRevision: edit.revision.toString(),
    });
  else await post(url, { idempotencyKey: key, body });
}
