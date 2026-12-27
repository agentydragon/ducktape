import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode, type JSX } from "react";
import type { Thread } from "../../thread_service/api/threads_pb";
import { followConnect } from "../transport/connect";
import { WatchCollection } from "../transport/watch_collection";
import type { StreamConnection } from "../transport/stream_reader";
import { useStreamStatus, type StreamStatus } from "../transport/stream_status";
import { threads } from "./authored_client";

const PAGE_SIZE = 10;
interface Inventory {
  items: Thread[] | null;
  more: boolean;
  expand: () => void;
  status: StreamStatus;
}
const InventoryContext = createContext<Inventory | null>(null);
export function useThreadInventory(): Inventory | null {
  return useContext(InventoryContext);
}

// Match PostgreSQL's timestamp and UUID ordering without rounding to milliseconds.
function recentFirst(a: Thread, b: Thread): number {
  const x = a.lastActivityAt ?? a.createdAt;
  const y = b.lastActivityAt ?? b.createdAt;
  if (x && y) {
    if (x.seconds !== y.seconds) return x.seconds > y.seconds ? -1 : 1;
    if (x.nanos !== y.nanos) return y.nanos - x.nanos;
  }
  return a.threadId > b.threadId ? -1 : a.threadId < b.threadId ? 1 : 0;
}

export function ThreadInventoryProvider({ children }: { children: ReactNode }): JSX.Element {
  const [limit, setLimit] = useState(PAGE_SIZE);
  const [snapshot, setSnapshot] = useState<{ items: Thread[]; more: boolean; limit: number } | null>(null);
  const [connection, setConnection] = useState<StreamConnection>(() => ({ phase: "connecting", since: Date.now() }));
  useEffect(() => {
    const collection = new WatchCollection<Thread, string>({
      kind: "Authored Threads",
      key: (t) => t.threadId,
      removal: { key: (id) => id },
    });
    let live: StreamConnection = { phase: "connecting", since: Date.now() };
    const interrupt = () =>
      setConnection((previous) => (previous.phase === "live" ? { phase: "connecting", since: Date.now() } : previous));
    return followConnect((options) => threads.watchThreads({ limit: limit + 1 }, options), {
      initialFrameReady: ({ frame }) => frame.case === "caughtUp",
      onOpen: () => {
        collection.beginSnapshot();
        interrupt();
      },
      onConnection: (next) => {
        live = next;
        if (next.phase !== "live") setConnection(next);
        else if (collection.completed) setConnection(next);
      },
      onFrame: ({ frame }) => {
        collection.apply(frame);
        if (frame.case === "reconnectRequired") interrupt();
        if (frame.case !== "caughtUp") return;
        const ordered = collection.snapshotValues().sort(recentFirst);
        setSnapshot({ items: ordered.slice(0, limit), more: ordered.length > limit, limit });
        setConnection(live);
      },
    });
  }, [limit]);
  const status = useStreamStatus("Authored Threads", connection);
  const expand = useCallback(() => setLimit(limit + PAGE_SIZE), [limit]);
  const value = useMemo(
    () => ({
      items: snapshot?.items ?? null,
      more: snapshot?.limit === limit && snapshot.more && connection.phase === "live",
      expand,
      status,
    }),
    [connection.phase, expand, limit, snapshot, status]
  );
  return <InventoryContext.Provider value={value}>{children}</InventoryContext.Provider>;
}
