import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";

import { deferred } from "../../../util/frontend/testing/deferred";
import { Dashboard } from "../dashboard";
import { restoreDashboardReturnTarget, type StreamHealth } from "../event_stream";
import { fakeEventSource } from "../testing/event_source";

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

/**
 * Mounts the dashboard with event streams that wait for `sendUpdates` and stay open after it. A response
 * from `page.route` always ends, which `EventSource` reports as an interruption.
 */
function mountWithOpenStreams(path: string): void {
  window.EventSource = fakeEventSource((source) => {
    connections.push(source.url);
    void updates.promise.then((updates) => {
      if (source.readyState === EventSource.CLOSED) return;
      source.open();
      const { view, health } = updates[source.url];
      source.send("view", view);
      source.send("health", health);
    });
  });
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
