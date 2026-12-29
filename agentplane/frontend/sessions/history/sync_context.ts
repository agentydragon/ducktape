/**
 * What the Session view reads of a Session, whatever keeps it in sync: the Session's rows, the rows of
 * commands this client sent, and bodies by reference, each kept current. The app root provides the
 * implementation through `SessionHistorySyncContext`.
 */
import type { ReadingPosition } from "../../../../util/frontend/transcript/history_viewport";
import { createContext, useContext, type Context, type JSX, type ReactNode } from "react";

import type { StreamConnection } from "../../transport/stream_reader";
import type { SessionViewEntity, SessionViewPayloadReference } from "../../../history_service/api/history_service_pb";

/** Match confirmations across all retained history, even outside the displayed window. */
export function confirmedCommandIds(held: readonly SessionViewEntity[]): ReadonlySet<string> {
  return new Set(
    held.flatMap((row) => (row.entity.case === "confirmedInput" ? row.entity.value.originCommandIds : []))
  );
}

/** The rows a reader holds of a Session: its tail, and as far back as it has loaded. */
export interface HistoryWindow {
  position?: ReadingPosition;
  leftAt?: bigint;
  previous?: {
    rows: readonly SessionViewEntity[] | null;
    toggle: () => void;
    loadNewer: () => void;
    newerSince: number | null;
  };
  /** The Session's entities and pending commands, in no particular order. */
  rows: SessionViewEntity[];
  /** Includes confirmations fetched by command ID before the first displayed row. */
  confirmedIds: ReadonlySet<string>;
  /** Whether `rows` reach the Session as it was when the window opened, or when a reader came back to it. */
  caughtUp: boolean;
  /** Whether rows exist before the oldest held; `loadOlder` loads the next page of them. */
  olderAvailable: boolean;
  /** When that page began loading (epoch milliseconds), `null` while none is. `loadOlder` does nothing meanwhile,
   * nor once the window has stopped or its epoch is gone, so a view may call it whenever the reader nears the oldest
   * row. */
  loadingOlderSince: number | null;
  loadOlder: () => void;
  /** `reconnecting` while a failed read of the Session is being retried, and until one succeeds
   * `rows` may be out of date; `live` otherwise. */
  connection: StreamConnection;
  /** Why the window stopped following the Session. It follows on again by itself from where it
   * stopped, after a pause that grows with each failure in a row, and shows the error until it is
   * current again; `retry` tries at once. */
  error: string | null;
  retry: () => void;
}

export interface SessionHistoryState {
  /** Null until the Session's first window opens; from then on there is always one. */
  window: HistoryWindow | null;
  /** Why reaching the Session last failed. The implementation retries, keeping any window it has. */
  error: string | null;
}

export interface Payload {
  /** The longest prefix of the referenced revision that has arrived, itself an earlier revision;
   * null before any has. */
  body: string | null;
  /** Why the body stopped loading short of the whole revision; null while it loads and once it is
   * whole. It is read again by itself after a pause that grows with each failure in a row; `retry`
   * starts it again at once. */
  error: string | null;
  retry: () => void;
}

/** How much of a body a view shows: `preview`, what the Session sent with its row, which a budget can
 * cut short; `whole`, all of it, read on demand where it was cut. */
export type PayloadExtent = "preview" | "whole";

export interface SessionHistorySync {
  /** Syncs `sessionId` while mounted. The hooks read the nearest enclosing `HistoryProvider`. */
  HistoryProvider: (props: { sessionId: string; children: ReactNode }) => JSX.Element;
  useHistory: () => SessionHistoryState;
  /** The command rows among `commandIds`, pending or settled, however old. */
  useCommandRows: (commandIds: readonly string[]) => SessionViewEntity[];
  usePayload: (reference: SessionViewPayloadReference, extent: PayloadExtent) => Payload;
}

export const SessionHistorySyncContext: Context<SessionHistorySync | null> = createContext<SessionHistorySync | null>(
  null
);

export function useSessionHistorySync(): SessionHistorySync {
  const sync = useContext(SessionHistorySyncContext);
  if (sync === null) throw new Error("session sync is read inside a SessionHistorySyncContext provider");
  return sync;
}
