import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { HistoryCache } from "../storage/history_cache";
import { Code, ConnectError } from "@connectrpc/connect";
import { followFrames, type FrameHandlers } from "../transport/stream_reader";
import { ReadThreadResponseSchema, type Message, type Thread } from "../../thread_service/api/threads_pb";
import { threads, readThread } from "./client";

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
  let cache: HistoryCache<Uint8Array> | null;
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
        cache = await HistoryCache.open(account, ["authored-v1", id], (bytes: Uint8Array) => bytes.byteLength);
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
