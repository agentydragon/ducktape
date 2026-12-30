/**
 * The whole app over every mock service, for scenarios about its shell: the sidebar, the topbar and
 * navigation between screens. It reaches every screen, so a change to any of them reruns its suites;
 * mount one page with `page_frame.tsx` when the scenario needs no more.
 */
import "@mantine/core/styles.css";

import { actionRoutes } from "../actions/testing/action_routes";
import { mcpRoutes } from "../actions/testing/mcp_routes";
import { pushRoutes } from "../actions/testing/push_routes";
import { connectionRoutes, credentialRoutes } from "../connections/testing/connection_fixtures";
import { launchRoutes } from "../environments/testing/launch_routes";
import { volumeRoutes } from "../environments/testing/volume_routes";
import type { SessionHistorySync } from "../sessions/history/sync_context";
import { modelRoutes } from "../sessions/testing/model_routes";
import { sessionHistoryRoutes, sessionHistorySync } from "../sessions/testing/session_history_routes";
import { IDLE_SESSION } from "../sessions/testing/session_ids";
import App from "../shell/app";
import { systemRoutes } from "../system/testing/system_routes";
import { threadRoutes } from "../threads/testing/thread_routes";
import { commandRoutes } from "./dispatch_fixtures";
import { draftRoutes } from "./draft_fixtures";
import { registerRoutes } from "./fetch_mock";
import { liveRoutes } from "./live_page";
import { mount } from "./mount";

localStorage.clear();

registerRoutes(
  ...liveRoutes,
  ...actionRoutes,
  ...mcpRoutes,
  ...pushRoutes,
  ...connectionRoutes,
  ...credentialRoutes,
  ...launchRoutes,
  ...volumeRoutes,
  ...modelRoutes,
  ...sessionHistoryRoutes,
  ...systemRoutes,
  ...threadRoutes,
  ...commandRoutes,
  ...draftRoutes
);

export function mountApp(route: string, sync: SessionHistorySync = sessionHistorySync.sync): void {
  window.location.hash = route;
  mount(<App sessionHistorySync={sync} />);
}

export function mountIdleSession(): void {
  mountApp(`/sessions/${IDLE_SESSION}`);
}
