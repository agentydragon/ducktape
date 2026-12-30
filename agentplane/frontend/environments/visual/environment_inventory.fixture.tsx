import "@mantine/core/styles.css";

import { Routes } from "react-router";

import { environmentScreenRoutes, environmentScreens } from "../../environments/testing/environment_screens";
import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";
import { ageOutage } from "../../testing/outage";
import { addSuspendedEnvironments } from "../testing/environment_inventory";
import { environmentFlags } from "../testing/environment_routes";

registerRoutes(...environmentScreenRoutes);

function mountRoute(route: string): void {
  mountPage(
    route,
    <LiveProviders>
      <Routes>{environmentScreens}</Routes>
    </LiveProviders>
  );
}

declare global {
  interface Window {
    environments: {
      mountRoute: typeof mountRoute;
      addSuspendedEnvironments: typeof addSuspendedEnvironments;
      environmentFlags: typeof environmentFlags;
      ageOutage: typeof ageOutage;
    };
  }
}
window.environments = { mountRoute, addSuspendedEnvironments, environmentFlags, ageOutage };
