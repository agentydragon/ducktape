import { useEffect, useState } from "react";

import { canonicalDashboardReturnTarget } from "./routes";

export type StreamConnection = "connecting" | "connected" | "reconnecting" | "offline";

export interface StreamHealth {
  source?: string;
  status: "healthy" | "degraded" | "unavailable";
  detail: string;
  observed_at: string | null;
  freshness?: "current" | "stale" | "unknown";
  waiting?: boolean;
}

export interface EventStreamState<T> {
  view: T | null;
  connection: StreamConnection;
  error: string | null;
  health: StreamHealth | null;
  retainedObservedAt?: string | null;
  revision: number;
}

export function streamObservedAt<T>(stream: EventStreamState<T>): string | null {
  return stream.health?.observed_at ?? stream.retainedObservedAt ?? null;
}

// Keep the reading time with the retained view. Health belongs to the connection.
function clearHealth<T>(stream: EventStreamState<T>): EventStreamState<T> {
  return { ...stream, health: null, retainedObservedAt: stream.view === null ? null : streamObservedAt(stream) };
}

export function streamStatusLabel<T>(stream: EventStreamState<T>, source: string): string {
  const label = source.charAt(0).toUpperCase() + source.slice(1).toLowerCase();
  if (stream.connection === "offline")
    return stream.view === null ? "Browser offline" : "Browser offline · latest received view retained";
  if (stream.connection === "connecting") return `Connecting to ${source.toLowerCase()} updates`;
  if (stream.connection === "reconnecting") return `Reconnecting to ${source.toLowerCase()} updates`;
  if (stream.health?.waiting && stream.view === null) return `Waiting for the first ${source.toLowerCase()} snapshot`;
  if (stream.error) return `${label} updates interrupted`;
  if (stream.health?.status === "unavailable") return `${label} source unavailable`;
  if (stream.health?.status === "degraded") return `${label} source degraded`;
  if (stream.health?.freshness === "stale") return `${label} data stale`;
  if (stream.health?.freshness === "unknown") return `${label} freshness unknown`;
  if (stream.health?.status === "healthy" && stream.health.freshness === "current") return `${label} source healthy`;
  return `${label} transport connected · health pending`;
}

export function streamIsHealthyCurrent<T>(stream: EventStreamState<T>): boolean {
  return (
    stream.connection === "connected" &&
    stream.error === null &&
    stream.health?.status === "healthy" &&
    stream.health.freshness === "current"
  );
}

const RETURN_TO_KEY = "dashboard-return-to";
let sessionProbe: Promise<void> | null = null;
let loginRedirectStarted = false;

export function redirectToDashboardLogin(): void {
  if (loginRedirectStarted) return;
  loginRedirectStarted = true;
  try {
    const target = `${window.location.pathname}${window.location.search}`;
    window.sessionStorage.setItem(RETURN_TO_KEY, target);
  } catch {
    // Session storage may be unavailable in a restricted browser context.
  }
  window.location.assign("/auth/login");
}

export function restoreDashboardReturnTarget(): void {
  if (window.location.pathname !== "/") return;
  try {
    const target = window.sessionStorage.getItem(RETURN_TO_KEY);
    if (target) {
      window.sessionStorage.removeItem(RETURN_TO_KEY);
      const restored = canonicalDashboardReturnTarget(target, window.location.origin);
      if (restored) {
        window.history.replaceState(null, "", restored);
      }
    }
  } catch {
    // A failed restore leaves the normal overview route available.
  }
}

export function probeDashboardSession(): Promise<void> {
  if (sessionProbe) return sessionProbe;
  sessionProbe = Promise.resolve()
    .then(() =>
      fetch("/api/session", {
        cache: "no-store",
        credentials: "same-origin",
      })
    )
    .then((response) => {
      if (response.status === 401) redirectToDashboardLogin();
    })
    .catch(() => undefined)
    .finally(() => {
      sessionProbe = null;
    });
  return sessionProbe;
}

function healthPayload(raw: string): StreamHealth {
  const value: unknown = JSON.parse(raw);
  if (
    typeof value !== "object" ||
    value === null ||
    !("status" in value) ||
    !("detail" in value) ||
    !("observed_at" in value)
  ) {
    throw new Error("Health update has an invalid shape");
  }
  const health = value as StreamHealth;
  if (typeof health.detail !== "string" || (health.observed_at !== null && typeof health.observed_at !== "string")) {
    throw new Error("Health update has invalid detail fields");
  }
  if (!(["healthy", "degraded", "unavailable"] as const).includes(health.status)) {
    throw new Error("Health update has an unknown status");
  }
  return health;
}

export function useEventStream<T>(url: string): EventStreamState<T> {
  const [state, setState] = useState<EventStreamState<T>>({
    view: null,
    connection: "connecting",
    error: null,
    health: null,
    revision: 0,
  });

  useEffect(() => {
    let active = true;
    let source: EventSource | null = null;
    let retry: ReturnType<typeof setTimeout> | undefined;

    const connect = () => {
      if (!active) return;
      if (retry !== undefined) {
        globalThis.clearTimeout(retry);
        retry = undefined;
      }
      setState((current) => ({
        ...clearHealth(current),
        connection: navigator.onLine ? "connecting" : "offline",
        error: null,
      }));
      source?.close();
      const events = new EventSource(url);
      source = events;
      events.onopen = () => {
        if (active && source === events) setState((current) => ({ ...current, connection: "connected", error: null }));
      };
      events.addEventListener("view", (event) => {
        if (!active || source !== events) return;
        try {
          const view = JSON.parse((event as MessageEvent<string>).data) as T;
          setState((current) => ({
            ...current,
            view,
            retainedObservedAt: null,
            connection: "connected",
            error: null,
            revision: current.revision + 1,
          }));
        } catch {
          setState((current) => ({ ...current, error: "A live update could not be read." }));
        }
      });
      events.addEventListener("health", (event) => {
        if (!active || source !== events) return;
        try {
          const health = healthPayload((event as MessageEvent<string>).data);
          setState((current) => ({ ...current, health }));
        } catch {
          setState((current) => ({ ...current, error: "A source health update could not be read." }));
        }
      });
      events.onerror = () => {
        if (!active || source !== events) return;
        const online = navigator.onLine;
        setState((current) => ({
          ...clearHealth(current),
          connection: online ? "reconnecting" : "offline",
          error: online ? "Live updates are interrupted; the browser is retrying." : "Browser is offline.",
        }));
        if (events.readyState === EventSource.CLOSED) {
          void probeDashboardSession();
          if (retry === undefined) retry = globalThis.setTimeout(connect, 5_000);
        }
      };
    };

    const onOffline = () => {
      setState((current) => ({ ...clearHealth(current), connection: "offline", error: "Browser is offline." }));
    };
    const onOnline = () => {
      connect();
    };

    globalThis.addEventListener("offline", onOffline);
    globalThis.addEventListener("online", onOnline);
    connect();
    return () => {
      active = false;
      globalThis.removeEventListener("offline", onOffline);
      globalThis.removeEventListener("online", onOnline);
      if (retry !== undefined) globalThis.clearTimeout(retry);
      source?.close();
    };
  }, [url]);

  return state;
}
