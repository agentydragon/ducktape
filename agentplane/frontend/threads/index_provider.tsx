import { useQueries } from "@tanstack/react-query";
import type { Thread } from "../../thread_service/api/threads_pb";
import {
  type Context,
  createContext,
  useContext,
  type ReactNode,
  type JSX,
  useCallback,
  useState,
  useEffect,
} from "react";
import { type SessionNotices, useSessionNotices } from "../notifications/session_notices";
import { followDispatcherSubscriptions } from "../notifications/dispatcher_subscriptions";
import {
  type Session,
  type MailboxSubscription,
  SessionStatus_Admission as Admission,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { useOptionalStreamStatus } from "../transport/stream_status";
import type { StreamConnection } from "../transport/stream_reader";
import { useThreadInventory } from "./inventory";
import { useSessionInventory } from "../sessions/live";
import { attachedID, deliveryStopped } from "../thread_sessions/attachments";
import { readThread } from "./client";

// One watch per candidate Session, independent of how many loaded Threads share its Identity.
function SessionLinks({
  session,
  report,
}: {
  session: string;
  report: (session: string, items: MailboxSubscription[] | null) => void;
}): null {
  const [connection, setConnection] = useState<StreamConnection | null>(null);
  useEffect(() => {
    const subscriptions = new Map<string, MailboxSubscription>();
    let timer: number | undefined;
    function publishLinks() {
      window.clearTimeout(timer);
      let next = Infinity;
      for (const sub of subscriptions.values()) {
        if (sub.expiresAt && !deliveryStopped(sub)) next = Math.min(next, Number(sub.expiresAt.seconds) * 1000);
      }
      report(session, [...subscriptions.values()]);
      if (Number.isFinite(next)) timer = window.setTimeout(publishLinks, Math.min(2147483647, next - Date.now()));
    }
    const stop = followDispatcherSubscriptions(
      session,
      (sub) => {
        if (!attachedID(sub)) return;
        subscriptions.set(sub.subscriptionId, sub);
        publishLinks();
      },
      () => {
        subscriptions.clear();
        publishLinks();
      },
      setConnection
    );
    return () => {
      stop();
      window.clearTimeout(timer);
      report(session, null);
    };
  }, [session, report]);
  useOptionalStreamStatus("Thread attachments", connection);
  return null;
}

interface IndexState {
  subscribe: () => () => void;
  confirmClose: ReadonlySet<string>;
  setOpenThread: (thread: { id: string; uid: string } | undefined) => void;
  notices: SessionNotices;
  candidates: readonly Session[];
  items: readonly { thread: Thread; preview: string }[];
  subscriptions: ReadonlyMap<string, MailboxSubscription[]>;
  report: (session: string, items: MailboxSubscription[] | null) => void;
}

// Both the sidebar and /threads can be mounted. Keep a single set of attachment watches
// and a single preview budget, released when neither list is active.
function useIndexDetails(): IndexState {
  const [readers, setReaders] = useState(0);
  const subscribe = useCallback(() => {
    setReaders((n) => n + 1);
    return () => setReaders((n) => n - 1);
  }, []);
  const active = readers > 0;
  const inventory = useThreadInventory();
  const threads = inventory?.items ?? [];
  const [readPreview] = useState(previewReader);
  const previews = useQueries({
    queries: threads.map((thread) => ({
      queryKey: ["thread-preview", thread.threadId, thread.lastChange.toString()],
      enabled: active && thread.lastChange > 0n,
      staleTime: Infinity,
      gcTime: 60_000,
      queryFn: ({ signal }: { signal: AbortSignal }) => readPreview(thread.threadId, signal),
    })),
  });
  const items = threads.map((thread, i) => ({
    thread,
    preview:
      thread.lastChange === 0n
        ? "No messages yet"
        : (previews[i]?.data ?? (previews[i]?.error ? "Preview unavailable" : "")),
  }));

  // A direct URL may open a Thread outside the loaded index pages.
  const [openThread, setOpenThread] = useState<{ id: string; uid: string }>();
  const identities = new Set(active ? items.map(({ thread }) => thread.agent?.uid).filter(Boolean) : []);
  if (openThread) identities.add(openThread.uid);
  const sessions = useSessionInventory();
  const candidates = (sessions?.sessions ?? []).filter((s) => identities.has(s.identity?.uid));
  const [subscriptions, setSubscriptions] = useState(new Map<string, MailboxSubscription[]>());
  const report = useCallback((session: string, items: MailboxSubscription[] | null) => {
    setSubscriptions((old) => {
      const next = new Map(old);
      if (items) next.set(session, items);
      else next.delete(session);
      return next;
    });
  }, []);
  // One mailbox watch per linked Session across both lists and the open conversation.
  const visible = new Set(active ? threads.map((thread) => thread.threadId) : []);
  if (openThread) visible.add(openThread.id);
  const linked = new Set<string>();
  const confirmClose = new Set<string>();
  for (const { sessionId, status } of candidates) {
    for (const sub of subscriptions.get(sessionId) ?? []) {
      const id = attachedID(sub);
      if (!id || !visible.has(id) || deliveryStopped(sub) || sub.accepted === false) continue;
      linked.add(sessionId);
      if (status?.admission !== Admission.CLOSED) confirmClose.add(id);
    }
  }
  const notices = useSessionNotices([...linked]);
  return {
    subscribe,
    confirmClose,
    setOpenThread,
    notices,
    candidates,
    items,
    subscriptions,
    report,
  };
}

function previewReader() {
  let free = 4;
  const waiting: Array<() => void> = [];
  return async (id: string, signal: AbortSignal) => {
    if (free) free--;
    else await new Promise<void>((resolve) => waiting.push(resolve));
    try {
      signal.throwIfAborted();
      return (await readThread(id, undefined, 1, signal)).messages[0]?.body ?? "No messages yet";
    } finally {
      const next = waiting.shift();
      if (next) next();
      else free++;
    }
  };
}

export const IndexDetails: Context<IndexState | null> = createContext<IndexState | null>(null);

export function ThreadIndexProvider({ children }: { children: ReactNode }): JSX.Element {
  const details = useIndexDetails();
  const { candidates, report } = details;
  return (
    <IndexDetails.Provider value={details}>
      {candidates.map(({ sessionId }) => (
        <SessionLinks key={sessionId} session={sessionId} report={report} />
      ))}
      {children}
    </IndexDetails.Provider>
  );
}

// Prefer current attachments. A single stopped or declined subscription still explains delivery failures.
export function useThreadSessions(id: string, uid: string | undefined): Session[] {
  const details = useContext(IndexDetails);
  if (!uid || !details) return [];
  const current: Session[] = [];
  const stopped: Session[] = [];
  for (const session of details.candidates) {
    if (session.identity?.uid !== uid) continue;
    const matches = details.subscriptions.get(session.sessionId)?.filter((sub) => attachedID(sub) === id);
    if (!matches?.length) continue;
    if (matches.some((sub) => !deliveryStopped(sub) && sub.accepted !== false)) current.push(session);
    else stopped.push(session);
  }
  return current.length || stopped.length !== 1 ? current : stopped;
}
