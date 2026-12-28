import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { ThreadCache } from "./thread_cache";
import { Code, ConnectError, type Client } from "@connectrpc/connect";
import { binaryClient } from "../transport/connect";
import { followFrames, type FrameHandlers } from "../transport/stream_reader";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import { getSession } from "./session_client";
import type { MailboxSubscription } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import {
  ReadThreadResponseSchema,
  ThreadService,
  type Message,
  type ReadThreadResponse,
  type Thread,
} from "../../thread_service/api/threads_pb";

export const threads: Client<typeof ThreadService> = binaryClient(ThreadService, "/upstream/threads");

export const pendingThread = (session: string): string => "agentplane:authored:pending:" + session;
export const threadPath = (id: string, session: string): string =>
  "/threads/" + encodeURIComponent(id) + "?session=" + encodeURIComponent(session);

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

export function readThread(
  threadId: string,
  before?: bigint,
  limit = 50,
  signal?: AbortSignal
): Promise<ReadThreadResponse> {
  return threads.readThread(
    {
      threadId,
      limit,
      cursor: before === undefined ? undefined : { case: "beforePosition", value: before },
    },
    { signal }
  );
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

interface Snapshot {
  thread: Thread;
  messages: Message[];
}
interface View extends Snapshot {
  cached?: boolean;
  loadOlder?: () => Promise<void>;
}

function restore(id: string, bytes: Uint8Array): Snapshot | undefined {
  try {
    const { thread, messages } = fromBinary(ReadThreadResponseSchema, bytes);
    if (thread?.threadId === id) return { thread, messages };
  } catch {
    /* A damaged entry is a cache miss. */
  }
  return undefined;
}

function merge(rows: Message[], changes: Message[], first: bigint): Message[] {
  const byPosition = new Map(rows.map((m) => [m.position, m]));
  for (const m of changes) {
    if (m.position >= first && m.revision > (byPosition.get(m.position)?.revision ?? 0n)) byPosition.set(m.position, m);
  }
  return [...byPosition.values()].sort((a, b) => Number(a.position - b.position));
}

export function followMessages(
  id: string,
  account: string | null,
  handlers: FrameHandlers<View> & { onReset: () => void }
): () => void {
  let committed: Snapshot | undefined;
  let cache: ThreadCache<Uint8Array> | null;
  let opened = false;
  let writing = false;
  let pending: Snapshot | null | undefined;
  // Coalesce checkpoints while a save is outstanding, including across reconnects.
  async function persist(snapshot: Snapshot | null) {
    if (!cache) return;
    pending = snapshot;
    if (writing) return;
    writing = true;
    try {
      while (pending !== undefined) {
        if (pending === null) {
          pending = undefined;
          await cache.save(null);
          continue;
        }
        const { thread, messages } = pending;
        pending = undefined;
        const tail = create(ReadThreadResponseSchema, { thread, messages: messages.slice(-50) });
        await cache.save(toBinary(ReadThreadResponseSchema, tail));
      }
    } finally {
      writing = false;
    }
  }
  return followFrames<View>(
    async (signal, deliver) => {
      if (!opened) {
        cache = await ThreadCache.openAuthored(account, id);
        const bytes = await cache?.read();
        signal.throwIfAborted();
        opened = true;
        if (bytes) committed = restore(id, bytes);
        if (committed) await handlers.onFrame({ ...committed, cached: true });
      }
      if (!committed) {
        const { thread, messages } = await readThread(id, undefined, 50, signal);
        signal.throwIfAborted();
        if (thread?.threadId !== id) throw new Error("Thread missing");
        committed = { thread, messages: messages.reverse() };
      }

      // A page can race a replay. Keep edits below the window while the page is
      // in flight; if it arrives first, the checkpoint merges into the wider window.
      let edits: Message[] | undefined;
      async function loadOlder() {
        const before = committed?.messages[0]?.position;
        if (!before || edits || signal.aborted) return;
        edits = [];
        try {
          const page = await readThread(id, before, 50, signal);
          if (signal.aborted || !committed) return;
          const first = page.messages.at(-1)?.position;
          if (first === undefined) return;
          const older = merge(page.messages, edits, first);
          committed = { thread: committed.thread, messages: [...older, ...committed.messages] };
          await handlers.onFrame({ ...committed, loadOlder });
        } finally {
          edits = undefined;
        }
      }
      const batch: Message[] = [];
      for await (const frame of threads.watchThread(
        { threadId: id, afterChange: committed.thread.lastChange, includeThread: true },
        { signal }
      )) {
        signal.throwIfAborted();
        if (frame.message) batch.push(frame.message);
        if (!frame.thread) continue;
        if (frame.thread.threadId !== id) throw new Error("Thread changed");
        const first: bigint = committed.messages[0]?.position ?? 1n;
        if (edits) for (const message of batch) if (message.position < first) edits.push(message);
        committed = { thread: frame.thread, messages: merge(committed.messages, batch, first) };
        batch.length = 0;
        await deliver({ ...committed, loadOlder });
        void persist(committed);
      }
    },
    {
      ...handlers,
      initialFrameTimeoutMs: 20000,
      onError(error) {
        if (
          error instanceof ConnectError &&
          [Code.OutOfRange, Code.PermissionDenied, Code.NotFound, Code.Unauthenticated].includes(error.code)
        ) {
          committed = undefined;
          void persist(null);
          handlers.onReset();
        }
        handlers.onError?.(error);
      },
    }
  );
}
