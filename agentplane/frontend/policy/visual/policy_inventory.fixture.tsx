import "@mantine/core/styles.css";

import { Route, Routes } from "react-router";

import { Connections } from "../../connections/management";
import { connectionRoutes } from "../../connections/testing/connection_fixtures";
import { environmentScreenRoutes, environmentScreens } from "../../environments/testing/environment_screens";
import { bindEnvironmentIdentity } from "../../environments/testing/environment_states";
import { identities, identityBindings } from "../../identities/testing/identities";
import { identityActionPolicies } from "../../identities/testing/identity_routes";
import { identityScreens } from "../../identities/testing/identity_screens";
import { NewSessionPage } from "../../sessions/new_session_page";
import { modelFlags } from "../../sessions/testing/model_routes";
import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { mountPage, mountSettingsTab } from "../../testing/page_frame";
import { POLICY_SETS } from "../testing/policies";
import { realisticPolicyGrants } from "../testing/realistic_policy_grants";

registerRoutes(...environmentScreenRoutes, ...connectionRoutes);

function addRealisticPolicyGrants(): void {
  const fixture = realisticPolicyGrants();
  POLICY_SETS.push(...fixture.sets);
  identities.push(fixture.identity);
  identityBindings.push(
    fixture.identityBinding,
    fixture.operatorBinding,
    fixture.environmentBinding,
    fixture.callerBinding
  );
  identityActionPolicies.set(fixture.identity.identity!.uid, fixture.actionPolicy);
}

function mountRoute(route: string): void {
  mountPage(
    route,
    <LiveProviders>
      <Routes>
        {environmentScreens}
        <Route path="/sessions/new" element={<NewSessionPage />} />
        {identityScreens}
      </Routes>
    </LiveProviders>
  );
}

function mountConnections(): void {
  mountSettingsTab(<Connections />);
}

declare global {
  interface Window {
    grants: {
      addRealisticPolicyGrants: typeof addRealisticPolicyGrants;
      mountRoute: typeof mountRoute;
      mountConnections: typeof mountConnections;
      modelFlags: typeof modelFlags;
      bindEnvironmentIdentity: typeof bindEnvironmentIdentity;
    };
  }
}
window.grants = { addRealisticPolicyGrants, mountRoute, mountConnections, bindEnvironmentIdentity, modelFlags };
