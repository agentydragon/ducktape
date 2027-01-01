import "@mantine/core/styles.css";

import { Routes } from "react-router";

import { environmentScreenRoutes, environmentScreens } from "../../environments/testing/environment_screens";
import { identityScreens } from "../../identities/testing/identity_screens";
import { BINDINGS, POLICY_SETS } from "../testing/policies";
import { BindingsTable } from "../table";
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

function mountLongBinding(): void {
  const binding = BINDINGS[0]!;
  const identity = {
    ...binding.identity!,
    name: "test-build-artifact-publisher-for-repository-validation-and-package-signoffs",
    uid: "test-long-binding-uid",
  };
  mountPage(
    "/identities/test-binding-owner",
    <BindingsTable bindings={[{ ...binding, identity }]} policySets={POLICY_SETS} onRevoke={async () => {}} />
  );
}

declare global {
  interface Window {
    bindings: {
      mountRoute: typeof mountRoute;
      mountLongBinding: typeof mountLongBinding;
    };
  }
}
window.bindings = { mountRoute, mountLongBinding };
