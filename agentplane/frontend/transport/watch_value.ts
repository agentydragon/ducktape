import { useEffect, useState } from "react";

import type { StreamConnection } from "./stream_reader";

export type ValueWatchHandlers<T> = {
  onOpen: () => void;
  onValue: (value: T) => void;
  onConnection: (connection: StreamConnection) => void;
};

export type ValueWatch<T> = {
  /** The current value, or null until this watch's first value arrives. */
  value: T | null;
  connection: StreamConnection;
};

/** Follow one watch that publishes one current value per frame. */
export function useWatchValue<T>(
  follow: ((handlers: ValueWatchHandlers<T>) => () => void) | null,
  clearOnReconnect = false,
  resetKey: string | null = null
): ValueWatch<T> {
  const [state, setState] = useState<{ key: string | null; value: T | null }>(() => ({ key: resetKey, value: null }));
  const [connection, setConnection] = useState<StreamConnection>(() => ({ phase: "connecting", since: Date.now() }));
  useEffect(() => {
    const key = resetKey;
    setState({ key, value: null });
    setConnection({ phase: "connecting", since: Date.now() });
    if (follow === null) return;
    let connected: StreamConnection = { phase: "connecting", since: Date.now() };
    const stop = follow({
      onOpen: () => {
        if (clearOnReconnect) setState({ key, value: null });
        // An opened response is not yet a current value: an outage, and its clock, run on until one arrives.
        setConnection((previous) => ({
          phase: "connecting",
          since: previous.phase === "live" ? Date.now() : previous.since,
        }));
      },
      onValue: (value) => {
        setState({ key, value });
        setConnection(connected);
      },
      onConnection: (next) => {
        if (clearOnReconnect && next.phase !== "live") setState({ key, value: null });
        connected = next;
        if (next.phase !== "live") setConnection(next);
      },
    });
    return stop;
  }, [clearOnReconnect, follow, resetKey]);
  return { value: state.key === resetKey ? state.value : null, connection };
}
