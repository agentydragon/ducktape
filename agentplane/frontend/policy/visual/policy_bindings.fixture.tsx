import "@mantine/core/styles.css";

import { Routes } from "react-router";

import { environmentScreenRoutes, environmentScreens } from "../../environments/testing/environment_screens";
import { identityScreens } from "../../identities/testing/identity_screens";
import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";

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
    bindings: {
      mountRoute: typeof mountRoute;
    };
  }
}
window.bindings = { mountRoute };
