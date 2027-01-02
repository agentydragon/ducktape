import "@mantine/core/styles.css";

import { Route, Routes } from "react-router";

import { environmentScreenRoutes, environmentScreens } from "../../environments/testing/environment_screens";
import { NewSessionPage } from "../../sessions/new_session_page";
import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";
import { modelFlags } from "../../sessions/testing/model_routes";
import { IDLE_SESSION } from "../../sessions/testing/session_ids";
import { addSuspendedEnvironments } from "../testing/environment_inventory";

registerRoutes(...environmentScreenRoutes);

function mountRoute(route: string): void {
  mountPage(
    route,
    <LiveProviders>
      <Routes>
        {environmentScreens}
        <Route path="/sessions/new" element={<NewSessionPage />} />
      </Routes>
    </LiveProviders>
  );
}

declare global {
  interface Window {
    launch: {
      mountRoute: typeof mountRoute;
      addSuspendedEnvironments: typeof addSuspendedEnvironments;
      IDLE_SESSION: typeof IDLE_SESSION;
      modelFlags: typeof modelFlags;
    };
  }
}
window.launch = { mountRoute, addSuspendedEnvironments, IDLE_SESSION, modelFlags };
