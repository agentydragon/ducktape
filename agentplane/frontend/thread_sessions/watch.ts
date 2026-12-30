import { useCallback, useSyncExternalStore } from "react";

import type { MailboxSubscription } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { useCacheAccount } from "../composer/draft_presence";
import { followConnect } from "../transport/connect";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import type { StreamConnection } from "../transport/stream_reader";
import { type StreamStatus, streamRegistry } from "../transport/stream_status";
import { attachedID, deliveryStopped } from "./attachments";

interface Snapshot {
  /** Last complete set, in subscription version order. */
  items: MailboxSubscription[] | null;
  current: boolean;
  failed: boolean;
}

const WAITING: Snapshot = { items: null, current: false, failed: false };
const STREAM = "Thread attachments";

function follow(
  sessionId: string,
  publish: (change: Partial<Snapshot>, connection?: StreamConnection) => void
): () => void {
  const subscriptions = new Map<string, MailboxSubscription>();
  let items: MailboxSubscription[] | null = null;
  let caughtUp = false;
  let connection: StreamConnection = { phase: "connecting", since: Date.now() };
  let live: StreamConnection | undefined;
  let expiry: number | undefined;

  // The server sends no frame at expiry. Refresh all readers from the same clock.
  function publishItems(change: Partial<Snapshot> = {}, connection?: StreamConnection) {
    window.clearTimeout(expiry);
    if (items === null) return;
    let next = Infinity;
    for (const item of items) {
      if (item.expiresAt && !deliveryStopped(item)) next = Math.min(next, Number(item.expiresAt.seconds) * 1000);
    }
    if (Number.isFinite(next))
      expiry = window.setTimeout(
        () => {
          if (items === null) return;
          items = [...items];
          publishItems();
        },
        Math.min(2147483647, Math.max(0, next - Date.now()))
      );
    publish({ ...change, items }, connection);
  }

  const stop = followConnect((options) => sessionDispatcherClient.watchSubscriptions({ sessionId }, options), {
    onOpen: () => {
      subscriptions.clear();
      caughtUp = false;
    },
    onConnection: (next) => {
      if (next.phase === "live") {
        // A first upsert can arrive long before the opening checkpoint.
        live = next;
        return;
      }
      connection =
        next.phase === "reconnecting" && connection.phase !== "live" ? { ...next, since: connection.since } : next;
      publish(
        { current: false, ...(connection.phase === "reconnecting" && items === null && { failed: true }) },
        connection
      );
    },
    onFrame: ({ frame }) => {
      switch (frame.case) {
        case "upsert": {
          // An opening can span multiple pages while rows change. Keep one row per
          // subscription and move an updated row to its new position in version order.
          const replaced = subscriptions.delete(frame.value.subscriptionId);
          const attached = !!attachedID(frame.value);
          if (attached) subscriptions.set(frame.value.subscriptionId, frame.value);
          if (!caughtUp || (!attached && !replaced)) return;
          break;
        }
        case "caughtUp":
          caughtUp = true;
          if (live) connection = live;
          break;
        default:
          throw new Error("Invalid attachment watch frame");
      }
      items = [...subscriptions.values()];
      publishItems({ current: true, failed: false }, frame.case === "caughtUp" ? live : undefined);
    },
    initialFrameTimeoutMs: 5000,
    initialFrameReady: ({ frame }) => frame.case === "caughtUp",
  });
  return () => {
    stop();
    window.clearTimeout(expiry);
  };
}

interface Watch {
  snapshot: Snapshot;
  statusKey: symbol;
  listeners: Set<() => void>;
  stop: () => void;
}

// Create and release watches on subscription. An abandoned React render never starts an RPC.
const watches = new Map<string, Watch>();

function subscribe(key: string, sessionId: string, listener: () => void): () => void {
  let watch = watches.get(key);
  if (watch === undefined) {
    const entry: Watch = {
      snapshot: WAITING,
      statusKey: Symbol(STREAM),
      listeners: new Set([listener]),
      stop: () => {},
    };
    watches.set(key, entry);
    entry.stop = follow(sessionId, (change, connection) => {
      if (watches.get(key) !== entry) return;
      entry.snapshot = { ...entry.snapshot, ...change };
      if (connection) streamRegistry.report(entry.statusKey, STREAM, connection, null);
      for (const notify of entry.listeners) notify();
    });
    watch = entry;
  } else {
    watch.listeners.add(listener);
  }
  const entry = watch;
  return () => {
    entry.listeners.delete(listener);
    if (entry.listeners.size !== 0) return;
    watches.delete(key);
    entry.stop();
    streamRegistry.remove(entry.statusKey);
  };
}

export function useSessionAttachments(sessionId: string): Snapshot & { status: StreamStatus | null } {
  const account = useCacheAccount();
  const key = sessionId && account !== undefined ? JSON.stringify([account, sessionId]) : undefined;
  const subscribeToSession = useCallback(
    (listener: () => void) => (key === undefined ? () => {} : subscribe(key, sessionId, listener)),
    [key, sessionId]
  );
  const snapshot = useSyncExternalStore(subscribeToSession, () => (key && watches.get(key)?.snapshot) || WAITING);
  const status = useSyncExternalStore(streamRegistry.subscribe, () => {
    const watch = key && watches.get(key);
    return watch ? (streamRegistry.getStatuses().get(watch.statusKey) ?? null) : null;
  });
  return { ...snapshot, status };
}
