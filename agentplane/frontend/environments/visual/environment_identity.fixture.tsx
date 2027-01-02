import "@mantine/core/styles.css";

import { Route, Routes } from "react-router";

import { environmentScreenRoutes, environmentScreens } from "../../environments/testing/environment_screens";
import { identityScreens } from "../../identities/testing/identity_screens";
import { Home } from "../../sessions/home";
import { NewSessionPage } from "../../sessions/new_session_page";
import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";
import { addIdentity } from "../../identities/testing/identities";
import { identityFlags } from "../../identities/testing/identity_routes";
import { ageOutage } from "../../testing/outage";
import { setEnvironmentIdentity } from "../client";
import { bindEnvironmentIdentity } from "../testing/environment_states";

registerRoutes(...environmentScreenRoutes);

function mountRoute(route: string): void {
  mountPage(
    route,
    <LiveProviders>
      <Routes>
        <Route path="/" element={<Home />} />
        {environmentScreens}
        <Route path="/sessions/new" element={<NewSessionPage />} />
        {identityScreens}
      </Routes>
    </LiveProviders>
  );
}

declare global {
  interface Window {
    identityControls: {
      mountRoute: typeof mountRoute;
      ageOutage: typeof ageOutage;
      identityFlags: typeof identityFlags;
      setEnvironmentIdentity: typeof setEnvironmentIdentity;
      bindEnvironmentIdentity: typeof bindEnvironmentIdentity;
      addIdentity: typeof addIdentity;
    };
  }
}
window.identityControls = {
  mountRoute,
  ageOutage,
  identityFlags,
  setEnvironmentIdentity,
  bindEnvironmentIdentity,
  addIdentity,
};
