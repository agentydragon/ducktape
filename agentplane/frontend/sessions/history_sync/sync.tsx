/**
 * The Session view's rows and bodies, folded in the browser from History's Events.
 *
 * Opening a Session lists its newest turns, then follows its Events from the oldest turn that fills
 * a screen, or folds the Events this browser saved of it and follows on from where they end. A
 * reader who leaves a Session keeps its window, suspended, and comes back to it following on.
 */
import {
  createContext,
  type JSX,
  type ReactNode,
  useContext,
  useEffect,
  useMemo,
  useState,
  useSyncExternalStore,
} from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import type { IBackoff } from "cockatiel";

import { displayableError } from "../../transport/client";
import { Listeners } from "../../transport/listeners";
import { RETRY_BACKOFF } from "../../transport/stream_reader";
import { followSessionSummaries } from "../../transport/history_service_client";
import { historyReads } from "./reads";
import type { SessionViewEntity, SessionViewPayloadReference } from "../../../history_service/api/history_service_pb";
import { openSessionCache } from "./cache";
import {
  confirmedCommandIds,
  type Payload,
  type PayloadExtent,
  type SessionHistoryState,
  type SessionHistorySync,
} from "../history/sync_context";
import { HistoryWindow, NO_WINDOW, opening, type HistoryReads } from "./window";

interface SessionState {
  window: HistoryWindow | null;
  error: string | null;
}

/** A Session's window, once History has the Session and the window has opened. */
class HistoryReader extends Listeners {
  readonly #sessionId: string;
  readonly #reads: HistoryReads;
  #state: SessionState = { window: null, error: null };
  #opening = new AbortController();
  #retry: number | undefined;
  // The delay before the last retry of a failed read, null once one succeeds.
  #delay: IBackoff<unknown> | null = null;
  // Until History has the Session, its summary watch says when to look again.
  #stopWatch: (() => void) | null = null;
  #reading = false;
  // Whether a summary changed while a read was out, which the read may predate.
  #stale = false;
  #suspended = false;
  #closed = false;

  constructor(sessionId: string, reads: HistoryReads) {
    super();
    this.#sessionId = sessionId;
    this.#reads = reads;
    void this.#open();
  }

  getState = (): SessionState => this.#state;

  suspend(): void {
    this.#suspended = true;
    this.#state.window?.suspend();
    this.#stopOpening();
  }

  resume(): void {
    this.#suspended = false;
    if (this.#state.window !== null) this.#state.window.resume(true);
    else void this.#open();
  }

  close(): void {
    this.#closed = true;
    this.#stopOpening();
    this.#state.window?.close();
  }

  #stopOpening(): void {
    this.#opening.abort();
    this.#opening = new AbortController();
    window.clearTimeout(this.#retry);
    this.#stopWatch?.();
    this.#stopWatch = null;
  }

  async #open(): Promise<void> {
    if (this.#reading) {
      this.#stale = true;
      return;
    }
    this.#reading = true;
    this.#stale = false;
    const signal = this.#opening.signal;
    try {
      const { listing, cacheAccount } = await this.#reads.listSessionTurns(this.#sessionId, signal);
      if (signal.aborted || this.#closed) return;
      // A Session without Events is no Session yet, whatever its runner reports.
      if (listing.throughCursor === 0n) return this.#awaitSession();
      const cache = await openSessionCache(cacheAccount, this.#sessionId);
      const saved = (await cache?.read()) ?? null;
      if (signal.aborted || this.#closed) return;
      this.#stopWatch?.();
      this.#stopWatch = null;
      window.clearTimeout(this.#retry);
      this.#delay = null;
      this.#set({
        window: new HistoryWindow(this.#sessionId, this.#reads, cache, opening(listing, saved)),
        error: null,
      });
    } catch (error) {
      if (signal.aborted || this.#closed) return;
      // The app can know the Session before History records the Session.
      if (error instanceof ConnectError && error.code === Code.NotFound) return this.#awaitSession();
      this.#set({ ...this.#state, error: displayableError(error) });
      this.#delay = this.#delay?.next(undefined) ?? RETRY_BACKOFF.next();
      this.#retry = window.setTimeout(() => void this.#open(), this.#delay.duration);
    } finally {
      this.#reading = false;
      if (this.#stale && this.#stopWatch !== null && !this.#suspended && !this.#closed) void this.#open();
    }
  }

  #awaitSession(): void {
    if (this.#stopWatch !== null) return;
    // Every connection opens with the Session's summary, if History has it, and caught_up; either
    // closes the race with the read that found no Session. The fields are the ones that change when
    // History records the Session or folds Events.
    this.#stopWatch = followSessionSummaries(
      { selected: { sessionIds: [this.#sessionId], fieldMask: { paths: ["projection_epoch", "folded_through"] } } },
      {
        onFrame: (frame) => {
          switch (frame.observation.case) {
            case "upsert":
            case "removed":
            case "caughtUp":
              if (!this.#suspended && !this.#closed) void this.#open();
              return;
            case "reconnectRequired":
              return;
            default:
              throw new Error(`History sent a ${frame.observation.case} frame on a selected summary watch.`);
          }
        },
        onConnection: () => undefined,
      }
    );
  }

  #set(state: SessionState): void {
    this.#state = state;
    this.notify();
  }
}

const NO_SESSION: SessionState = { window: null, error: null };

const noSubscription = (): (() => void) => () => undefined;

const HistoryContext = createContext<HistoryReader | null>(null);

function useSession(): SessionState {
  const sessionItem = useContext(HistoryContext);
  return useSyncExternalStore(sessionItem?.subscribe ?? noSubscription, sessionItem?.getState ?? (() => NO_SESSION));
}

function useWindow(): HistoryWindow {
  const { window: shown } = useSession();
  if (shown === null) throw new Error("session rows are read inside a HistoryProvider, once its window is open");
  return shown;
}

// How many Sessions a reader can leave and come back to without their windows being read again.
const RETAINED_SESSIONS = 8;

/** The Sessions a reader has left, least recently left first, each suspended. */
class RetainedSessions {
  readonly #left = new Map<string, HistoryReader>();

  constructor(private readonly reads: HistoryReads) {}

  /** The Session's retained session, resumed, or else a new one. */
  open(sessionId: string): HistoryReader {
    const retained = this.#left.get(sessionId);
    if (retained === undefined) return new HistoryReader(sessionId, this.reads);
    this.#left.delete(sessionId);
    retained.resume();
    return retained;
  }

  leave(sessionId: string, session: HistoryReader): void {
    session.suspend();
    this.#left.get(sessionId)?.close();
    this.#left.delete(sessionId);
    this.#left.set(sessionId, session);
    for (const [evicted, forgotten] of this.#left) {
      if (this.#left.size <= RETAINED_SESSIONS) break;
      forgotten.close();
      this.#left.delete(evicted);
    }
  }
}

/** A Session sync over `reads`, with a cache of left Sessions' windows of its own, so instances (a
 * test's, say) share none. */
export function createSessionHistorySync(reads: HistoryReads = historyReads): SessionHistorySync {
  const retained = new RetainedSessions(reads);

  function HistoryProvider({ sessionId, children }: { sessionId: string; children: ReactNode }): JSX.Element {
    const [session, setSession] = useState<HistoryReader | null>(null);
    useEffect(() => {
      const next = retained.open(sessionId);
      setSession(next);
      return () => retained.leave(sessionId, next);
    }, [sessionId]);
    return <HistoryContext.Provider value={session}>{children}</HistoryContext.Provider>;
  }

  return { HistoryProvider, useHistory, useCommandRows, usePayload };
}

function useHistory(): SessionHistoryState {
  const sessionItem = useContext(HistoryContext);
  const { window: shown, error } = useSession();
  const state = useSyncExternalStore(shown?.subscribe ?? noSubscription, shown?.getState ?? (() => NO_WINDOW));
  const confirmedIds = useMemo(() => confirmedCommandIds(state.held), [state.held]);
  return {
    window:
      sessionItem === null || shown === null
        ? null
        : {
            position: shown.position,
            leftAt: shown.leftAt,
            previous: shown.hasPrevious
              ? {
                  rows: shown.previousRows,
                  toggle: shown.togglePrevious,
                  loadNewer: shown.loadNewer,
                  newerSince: shown.newerSince,
                }
              : undefined,
            rows: state.rows as SessionViewEntity[],
            confirmedIds,
            caughtUp: state.caughtUp,
            olderAvailable: state.olderAvailable,
            loadingOlderSince: state.loadingOlderSince,
            loadOlder: shown.loadOlder,
            connection: state.connection,
            error: state.error,
            retry: shown.retry,
          },
    error,
  };
}

function useCommandRows(commandIds: readonly string[]): SessionViewEntity[] {
  const shown = useWindow();
  const { held } = useSyncExternalStore(shown.subscribe, shown.getState);
  const key = [...new Set(commandIds)].sort().join("\u0000");
  useEffect(() => {
    if (key) shown.selectCommands(key.split("\u0000"));
  }, [key, shown]);
  const selected = new Set(commandIds);
  return held.filter((row) => row.entity.case === "command" && selected.has(row.entityId));
}

function usePayload(reference: SessionViewPayloadReference, extent: PayloadExtent): Payload {
  const shown = useWindow();
  useSyncExternalStore(shown.subscribe, shown.getState);
  useEffect(() => {
    if (extent === "whole") shown.want(reference);
  }, [extent, reference, shown]);
  return { ...shown.payload(reference), retry: () => shown.retryBody(reference) };
}

export const sessionHistorySync: SessionHistorySync = createSessionHistorySync();
