/**
 * A thread's rows and bodies, synchronized from Electric.
 *
 * A thread is one shape over its rows, and each payload field one shape over its bodies' chunks,
 * both opened from now with `log=changes_only`. The rows a reader holds — the tail, each page it
 * scrolls back to, the view state, the commands it is waiting on, the bodies in view — arrive as
 * subsets of those shapes, and every later change to them on the shapes' live logs. A window
 * therefore moves by loading more, never by opening another shape.
 *
 * A reader who leaves a thread keeps its window, suspended: the shapes' streams close, and the rows
 * and bodies stay with the position in each log they were read through. Coming back opens streams
 * at those positions, so only what changed meanwhile is read.
 *
 * A window also reads the bodies of every row it holds, not only the ones a reader has shown, so
 * scrolling back or opening a disclosure finds them there. Those reads go one batch at a time and
 * after any read a reader is waiting on.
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
import { fromJson } from "@bufbuild/protobuf";
import { displayableError, HttpError } from "../../transport/client";
import { ThreadCache } from "../thread_cache";
import { threadScope } from "../client";
import { backoff } from "../../transport/stream_reader";
import { followWatch } from "../../transport/watch_stream";
import { Listeners } from "../../transport/listeners";
import {
  ThreadCommandOutcome,
  WatchSessionSummariesResponseSchema,
  type ThreadPayloadReference,
  type ThreadEntity,
} from "../../../../history_service/api/history/history_service_pb";
import { type Payload, type ThreadState, type ThreadSync } from "../thread_sync";
import { NO_WINDOW, EpochWindow } from "./window";

interface SyncState {
  /** The window on screen. A replacement stays off screen until it has caught up. */
  window: EpochWindow | null;
  error: string | null;
}

/** A thread's scope, and the window over it: replaced whole when its epoch is gone. */
class ThreadEpochs extends Listeners {
  readonly #threadId: string;
  #next: EpochWindow | null = null;
  #resolving: AbortController | null = null;
  #stopScopeWatch: (() => void) | null = null;
  #scopeRetry: number | undefined;
  #scopeRetryAttempt = 0;
  #scopeReading = false;
  #scopeDirty = false;
  #closed = false;
  #suspended = false;
  #state: SyncState = { window: null, error: null };

  constructor(threadId: string) {
    super();
    this.#threadId = threadId;
    this.#watchScope();
  }

  getState = (): SyncState => this.#state;

  refresh = (): void => {
    // Subscribe before the first scope read. Every new connection starts with a changed frame,
    // which closes the race between the read and History's notification listener.
    if (!this.#suspended && !this.#closed) this.#watchScope();
  };

  /** Stops following the thread; its window stays, off the network, until `resume` or `close`. */
  suspend(): void {
    this.#suspended = true;
    this.#resolving?.abort();
    window.clearTimeout(this.#scopeRetry);
    this.#scopeRetry = undefined;
    this.#stopScopeWatch?.();
    this.#stopScopeWatch = null;
    this.#next?.close();
    this.#next = null;
    this.#state.window?.suspend();
  }

  resume(): void {
    this.#suspended = false;
    this.#watchScope();
  }

  close(): void {
    this.#closed = true;
    this.#resolving?.abort();
    window.clearTimeout(this.#scopeRetry);
    this.#scopeRetry = undefined;
    this.#stopScopeWatch?.();
    this.#stopScopeWatch = null;
    this.#next?.close();
    this.#state.window?.close();
  }

  #watchScope(): void {
    if (this.#stopScopeWatch !== null || this.#closed || this.#suspended) return;
    this.#stopScopeWatch = followWatch("/upstream/history/v1/session-summaries:watch", {
      onOpen: () => {},
      onFrame: (value) => {
        const frame = fromJson(WatchSessionSummariesResponseSchema, value);
        switch (frame.observation.case) {
          case "changed":
          case "reconnectRequired":
            this.#scopeChanged();
            break;
          case "sessionRecorded":
            throw new Error("History emitted a SessionRecorded frame without a recorded_after request.");
          case "snapshot":
          case "summary":
          case "removedSessionId":
            throw new Error("History emitted a selected summary frame without a selected request.");
          case undefined:
            throw new Error("History returned an empty Session summary watch frame.");
        }
      },
      onConnection: (connection) => {
        if (connection.phase === "reconnecting" && connection.lastError) {
          this.#set({ ...this.#state, error: connection.lastError });
        }
      },
    });
  }

  #scopeChanged(): void {
    if (this.#closed || this.#suspended) return;
    window.clearTimeout(this.#scopeRetry);
    this.#scopeRetry = undefined;
    if (this.#scopeReading) {
      this.#scopeDirty = true;
      return;
    }
    void this.#resolve();
  }

  async #resolve(): Promise<void> {
    if (this.#scopeReading) {
      this.#scopeDirty = true;
      return;
    }
    this.#scopeReading = true;
    this.#scopeDirty = false;
    const resolving = (this.#resolving = new AbortController());
    let scopeMissing = false;
    try {
      const scope = await threadScope(this.#threadId, resolving.signal);
      if (resolving.signal.aborted || this.#closed) return;
      // The app can know the Thread before History records the Session, and the first fold may
      // have no epoch yet. Keep the event watch open until the next projection change.
      if (!scope || (this.#state.window?.cacheAccount !== scope.cacheAccount && this.#state.window)) {
        this.#state.window?.close();
        this.#set({ window: null, error: null });
      }
      if (scope === null || scope.projectionEpoch === "") {
        scopeMissing = true;
        return;
      }
      // A valid scope is useful even while unrelated summaries are changing. Electric's epoch
      // fence handles a concurrent reset; its live log catches up any newer watermark.
      this.#scopeDirty = false;
      window.clearTimeout(this.#scopeRetry);
      this.#scopeRetry = undefined;
      this.#scopeRetryAttempt = 0;
      const suspended = this.#state.window?.suspended ? this.#state.window : null;
      this.#stopScopeWatch?.();
      this.#stopScopeWatch = null;
      if (suspended?.resumable && suspended.epoch === scope.projectionEpoch) {
        suspended.resume(scope.throughCursor);
        return this.#set({ window: suspended, error: null });
      }
      this.#next?.close();
      const cache = await ThreadCache.open(scope.cacheAccount, this.#threadId, scope.projectionEpoch);
      const saved = await cache?.readWindow();
      if (resolving.signal.aborted || this.#closed) return;
      let next: EpochWindow;
      try {
        next = new EpochWindow(this.#threadId, scope, this.refresh, cache, scope.cacheAccount, saved ?? null);
      } catch (error) {
        if (!saved) throw error;
        next = new EpochWindow(this.#threadId, scope, this.refresh, cache, scope.cacheAccount, null);
      }
      // The first window shows its own catch-up; a replacement takes over once it has caught up,
      // or has an error to show.
      if (this.#state.window === null) return this.#set({ window: next, error: null });
      this.#next = next;
      const unsubscribe = next.subscribe(() => {
        const state = next.getState();
        if (this.#next !== next || (!state.caughtUp && state.error === null)) return;
        unsubscribe();
        this.#next = null;
        this.#state.window?.close();
        this.#set({ window: next, error: null });
      });
      this.#set({ ...this.#state, error: null });
    } catch (error) {
      if (resolving.signal.aborted || this.#closed) return;
      if (error instanceof HttpError && [401, 403].includes(error.status)) {
        this.#state.window?.close();
        this.#set({ window: null, error: displayableError(error) });
      } else this.#set({ ...this.#state, error: displayableError(error) });
      // A watch reconnect replays its initial changed frame and retries this failed scope read.
      this.#scopeRetry = window.setTimeout(() => {
        this.#scopeRetry = undefined;
        void this.#resolve();
      }, backoff(this.#scopeRetryAttempt++));
    } finally {
      this.#scopeReading = false;
      if (scopeMissing && this.#scopeDirty && !this.#closed && !this.#suspended) {
        this.#scopeDirty = false;
        this.#scopeChanged();
      }
    }
  }

  #set(state: SyncState): void {
    this.#state = state;
    this.notify();
  }
}

const NO_SYNC: SyncState = { window: null, error: null };

const noSubscription = (): (() => void) => () => undefined;

const ThreadContext = createContext<ThreadEpochs | null>(null);

function useEpochs(): SyncState {
  const thread = useContext(ThreadContext);
  return useSyncExternalStore(thread?.subscribe ?? noSubscription, thread?.getState ?? (() => NO_SYNC));
}

function useWindow(): EpochWindow {
  const { window: shown } = useEpochs();
  if (shown === null) throw new Error("thread rows are read inside a Thread, once its window is open");
  return shown;
}

/** Keep control commands at their admission cursor, including settled outcomes after reload. */
function threadRow(row: ThreadEntity): boolean {
  return row.entity.case !== "command" || row.entity.value.outcome !== ThreadCommandOutcome.UNSPECIFIED;
}

// How many threads a reader can leave and come back to without their windows being read again.
const RETAINED_THREADS = 8;

/** The threads a reader has left, least recently left first, each suspended. */
class RetainedThreads {
  readonly #left = new Map<string, ThreadEpochs>();

  /** The thread's retained window, resumed, or else a new one. */
  open(threadId: string): ThreadEpochs {
    const retained = this.#left.get(threadId);
    if (retained === undefined) return new ThreadEpochs(threadId);
    this.#left.delete(threadId);
    retained.resume();
    return retained;
  }

  leave(threadId: string, epochs: ThreadEpochs): void {
    epochs.suspend();
    this.#left.get(threadId)?.close();
    this.#left.delete(threadId);
    this.#left.set(threadId, epochs);
    for (const [evicted, forgotten] of this.#left) {
      if (this.#left.size <= RETAINED_THREADS) break;
      forgotten.close();
      this.#left.delete(evicted);
    }
  }
}

/** A thread sync with a cache of left threads' windows of its own, so instances (a test's, say) share none. */
export function createThreadSync(): ThreadSync {
  const retained = new RetainedThreads();

  function Thread({ threadId, children }: { threadId: string; children: ReactNode }): JSX.Element {
    const [thread, setThread] = useState<ThreadEpochs | null>(null);
    useEffect(() => {
      const next = retained.open(threadId);
      setThread(next);
      return () => retained.leave(threadId, next);
    }, [threadId]);
    return <ThreadContext.Provider value={thread}>{children}</ThreadContext.Provider>;
  }

  return { Thread, useThread, useCommandRows, usePayload };
}

function useThread(): ThreadState {
  const thread = useContext(ThreadContext);
  const { window: shown, error } = useEpochs();
  const state = useSyncExternalStore(shown?.subscribe ?? noSubscription, shown?.getState ?? (() => NO_WINDOW));
  // Readers memoize on these rows; a new array on every render would redo their work over the whole thread.
  const rows = useMemo(() => (state.hasCaughtUp ? state.rows.filter(threadRow) : []), [state.hasCaughtUp, state.rows]);
  return {
    window:
      thread === null || shown === null
        ? null
        : {
            rows,
            caughtUp: state.caughtUp,
            olderAvailable: state.olderAvailable,
            loadingOlder: state.loadingOlder,
            loadOlder: shown.loadOlder,
            connection: state.connection,
            error: state.error,
            retry: shown.retry,
          },
    error,
  };
}

function useCommandRows(commandIds: readonly string[]): ThreadEntity[] {
  const shown = useWindow();
  const { rows } = useSyncExternalStore(shown.subscribe, shown.getState);
  const key = [...new Set(commandIds)].sort().join("\u0000");
  useEffect(() => {
    if (key) shown.selectCommands(key.split("\u0000"));
  }, [key, shown]);
  return useMemo(() => {
    const selected = new Set(key ? key.split("\u0000") : []);
    return rows.filter((row) => row.entity.case === "command" && selected.has(row.entityId));
  }, [rows, key]);
}

function usePayload(reference: ThreadPayloadReference): Payload {
  const shape = useWindow().bodies(reference.field);
  useSyncExternalStore(shape.subscribe, shape.getVersion);
  useEffect(() => {
    shape.want(reference);
  }, [reference, shape]);
  return { body: shape.body(reference), error: shape.failure(reference), retry: shape.retry };
}

export const threadSync: ThreadSync = createThreadSync();
