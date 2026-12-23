import {
  createContext,
  type Dispatch,
  type JSX,
  type ReactNode,
  type SetStateAction,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
} from "react";
import { useMatch, useSearchParams } from "react-router";

import { followHistoricalThreads, followSessions } from "../transport/session_dispatcher_client";
import type {
  HistoricalThread,
  Session,
} from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";

import { displayableError } from "../transport/client";
import { type Live, type WatchHealth } from "../transport/live";
import { backoff, type StreamConnection } from "../transport/stream_reader";
import { useStreamStatus } from "../transport/stream_status";
import { followSessionSummaries } from "../transport/history_service_client";
import { followThreadMetadata } from "../transport/thread_metadata";

import { type ThreadView, listThreadMetadata, selectThreadWindow, type ThreadListing } from "./client";
import {
  applySummaryUpdate,
  OPEN_THREAD_ACTIVITY_FIELDS,
  THREAD_LIST_ACTIVITY_FIELDS,
  THREAD_SUMMARY_FIELDS,
  type ThreadSummary,
} from "./summary_fields";

/** The Thread window. Sandboxes come from the EnvironmentService inventory watch (`SandboxesLiveProvider`), their one source. */
export type ThreadsSnapshot = {
  threads: ThreadView[];
  more: boolean;
  archived_count: number;
  updates_connected: boolean;
  activity_current: boolean;
  watch: WatchHealth;
  sandbox_uid?: string;
};

const DISABLED_CONNECTION: StreamConnection = { phase: "live", since: 0 };
const EMPTY_HISTORICAL_OVERRIDES: ReadonlyMap<string, boolean> = new Map();
const NOOP_SET_HISTORICAL_OVERRIDES: Dispatch<SetStateAction<Map<string, boolean>>> = () => undefined;

export const THREAD_PAGE = 50;
const SEARCH_PAUSE_MS = 300;

interface ThreadListingState {
  listing: ThreadListing;
  setListing: (listing: ThreadListing) => void;
  /** The search box's text, which every thread list shows and edits; `listing.search` follows it
   * once typing pauses. */
  searchInput: string;
  setSearchInput: (text: string) => void;
  setHistoricalArchived: (threadId: string, archived: boolean) => void;
}

// The complete Dispatcher inventory, independent of Thread search, archive filters and pagination.
const SessionInventoryContext = createContext<readonly Session[] | null>(null);

export function useSessionInventory(): readonly Session[] | null {
  return useContext(SessionInventoryContext);
}

const ThreadsLiveContext = createContext<Live<ThreadsSnapshot> | null>(null);
const ThreadListingContext = createContext<ThreadListingState | null>(null);
const DetailedThreadListingContext = createContext<((detailed: boolean) => void) | null>(null);

/** The Threads stream as one connection over its four watches. A failure that drops several (a network
 * change, an app rollout) reaches each with the same reason, which the result names once. */
export function combinedConnection(
  history: StreamConnection,
  metadata: StreamConnection,
  inventory: StreamConnection,
  historical: StreamConnection = DISABLED_CONNECTION
): StreamConnection {
  const sources = [history, metadata, inventory, historical];
  const disconnected = sources.filter((source) => source.phase !== "live");
  if (disconnected.length === 0) {
    return { phase: "live", since: Math.max(...sources.map((source) => source.since)) };
  }
  const reconnecting = disconnected.filter((source) => source.phase === "reconnecting");
  const since = Math.min(...disconnected.map((source) => source.since));
  if (reconnecting.length === 0) return { phase: "connecting", since };
  const errors = reconnecting.flatMap((source) =>
    source.phase === "reconnecting" && source.lastError ? [source.lastError] : []
  );
  return {
    phase: "reconnecting",
    since,
    attempt: Math.max(...reconnecting.map((source) => (source.phase === "reconnecting" ? source.attempt : 0))),
    lastError: errors.length === 0 ? null : [...new Set(errors)].join("; "),
  };
}

function threadWatchHealth(connected: boolean, since: number | null): WatchHealth {
  return {
    healthy: connected,
    failing: connected
      ? {}
      : {
          thread_updates: {
            error: "PostgreSQL notification listener is disconnected",
            since: new Date(since ?? Date.now()).toISOString(),
          },
        },
  };
}

/** Dispatcher watch owns membership; App metadata and History watches refresh their independent joins. */
export function useThreadsLive(
  listing: ThreadListing | null,
  openThreadId: string | null,
  detailedListing = false,
  historicalOverrides: ReadonlyMap<string, boolean> = EMPTY_HISTORICAL_OVERRIDES,
  setHistoricalOverrides: Dispatch<SetStateAction<Map<string, boolean>>> = NOOP_SET_HISTORICAL_OVERRIDES
): Live<ThreadsSnapshot> & { inventory: readonly Session[] | null } {
  const [inventory, setInventory] = useState<readonly Session[] | null>(null);
  const [state, setState] = useState<Pick<Live<ThreadsSnapshot>, "snapshot" | "health">>({
    snapshot: null,
    health: null,
  });
  const [connection, setConnection] = useState<StreamConnection>(() => ({ phase: "connecting", since: Date.now() }));
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const currentListing = useRef({ listing, openThreadId, detailedListing, historicalOverrides });
  currentListing.current = { listing, openThreadId, detailedListing, historicalOverrides };
  const refreshRef = useRef<() => void>(() => undefined);
  const sandboxUID = listing?.sandboxUID;
  const enabled = listing !== null;

  useEffect(() => {
    setInventory(null);
    setState({ snapshot: null, health: null });
    setRefreshError(null);
    if (!enabled) return;
    let closed = false;
    let inventoryReady = false;
    let updatesConnected = false;
    let disconnectedSince: number | null = null;
    let metadata: Awaited<ReturnType<typeof listThreadMetadata>> | null = null;
    const historicalThreads = new Map<string, HistoricalThread>();
    let historicalStaging = new Map<string, HistoricalThread>();
    let historicalSnapshotPending = false;
    let historicalReady = false;
    const sessions = new Map<string, Session>();
    const summaries = new Map<string, ThreadSummary>();
    const lifetime = new AbortController();
    let metadataRunning = false;
    let metadataDirty = false;
    let retryAttempt = 0;
    let retryTimer: number | undefined;
    let inventoryConnection: StreamConnection = { phase: "connecting", since: Date.now() };
    let metadataConnection: StreamConnection = { phase: "connecting", since: Date.now() };
    let historyConnection: StreamConnection = { phase: "connecting", since: Date.now() };
    let historicalConnection: StreamConnection = { phase: "connecting", since: Date.now() };
    let watchKey: string | null = null;
    let stopSummaries: (() => void)[] = [];
    let summaryConnections: StreamConnection[] = [];
    let generation = 0;
    let snapshotPending = false;

    function reportConnections(): void {
      setConnection(
        combinedConnection(
          historyConnection,
          metadataConnection,
          !inventoryReady && inventoryConnection.phase === "live"
            ? { phase: "connecting", since: inventoryConnection.since }
            : inventoryConnection,
          historicalConnection
        )
      );
    }

    function publishActivity(): void {
      const current = inventoryReady && inventoryConnection.phase === "live";
      if (!current) setInventory(null);
      const complete = current ? new Map(sessions) : null;
      setState((previous) =>
        previous.snapshot === null
          ? previous
          : {
              ...previous,
              snapshot: {
                ...previous.snapshot,
                activity_current: current,
                threads: !complete
                  ? previous.snapshot.threads
                  : previous.snapshot.threads.map((thread) => ({
                      ...thread,
                      session: complete.get(thread.metadata.threadId),
                    })),
              },
            }
      );
    }

    function currentWindow() {
      const { listing, openThreadId, detailedListing, historicalOverrides } = currentListing.current;
      if (closed || !inventoryReady || !historicalReady || metadata === null || listing === null) return null;
      const data = selectThreadWindow(
        listing,
        openThreadId,
        [...sessions.values()],
        metadata,
        summaries,
        historicalThreads,
        historicalOverrides
      );
      return { data, sandboxUID: listing.sandboxUID, openThreadId, detailedListing };
    }

    function publish(): void {
      if (snapshotPending) return;
      const selection = currentWindow();
      if (!selection) return;
      if (updatesConnected) disconnectedSince = null;
      else disconnectedSince ??= Date.now();
      const watch = threadWatchHealth(updatesConnected, disconnectedSince);
      setState({
        snapshot: {
          ...selection.data,
          activity_current: inventoryConnection.phase === "live",
          sandbox_uid: selection.sandboxUID,
          updates_connected: updatesConnected,
          watch,
        },
        health: watch,
      });
    }

    function refresh(): void {
      const selection = currentWindow();
      if (!selection) return;
      const { data, openThreadId: open, detailedListing: detailed } = selection;
      const ids = data.threads.map((thread) => thread.metadata.threadId).sort();
      const groups: { ids: string[]; fields: readonly string[] }[] = [];
      const common = [...THREAD_SUMMARY_FIELDS, ...(detailed ? THREAD_LIST_ACTIVITY_FIELDS : [])];
      const others = ids.filter((id) => id !== open);
      for (let start = 0; start < others.length; start += 200)
        groups.push({ ids: others.slice(start, start + 200), fields: common });
      if (open && ids.includes(open)) groups.push({ ids: [open], fields: [...common, ...OPEN_THREAD_ACTIVITY_FIELDS] });
      const key = JSON.stringify(groups);
      if (key !== watchKey) {
        watchKey = key;
        generation++;
        const current = generation;
        stopSummaries.forEach((stop) => stop());
        stopSummaries = [];
        summaryConnections = [];
        const staged = new Map(summaries);
        const pending = new Set<number>();
        groups.forEach((_, index) => pending.add(index));
        snapshotPending = pending.size > 0;
        if (groups.length === 0) historyConnection = DISABLED_CONNECTION;
        for (const { ids: group, fields } of groups) {
          const index = summaryConnections.length;
          summaryConnections.push({ phase: "connecting", since: Date.now() });
          stopSummaries.push(
            followSessionSummaries(
              {
                selected: { sessionIds: group, fieldMask: { paths: [...fields] }, fieldUpdates: true },
              },
              {
                onOpen: () => {
                  if (current === generation) {
                    pending.add(index);
                    snapshotPending = true;
                  }
                },
                onFrame: (frame) => {
                  if (closed || current !== generation) return;
                  switch (frame.observation.case) {
                    case "snapshot":
                      group.forEach((id) => staged.delete(id));
                      frame.observation.value.summaries.forEach((row) => staged.set(row.sessionId, row));
                      pending.delete(index);
                      break;
                    case "summary":
                      staged.set(frame.observation.value.sessionId, frame.observation.value);
                      break;
                    case "summaryUpdate": {
                      const update = frame.observation.value;
                      const id = update.summary?.sessionId;
                      const previous = id ? staged.get(id) : undefined;
                      if (!id || !previous) throw new Error("History updated a missing summary.");
                      staged.set(id, applySummaryUpdate(previous, update));
                      break;
                    }
                    case "removedSessionId":
                      staged.delete(frame.observation.value);
                      break;
                    case "reconnectRequired":
                      return;
                    default:
                      throw new Error("History returned an empty selected summaries watch frame.");
                  }
                  if (pending.size === 0) {
                    summaries.clear();
                    staged.forEach((row, id) => summaries.set(id, row));
                    snapshotPending = false;
                    publish();
                  }
                },
                onConnection: (next) => {
                  if (current === generation) {
                    summaryConnections[index] = next;
                    const disconnected = summaryConnections.find((connection) => connection.phase !== "live");
                    historyConnection = disconnected ?? {
                      phase: "live",
                      since: Math.max(...summaryConnections.map((connection) => connection.since)),
                    };
                    reportConnections();
                  }
                },
              }
            )
          );
        }
      }
      reportConnections();
      publish();
    }

    function reloadMetadata(): void {
      if (closed) return;
      metadataDirty = true;
      window.clearTimeout(retryTimer);
      if (metadataRunning) return;
      metadataRunning = true;
      void (async () => {
        while (metadataDirty && !closed) {
          metadataDirty = false;
          try {
            const next = await listThreadMetadata(lifetime.signal);
            if (closed) return;
            metadata = next;
            retryAttempt = 0;
            setRefreshError(null);
            refresh();
          } catch (reason) {
            if (closed || lifetime.signal.aborted) return;
            metadataDirty = false;
            setRefreshError(displayableError(reason));
            retryTimer = window.setTimeout(reloadMetadata, backoff(retryAttempt++));
          }
        }
        metadataRunning = false;
      })();
    }
    refreshRef.current = refresh;
    const stopInventory = followSessions({
      onOpen: (snapshot) => {
        if (snapshot) sessions.clear();
        inventoryReady = false;
        reportConnections();
        publishActivity();
      },
      onFrame: (frame) => {
        switch (frame.frame.case) {
          case "session":
            sessions.set(frame.frame.value.sessionId, frame.frame.value);
            break;
          case "caughtUp":
            inventoryReady = true;
            reportConnections();
            break;
          case "reconnectRequired":
            inventoryReady = false;
            reportConnections();
            publishActivity();
            return;
        }
        if (inventoryReady) {
          setInventory([...sessions.values()]);
          refresh();
        }
      },
      onConnection: (next) => {
        if (next.phase !== "live") inventoryReady = false;
        inventoryConnection = next;
        reportConnections();
        publishActivity();
      },
    });
    const stopMetadata = followThreadMetadata({
      onFrame: (frame) => {
        if (frame.changed === undefined) throw new Error("App returned an empty Thread metadata watch frame.");
        updatesConnected = frame.updatesConnected;
        reloadMetadata();
      },
      onConnection: (next) => {
        metadataConnection = next;
        reportConnections();
      },
    });
    const stopHistorical = followHistoricalThreads({
      onOpen: (snapshot) => {
        if (snapshot) {
          historicalSnapshotPending = true;
          historicalStaging = new Map();
        }
      },
      onFrame: (frame) => {
        switch (frame.frame.case) {
          case "thread": {
            const record = frame.frame.value;
            const target = historicalSnapshotPending ? historicalStaging : historicalThreads;
            target.set(record.sessionId, record);
            if (record.archived === currentListing.current.historicalOverrides.get(record.sessionId)) {
              setHistoricalOverrides((previous) => {
                if (previous.get(record.sessionId) !== record.archived) return previous;
                const next = new Map(previous);
                next.delete(record.sessionId);
                return next;
              });
            }
            break;
          }
          case "caughtUp":
            if (historicalSnapshotPending) {
              historicalThreads.clear();
              historicalStaging.forEach((record, id) => historicalThreads.set(id, record));
              historicalStaging = new Map();
              historicalSnapshotPending = false;
              setHistoricalOverrides((previous) => (previous.size === 0 ? previous : new Map()));
            }
            historicalReady = true;
            refresh();
            return;
          case "reconnectRequired":
            historicalSnapshotPending = true;
            historicalStaging = new Map();
            return;
          default:
            throw new Error("Dispatcher returned an empty historical Thread watch frame");
        }
        if (!historicalSnapshotPending) refresh();
      },
      onConnection: (next) => {
        historicalConnection = next;
        reportConnections();
      },
    });
    return () => {
      closed = true;
      generation++;
      refreshRef.current = () => undefined;
      window.clearTimeout(retryTimer);
      lifetime.abort();
      stopInventory();
      stopMetadata();
      stopHistorical();
      stopSummaries.forEach((stop) => stop());
    };
  }, [enabled, sandboxUID, setHistoricalOverrides]);

  useEffect(() => {
    // Listing changes reuse the watched inventory; its CaughtUp frame gates the initial join.
    refreshRef.current();
  }, [listing, openThreadId, detailedListing, historicalOverrides]);

  const stalled = refreshError
    ? `thread list refresh failed: ${refreshError}`
    : state.snapshot && !state.snapshot.updates_connected
      ? "thread updates disconnected; showing the last snapshot"
      : null;
  const stream = useStreamStatus("Threads", enabled ? connection : DISABLED_CONNECTION, enabled ? stalled : null);
  return { ...state, stream, inventory };
}

/** Generated watches shared by navigation and the open composer. */
export function ThreadsLiveProvider({
  openThreadId,
  children,
}: {
  openThreadId: string | null;
  children: ReactNode;
}): JSX.Element {
  const [listing, setListing] = useState<ThreadListing>({ limit: THREAD_PAGE, search: null, includeArchived: false });
  const [searchInput, setSearchInput] = useState("");
  const [detailedListing, setDetailedListing] = useState(false);
  const [historicalOverrides, setHistoricalOverrides] = useState<Map<string, boolean>>(() => new Map());
  const setHistoricalArchived = useCallback((threadId: string, archived: boolean) => {
    setHistoricalOverrides((previous) => new Map(previous).set(threadId, archived));
  }, []);
  useEffect(() => {
    const wanted = searchInput.trim() || null;
    if (wanted === listing.search) return;
    const timer = window.setTimeout(
      () => setListing({ ...listing, search: wanted, limit: THREAD_PAGE }),
      SEARCH_PAUSE_MS
    );
    return () => window.clearTimeout(timer);
  }, [searchInput, listing]);
  const live = useThreadsLive(listing, openThreadId, detailedListing, historicalOverrides, setHistoricalOverrides);
  return (
    <ThreadListingContext.Provider value={{ listing, setListing, searchInput, setSearchInput, setHistoricalArchived }}>
      <DetailedThreadListingContext.Provider value={setDetailedListing}>
        <SessionInventoryContext.Provider value={live.inventory}>
          <ThreadsLiveContext.Provider value={live}>{children}</ThreadsLiveContext.Provider>
        </SessionInventoryContext.Provider>
      </DetailedThreadListingContext.Provider>
    </ThreadListingContext.Provider>
  );
}

/** Ask the shared watch for activity timestamps while a detailed Thread list is mounted. */
export function useDetailedThreadListing(): void {
  const setDetailed = useContext(DetailedThreadListingContext);
  if (!setDetailed) throw new Error("A detailed Thread list requires ThreadsLiveProvider");
  useEffect(() => {
    setDetailed(true);
    return () => setDetailed(false);
  }, [setDetailed]);
}

/** `ThreadsLiveProvider` for the Thread a `/threads/:threadId` route has open. */
export function RoutedThreadsLiveProvider({ children }: { children: ReactNode }): JSX.Element {
  const threadRoute = useMatch("/threads/:threadId");
  const authored = useMatch("/t/:id");
  const [params] = useSearchParams();
  const attached = authored
    ? (params.get("session") ?? sessionStorage.getItem("agentplane:authored:session:" + authored.params.id))
    : null;
  return <ThreadsLiveProvider openThreadId={threadRoute?.params.threadId ?? attached}>{children}</ThreadsLiveProvider>;
}

export function useThreadListing(): ThreadListingState {
  const listing = useContext(ThreadListingContext);
  if (!listing) throw new Error("The thread listing requires ThreadsLiveProvider");
  return listing;
}

export function useRequiredThreadsLive(): Live<ThreadsSnapshot> {
  const live = useContext(ThreadsLiveContext);
  if (!live) throw new Error("Thread status requires ThreadsLiveProvider");
  return live;
}
