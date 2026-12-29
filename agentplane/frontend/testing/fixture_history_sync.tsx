/**
 * The visual harness's session sync: a scene's rows and bodies, each session held whole as a window
 * that has caught up holds it, or in the sync state the scene names.
 */
import { createContext, type JSX, type ReactNode, useContext, useSyncExternalStore } from "react";

import type { SessionViewEntity, SessionViewPayloadReference } from "../../history_service/api/history_service_pb";
import {
  confirmedCommandIds,
  type Payload,
  type SessionHistoryState,
  type SessionHistorySync,
} from "../sessions/history/sync_context";
import { Listeners } from "../transport/listeners";
import type { StreamConnection } from "../transport/stream_reader";

/** How a scene's sessions stand with History, whatever their rows. */
export type FixtureSyncState =
  /** Every row, followed live. */
  | "live"
  /** No row yet: a window opening without saved Events shows none until it has caught up. */
  | "catchingUp"
  /** Every saved row, while the window that read them from the cache catches up. */
  | "savedCatchingUp"
  /** Every row, while the stream that follows them is retried after `lastError`. */
  | "reconnecting"
  /** No window: opening the session fails with `lastError` and is retried. */
  | "unavailable"
  /** No window yet: the session's first one has not opened. */
  | "waiting";

export const FIXTURE_SYNC_ERROR = "session stream is temporarily unavailable";

export interface FixtureSessions {
  rows(sessionId: string): SessionViewEntity[];
  /** The body a reference names, as far as its revision reaches; null if it has none yet. */
  body(reference: SessionViewPayloadReference): string | null;
  state(): FixtureSyncState;
}

/** A session sync over `sessions`; `changed` tells the sessions' readers to read them again. */
export function fixtureSessionHistorySync(sessions: FixtureSessions): {
  sync: SessionHistorySync;
  changed: () => void;
} {
  const changes = new Listeners();
  let version = 0;
  let shownState = sessions.state();
  // One object per state, as a window keeps its connection until it changes: the stream status
  // registry re-reports a connection whenever its identity changes.
  let connection = connectionFor(shownState, Date.now());
  const HistoryContext = createContext<string | null>(null);

  function useSessionId(): string {
    useSyncExternalStore(changes.subscribe, () => version);
    const sessionId = useContext(HistoryContext);
    if (sessionId === null) throw new Error("history rows require a HistoryProvider");
    return sessionId;
  }

  function HistoryProvider({ sessionId, children }: { sessionId: string; children: ReactNode }): JSX.Element {
    return <HistoryContext.Provider value={sessionId}>{children}</HistoryContext.Provider>;
  }

  function useHistory(): SessionHistoryState {
    const sessionId = useSessionId();
    if (shownState === "unavailable") return { window: null, error: FIXTURE_SYNC_ERROR };
    if (shownState === "waiting") return { window: null, error: null };
    const rows = shownState === "catchingUp" ? [] : sessions.rows(sessionId);
    return {
      window: {
        rows,
        confirmedIds: confirmedCommandIds(rows),
        caughtUp: shownState !== "catchingUp" && shownState !== "savedCatchingUp",
        olderAvailable: false,
        loadingOlderSince: null,
        loadOlder: () => undefined,
        connection,
        error: null,
        retry: () => undefined,
      },
      error: null,
    };
  }

  function useCommandRows(commandIds: readonly string[]): SessionViewEntity[] {
    const selected = new Set(commandIds);
    return sessions.rows(useSessionId()).filter((row) => row.entity.case === "command" && selected.has(row.entityId));
  }

  function usePayload(reference: SessionViewPayloadReference): Payload {
    useSessionId();
    return { body: sessions.body(reference), error: null, retry: () => undefined };
  }

  return {
    sync: { HistoryProvider, useHistory, useCommandRows, usePayload },
    changed: () => {
      const state = sessions.state();
      if (state !== shownState) {
        // A reconnecting stream counts its outage from when the scene's sync last left `live`.
        connection = connectionFor(state, shownState === "live" ? Date.now() : connection.since);
        shownState = state;
      }
      version++;
      changes.notify();
    },
  };
}

function connectionFor(state: FixtureSyncState, since: number): StreamConnection {
  if (state === "reconnecting") return { phase: "reconnecting", since, attempt: 1, lastError: FIXTURE_SYNC_ERROR };
  // A window stands as connecting until it catches up.
  return state === "catchingUp" || state === "savedCatchingUp"
    ? { phase: "connecting", since }
    : { phase: "live", since };
}
