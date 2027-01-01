import {
  createContext,
  type Dispatch,
  type JSX,
  type ReactNode,
  type SetStateAction,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useMatch } from "react-router";

import { followHistoricalSessions, followSessions } from "../transport/session_dispatcher_client";
import type { HistoricalSession, Session } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";

import { type Live, type WatchHealth } from "../transport/live";
import { type StreamConnection } from "../transport/stream_reader";
import { type StreamStatus, useStreamStatus } from "../transport/stream_status";
import { followSessionSummaries } from "../transport/history_service_client";
import { followSessionMetadata } from "../transport/session_metadata";
import { WatchCollection } from "../transport/watch_collection";
import type { SessionMetadata } from "../../app/api/app_service_pb";

import { type SessionListItem, selectSessionListPage, type SessionListing } from "./inventory";
import { useOptionalEnvironmentsLive } from "../environments/live";
import {
  OPEN_SESSION_ACTIVITY_FIELDS,
  SESSION_LIST_ACTIVITY_FIELDS,
  SESSION_SUMMARY_FIELDS,
  type SessionListSummary,
} from "./summary_fields";

/** The Session window. Environments come from the EnvironmentService inventory watch (`EnvironmentsLiveProvider`), their one source. */
export type SessionsSnapshot = {
  sessionItems: SessionListItem[];
  more: boolean;
  archived_count: number;
  updates_connected: boolean;
  activity_current: boolean;
  watch: WatchHealth;
  environmentUID?: string;
};

const DISABLED_CONNECTION: StreamConnection = { phase: "live", since: 0 };
const EMPTY_HISTORICAL_OVERRIDES: ReadonlyMap<string, boolean> = new Map();
const NOOP_SET_HISTORICAL_OVERRIDES: Dispatch<SetStateAction<Map<string, boolean>>> = () => undefined;

const DEFAULT_PAGE_SIZE = 50;
const SEARCH_PAUSE_MS = 300;

interface SessionListingState {
  pageSize: number;
  listing: SessionListing;
  setListing: (listing: SessionListing) => void;
  /** The search box's text, which every Session list shows and edits; `listing.search` follows it
   * once typing pauses. */
  searchInput: string;
  setSearchInput: (text: string) => void;
  setHistoricalArchived: (sessionId: string, archived: boolean) => void;
}

/** The complete Dispatcher inventory and the App's metadata for every Session, both independent of Session search,
 * archive filters and pagination, and the Sessions stream they arrive on. */
interface SessionInventory {
  sessions: readonly Session[] | null;
  /** By Session ID, from the metadata watch's last caught-up opening, kept through a reconnect; null before the first. */
  metadata: ReadonlyMap<string, SessionMetadata> | null;
  stream: StreamStatus;
}
const SessionInventoryContext = createContext<SessionInventory | null>(null);

/** Null outside the Sessions provider. */
export function useSessionInventory(): SessionInventory | null {
  return useContext(SessionInventoryContext);
}

const SessionsLiveContext = createContext<Live<SessionsSnapshot> | null>(null);
const SessionListingContext = createContext<SessionListingState | null>(null);
const DetailedSessionListingContext = createContext<((detailed: boolean) => void) | null>(null);

/** The Sessions stream as one connection over its four watches. A failure that drops several (a network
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

function sessionWatchHealth(connected: boolean, since: number | null): WatchHealth {
  return {
    healthy: connected,
    failing: connected
      ? {}
      : {
          session_updates: {
            error: "PostgreSQL notification listener is disconnected",
            since: new Date(since ?? Date.now()).toISOString(),
          },
        },
  };
}

/** Dispatcher watch owns membership; App metadata and History watches refresh their independent joins. */
export function useSessionsLive(
  listing: SessionListing | null,
  openSessionId: string | null,
  detailedListing = false,
  historicalOverrides: ReadonlyMap<string, boolean> = EMPTY_HISTORICAL_OVERRIDES,
  setHistoricalOverrides: Dispatch<SetStateAction<Map<string, boolean>>> = NOOP_SET_HISTORICAL_OVERRIDES
): Live<SessionsSnapshot> & {
  inventory: readonly Session[] | null;
  metadata: ReadonlyMap<string, SessionMetadata> | null;
} {
  const [inventory, setInventory] = useState<readonly Session[] | null>(null);
  const [metadataSnapshot, setMetadataSnapshot] = useState<ReadonlyMap<string, SessionMetadata> | null>(null);
  const [state, setState] = useState<Pick<Live<SessionsSnapshot>, "snapshot" | "health">>({
    snapshot: null,
    health: null,
  });
  const [connection, setConnection] = useState<StreamConnection>(() => ({ phase: "connecting", since: Date.now() }));
  // Search matches a live Environment's name; History records only its UID.
  const environments = useOptionalEnvironmentsLive()?.snapshot;
  const environmentNames = useMemo(
    () => new Map((environments ?? []).map((environment) => [environment.uid, environment.name])),
    [environments]
  );
  const currentListing = useRef({ listing, openSessionId, detailedListing, historicalOverrides, environmentNames });
  currentListing.current = { listing, openSessionId, detailedListing, historicalOverrides, environmentNames };
  const refreshRef = useRef<() => void>(() => undefined);
  const environmentUID = listing?.environmentUID;
  const enabled = listing !== null;

  useEffect(() => {
    setInventory(null);
    setMetadataSnapshot(null);
    setState({ snapshot: null, health: null });
    if (!enabled) return;
    let closed = false;
    let inventoryReady = false;
    let updatesConnected = false;
    let disconnectedSince: number | null = null;
    // The last complete metadata, kept through a reconnect until the next opening completes.
    let metadata: ReadonlyMap<string, SessionMetadata> | null = null;
    const metadataWatch = new WatchCollection<SessionMetadata>({
      kind: "Session metadata",
      key: (row) => row.sessionId,
    });
    const historicalSessions = new Map<string, HistoricalSession>();
    let historicalStaging = new Map<string, HistoricalSession>();
    let historicalSnapshotPending = false;
    let historicalReady = false;
    const sessions = new Map<string, Session>();
    const summaries = new Map<string, SessionListSummary>();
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
                sessionItems: !complete
                  ? previous.snapshot.sessionItems
                  : previous.snapshot.sessionItems.map((sessionItem) => ({
                      ...sessionItem,
                      session: complete.get(sessionItem.metadata.sessionId),
                    })),
              },
            }
      );
    }

    function currentWindow() {
      const { listing, openSessionId, detailedListing, historicalOverrides, environmentNames } = currentListing.current;
      if (closed || !inventoryReady || !historicalReady || metadata === null || listing === null) return null;
      const data = selectSessionListPage(
        listing,
        openSessionId,
        [...sessions.values()],
        metadata,
        summaries,
        environmentNames,
        historicalSessions,
        historicalOverrides
      );
      return { data, environmentUID: listing.environmentUID, openSessionId, detailedListing };
    }

    function publish(): void {
      if (snapshotPending) return;
      const selection = currentWindow();
      if (!selection) return;
      if (updatesConnected) disconnectedSince = null;
      else disconnectedSince ??= Date.now();
      const watch = sessionWatchHealth(updatesConnected, disconnectedSince);
      setState({
        snapshot: {
          ...selection.data,
          activity_current: inventoryConnection.phase === "live",
          environmentUID: selection.environmentUID,
          updates_connected: updatesConnected,
          watch,
        },
        health: watch,
      });
    }

    function refresh(): void {
      const selection = currentWindow();
      if (!selection) return;
      const { data, openSessionId: open, detailedListing: detailed } = selection;
      const ids = data.sessionItems.map((sessionItem) => sessionItem.metadata.sessionId).sort();
      const groups: { ids: string[]; fields: readonly string[] }[] = [];
      const common = [...SESSION_SUMMARY_FIELDS, ...(detailed ? SESSION_LIST_ACTIVITY_FIELDS : [])];
      const others = ids.filter((id) => id !== open);
      for (let start = 0; start < others.length; start += 200)
        groups.push({ ids: others.slice(start, start + 200), fields: common });
      if (open && ids.includes(open))
        groups.push({ ids: [open], fields: [...common, ...OPEN_SESSION_ACTIVITY_FIELDS] });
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
          // This connection's opening upserts, which replace the group's rows at its caught_up.
          const opening = new Map<string, SessionListSummary>();
          summaryConnections.push({ phase: "connecting", since: Date.now() });
          stopSummaries.push(
            followSessionSummaries(
              {
                selected: { sessionIds: group, fieldMask: { paths: [...fields] } },
              },
              {
                onOpen: () => {
                  if (current === generation) {
                    pending.add(index);
                    opening.clear();
                    snapshotPending = true;
                  }
                },
                onFrame: (frame) => {
                  if (closed || current !== generation) return;
                  const rows = pending.has(index) ? opening : staged;
                  switch (frame.observation.case) {
                    case "upsert":
                      rows.set(frame.observation.value.sessionId, frame.observation.value);
                      break;
                    case "removed":
                      rows.delete(frame.observation.value.sessionId);
                      break;
                    case "caughtUp":
                      if (!pending.delete(index)) break;
                      group.forEach((id) => staged.delete(id));
                      opening.forEach((row, id) => staged.set(id, row));
                      opening.clear();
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
    const stopMetadata = followSessionMetadata({
      onOpen: () => metadataWatch.beginSnapshot(),
      onFrame: (frame) => {
        metadataWatch.apply(frame.frame);
        if (frame.frame.case !== "caughtUp") return;
        updatesConnected = frame.updatesConnected;
        metadata = metadataWatch.snapshotByKey();
        setMetadataSnapshot(metadata);
        refresh();
      },
      onConnection: (next) => {
        metadataConnection = next;
        reportConnections();
      },
    });
    const stopHistorical = followHistoricalSessions({
      onOpen: (snapshot) => {
        if (snapshot) {
          historicalSnapshotPending = true;
          historicalStaging = new Map();
        }
      },
      onFrame: (frame) => {
        switch (frame.frame.case) {
          case "session": {
            const record = frame.frame.value;
            const target = historicalSnapshotPending ? historicalStaging : historicalSessions;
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
              historicalSessions.clear();
              historicalStaging.forEach((record, id) => historicalSessions.set(id, record));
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
            throw new Error("Dispatcher returned an empty historical Session watch frame");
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
      stopInventory();
      stopMetadata();
      stopHistorical();
      stopSummaries.forEach((stop) => stop());
    };
  }, [enabled, environmentUID, setHistoricalOverrides]);

  useEffect(() => {
    // Listing changes reuse the watched inventory; its CaughtUp frame gates the initial join.
    refreshRef.current();
  }, [listing, openSessionId, detailedListing, historicalOverrides, environmentNames]);

  const stalled =
    state.snapshot && !state.snapshot.updates_connected
      ? "Session updates disconnected; showing the last snapshot"
      : null;
  const stream = useStreamStatus("Sessions", enabled ? connection : DISABLED_CONNECTION, enabled ? stalled : null);
  return { ...state, stream, inventory, metadata: metadataSnapshot };
}

/** Generated watches shared by navigation and the open composer. */
export function SessionsLiveProvider({
  pageSize = DEFAULT_PAGE_SIZE,
  openSessionId,
  children,
}: {
  pageSize?: number;
  openSessionId: string | null;
  children: ReactNode;
}): JSX.Element {
  const [listing, setListing] = useState<SessionListing>({ limit: pageSize, search: null, includeArchived: false });
  const [searchInput, setSearchInput] = useState("");
  const [detailedListing, setDetailedListing] = useState(false);
  const [historicalOverrides, setHistoricalOverrides] = useState<Map<string, boolean>>(() => new Map());
  const setHistoricalArchived = useCallback((sessionId: string, archived: boolean) => {
    setHistoricalOverrides((previous) => new Map(previous).set(sessionId, archived));
  }, []);
  useEffect(() => {
    const wanted = searchInput.trim() || null;
    if (wanted === listing.search) return;
    const timer = window.setTimeout(() => setListing({ ...listing, search: wanted, limit: pageSize }), SEARCH_PAUSE_MS);
    return () => window.clearTimeout(timer);
  }, [searchInput, listing, pageSize]);
  const live = useSessionsLive(listing, openSessionId, detailedListing, historicalOverrides, setHistoricalOverrides);
  const inventory = useMemo(
    () => ({ sessions: live.inventory, metadata: live.metadata, stream: live.stream }),
    [live.inventory, live.metadata, live.stream]
  );
  return (
    <SessionListingContext.Provider
      value={{ pageSize, listing, setListing, searchInput, setSearchInput, setHistoricalArchived }}
    >
      <DetailedSessionListingContext.Provider value={setDetailedListing}>
        <SessionInventoryContext.Provider value={inventory}>
          <SessionsLiveContext.Provider value={live}>{children}</SessionsLiveContext.Provider>
        </SessionInventoryContext.Provider>
      </DetailedSessionListingContext.Provider>
    </SessionListingContext.Provider>
  );
}

/** Ask the shared watch for activity timestamps while a detailed Session list is mounted. */
export function useDetailedSessionListing(): void {
  const setDetailed = useContext(DetailedSessionListingContext);
  if (!setDetailed) throw new Error("A detailed Session list requires SessionsLiveProvider");
  useEffect(() => {
    setDetailed(true);
    return () => setDetailed(false);
  }, [setDetailed]);
}

/** `SessionsLiveProvider` for the Session a `/sessions/:sessionId` route has open. */
export function RoutedSessionsLiveProvider({
  children,
  pageSize,
}: {
  children: ReactNode;
  pageSize?: number;
}): JSX.Element {
  const sessionRoute = useMatch("/sessions/:sessionId");
  const [attached, setAttached] = useState<string | null>(null);
  return (
    <AttachedSessionContext.Provider value={setAttached}>
      <SessionsLiveProvider pageSize={pageSize} openSessionId={sessionRoute?.params.sessionId ?? attached}>
        {children}
      </SessionsLiveProvider>
    </AttachedSessionContext.Provider>
  );
}

const AttachedSessionContext = createContext<((id: string | null) => void) | null>(null);

// Include the attached Session in the activity watch even when it falls outside the list window.
export function useAttachedSession(id: string | undefined): void {
  const setAttached = useContext(AttachedSessionContext);
  useEffect(() => {
    if (!id || !setAttached) return;
    setAttached(id);
    return () => setAttached(null);
  }, [id, setAttached]);
}

export function useSessionListing(): SessionListingState {
  const listing = useContext(SessionListingContext);
  if (!listing) throw new Error("The session listing requires SessionsLiveProvider");
  return listing;
}

export function useRequiredSessionsLive(): Live<SessionsSnapshot> {
  const live = useContext(SessionsLiveContext);
  if (!live) throw new Error("Session status requires SessionsLiveProvider");
  return live;
}

/** The sessions-live snapshot when a provider is mounted, else null (e.g. a volumes test). */
export function useOptionalSessionsLive(): Live<SessionsSnapshot> | null {
  return useContext(SessionsLiveContext);
}
