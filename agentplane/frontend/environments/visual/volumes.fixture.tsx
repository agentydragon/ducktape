import "@mantine/core/styles.css";

import { Route, Routes } from "react-router";

import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { ageOutage } from "../../testing/outage";
import { mountPage } from "../../testing/page_frame";
import { environmentScreenRoutes, environmentScreens } from "../testing/environment_screens";
import { delayNextPoolRead, failNextPoolRead, finishDelayedPoolRead, volumeFlags } from "../testing/volume_routes";
import { VolumesPage } from "../volumes";

registerRoutes(...environmentScreenRoutes);

function mountRoute(route: string): void {
  mountPage(
    route,
    <LiveProviders>
      <Routes>
        <Route path="/volumes" element={<VolumesPage />} />
        {environmentScreens}
      </Routes>
    </LiveProviders>
  );
}

declare global {
  interface Window {
    volumes: {
      mountRoute: typeof mountRoute;
      volumeFlags: typeof volumeFlags;
      ageOutage: typeof ageOutage;
      delayNextPoolRead: typeof delayNextPoolRead;
      finishDelayedPoolRead: typeof finishDelayedPoolRead;
      failNextPoolRead: typeof failNextPoolRead;
    };
  }
}
window.volumes = { mountRoute, volumeFlags, ageOutage, delayNextPoolRead, finishDelayedPoolRead, failNextPoolRead };
