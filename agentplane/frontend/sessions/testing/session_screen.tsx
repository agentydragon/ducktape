/** The Session page under its app route, for suites that mount it without the app shell. */
import type { JSX, ReactNode } from "react";
import { Route, Routes, useParams } from "react-router";

import { DraftPresenceProvider } from "../../composer/draft_presence";
import { commandRoutes } from "../../testing/dispatch_fixtures";
import { draftRoutes } from "../../testing/draft_fixtures";
import type { Route as MockRoute } from "../../testing/fetch_mock";
import { LiveProviders, liveRoutes } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";
import { SessionHistorySyncContext, type SessionHistorySync } from "../history/sync_context";
import { SessionPage } from "../page";
import { modelRoutes } from "./model_routes";
import { sessionHistoryRoutes, sessionHistorySync } from "./session_history_routes";
import { IDLE_SESSION, RUNNING_SESSION, SUSPENDED_SESSION } from "./session_ids";

export const sessionScreenRoutes: MockRoute[] = [
  ...liveRoutes,
  ...commandRoutes,
  ...draftRoutes,
  ...modelRoutes,
  ...sessionHistoryRoutes,
];

function SessionScreen(): JSX.Element {
  const sessionId = useParams().sessionId!;
  return <SessionPage key={sessionId} sessionId={sessionId} settingsOpen={false} />;
}

/** The providers a Session page reads, beyond its route. */
export function SessionProviders({
  sync = sessionHistorySync.sync,
  children,
}: {
  sync?: SessionHistorySync;
  children: ReactNode;
}): JSX.Element {
  return (
    <SessionHistorySyncContext.Provider value={sync}>
      <LiveProviders>
        <DraftPresenceProvider>{children}</DraftPresenceProvider>
      </LiveProviders>
    </SessionHistorySyncContext.Provider>
  );
}

/** A child of a suite's `<Routes>`. */
export const sessionScreen: JSX.Element = <Route path="/sessions/:sessionId" element={<SessionScreen />} />;

/** Mounts the Session page at `route`. Every other route shows nothing. */
export function mountSessionScreen(route: string, sync?: SessionHistorySync): void {
  mountPage(
    route,
    <SessionProviders sync={sync}>
      <Routes>
        {sessionScreen}
        <Route path="*" element={null} />
      </Routes>
    </SessionProviders>,
    { fullBleed: true }
  );
}

export function mountSession(session: "idle" | "running" | "suspended"): void {
  mountSessionScreen(
    `/sessions/${{ running: RUNNING_SESSION, idle: IDLE_SESSION, suspended: SUSPENDED_SESSION }[session]}`
  );
}
