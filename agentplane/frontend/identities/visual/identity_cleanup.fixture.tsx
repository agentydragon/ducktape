import "@mantine/core/styles.css";

import { Routes } from "react-router";

import { environmentScreenRoutes, environmentScreens } from "../../environments/testing/environment_screens";
import { identityScreens } from "../../identities/testing/identity_screens";
import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";
import { bindEnvironmentIdentity } from "../../environments/testing/environment_states";
import { addDispatcherSession } from "../../testing/dispatcher_inventory_fixtures";

registerRoutes(...environmentScreenRoutes);

function mountRoute(route: string): void {
  mountPage(
    route,
    <LiveProviders>
      <Routes>
        {environmentScreens}
        {identityScreens}
      </Routes>
    </LiveProviders>
  );
}

declare global {
  interface Window {
    cleanup: {
      mountRoute: typeof mountRoute;
      addDispatcherSession: typeof addDispatcherSession;
      bindEnvironmentIdentity: typeof bindEnvironmentIdentity;
    };
  }
}
window.cleanup = { mountRoute, addDispatcherSession, bindEnvironmentIdentity };
