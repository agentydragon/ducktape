import "@mantine/core/styles.css";

import { Routes } from "react-router";

import { environmentScreenRoutes, environmentScreens } from "../../environments/testing/environment_screens";
import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";
import { ageOutage } from "../../testing/outage";
import { environmentFlags } from "../testing/environment_routes";
import { asVmEnvironment, setRunningEnvironmentConditions } from "../testing/environment_states";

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
    resourcesControls: {
      mountRoute: typeof mountRoute;
      asVmEnvironment: typeof asVmEnvironment;
      setRunningEnvironmentConditions: typeof setRunningEnvironmentConditions;
      environmentFlags: typeof environmentFlags;
      ageOutage: typeof ageOutage;
    };
  }
}
window.resourcesControls = {
  mountRoute,
  asVmEnvironment,
  setRunningEnvironmentConditions,
  environmentFlags,
  ageOutage,
};
