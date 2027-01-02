import "@mantine/core/styles.css";

import { Route, Routes } from "react-router";

import { credentialRoutes } from "../../connections/testing/connection_fixtures";
import { addProvisioningEnvironment, environmentNamed } from "../../environments/testing/environment_inventory";
import { environmentFlags } from "../../environments/testing/environment_routes";
import { environmentScreens } from "../../environments/testing/environment_screens";
import { launchRoutes } from "../../environments/testing/launch_routes";
import { volumeRoutes } from "../../environments/testing/volume_routes";
import { SystemStatus } from "../../system/system";
import { systemFlags, systemRoutes } from "../../system/testing/system_routes";
import { addUnplacedSamplerSession, sessionFlags } from "../../testing/dispatcher_inventory_fixtures";
import { registerRoutes } from "../../testing/fetch_mock";
import { ageOutage } from "../../testing/outage";
import { mountPage } from "../../testing/page_frame";
import { Home } from "../home";
import { failedTurn } from "../testing/failed_turn";
import { DELETED_ENVIRONMENT_SESSION, IDLE_SESSION, SUSPENDED_SESSION } from "../testing/session_ids";
import { sessionScreen, SessionProviders, sessionScreenRoutes } from "../testing/session_screen";

registerRoutes(...sessionScreenRoutes, ...credentialRoutes, ...launchRoutes, ...volumeRoutes, ...systemRoutes);

function mountRoute(route: string): void {
  mountPage(
    route,
    <SessionProviders>
      <Routes>
        <Route path="/" element={<Home />} />
        <Route path="/system" element={<SystemStatus />} />
        {environmentScreens}
        {sessionScreen}
      </Routes>
    </SessionProviders>,
    { fullBleed: route.startsWith("/sessions/") }
  );
}

/** Drops the Environment watches, so the inventory that names a deleted Environment is out of date. */
function dropEnvironmentWatches(): void {
  environmentFlags.set("watchStale");
  sessionFlags.set("deletedEnvironmentUnresolved");
  ageOutage(90_000);
}

function wait(stream: "sessions" | "environments" | "health"): void {
  if (stream === "sessions") sessionFlags.set("sessionsWaiting");
  else if (stream === "environments") environmentFlags.set("inventoryWaiting");
  else systemFlags.set("healthChecksWaiting");
}

function recordSamplerEnvironmentUse(): void {
  addUnplacedSamplerSession(environmentNamed("ready-environment")!.uid);
}

declare global {
  interface Window {
    inventory: {
      failedTurn: typeof failedTurn;
      addProvisioningEnvironment: typeof addProvisioningEnvironment;
      addUnplacedSamplerSession: typeof addUnplacedSamplerSession;
      recordSamplerEnvironmentUse: typeof recordSamplerEnvironmentUse;
      IDLE_SESSION: typeof IDLE_SESSION;
      DELETED_ENVIRONMENT_SESSION: typeof DELETED_ENVIRONMENT_SESSION;
      SUSPENDED_SESSION: typeof SUSPENDED_SESSION;
      mountRoute: typeof mountRoute;
      sessionFlags: typeof sessionFlags;
      environmentFlags: typeof environmentFlags;
      dropEnvironmentWatches: typeof dropEnvironmentWatches;
      wait: typeof wait;
      ageOutage: typeof ageOutage;
    };
  }
}
window.inventory = {
  failedTurn,
  addProvisioningEnvironment,
  addUnplacedSamplerSession,
  recordSamplerEnvironmentUse,
  IDLE_SESSION,
  DELETED_ENVIRONMENT_SESSION,
  SUSPENDED_SESSION,
  mountRoute,
  sessionFlags,
  environmentFlags,
  dropEnvironmentWatches,
  wait,
  ageOutage,
};
