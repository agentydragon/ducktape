import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";

import { deferred } from "../../../util/frontend/testing/deferred";
import { Dashboard } from "../dashboard";
import { restoreDashboardReturnTarget, type StreamHealth } from "../event_stream";

// The time the Python-built quotas were fetched.
Date.now = () => Date.parse("2026-10-15T00:00:00Z");

export interface Update {
  view: unknown;
  health: StreamHealth;
}
/** The update for each event stream, by path. */
export type Updates = Record<string, Update>;

const updates = deferred<Updates>();
const connections: string[] = [];

/**
 * An event stream that stays open after its update. A response from `page.route` always ends,
 * which `EventSource` reports as an interruption.
 */
class OpenEventSource extends EventTarget {
  static readonly CLOSED = 2;
  readyState = 0;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;

  constructor(url: string) {
    super();
    connections.push(url);
    void updates.promise.then((updates) => {
      if (this.readyState === OpenEventSource.CLOSED) return;
      this.readyState = 1;
      this.onopen?.();
      for (const [type, data] of Object.entries(updates[url])) {
        this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) }));
      }
    });
  }

  close(): void {
    this.readyState = OpenEventSource.CLOSED;
  }
}

/** Starts the dashboard as `main.tsx` does, at `path` if given. */
function mountDashboard(path?: string): void {
  if (path) history.replaceState(null, "", path);
  restoreDashboardReturnTarget();
  createRoot(document.getElementById("app")!).render(
    <BrowserRouter>
      <Dashboard />
    </BrowserRouter>
  );
}

/** Mounts the dashboard with event streams that wait for `sendUpdates`. */
function mountWithOpenStreams(path: string): void {
  window.EventSource = OpenEventSource as unknown as typeof EventSource;
  mountDashboard(path);
}

interface DashboardFixture {
  mountDashboard: typeof mountDashboard;
  mountWithOpenStreams: typeof mountWithOpenStreams;
  sendUpdates: (updates: Updates) => void;
  /** The URL of every event stream opened so far. */
  connections: () => string[];
}
declare global {
  interface Window {
    dashboard: DashboardFixture;
  }
}
window.dashboard = {
  mountDashboard,
  mountWithOpenStreams,
  sendUpdates: updates.resolve,
  connections: () => connections,
};
