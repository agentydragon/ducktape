/** The Environment screens under their app routes, for suites that mount them without the app shell. */
import type { JSX } from "react";
import { Route, useNavigate } from "react-router";

import { credentialRoutes } from "../../connections/testing/connection_fixtures";
import { environmentPath } from "../../references/paths";
import { modelRoutes } from "../../sessions/testing/model_routes";
import type { Route as MockRoute } from "../../testing/fetch_mock";
import { liveRoutes } from "../../testing/live_page";
import { EnvironmentRoute } from "../environment_page";
import { EnvironmentList } from "../list";
import { launchRoutes } from "./launch_routes";
import { volumeRoutes } from "./volume_routes";

export const environmentScreenRoutes: MockRoute[] = [
  ...liveRoutes,
  ...credentialRoutes,
  ...launchRoutes,
  ...modelRoutes,
  ...volumeRoutes,
];

function ListScreen(): JSX.Element {
  const navigate = useNavigate();
  return <EnvironmentList onOpen={(name) => void navigate(environmentPath(name))} />;
}

/** Children of a suite's `<Routes>`. */
export const environmentScreens: JSX.Element = (
  <>
    <Route path="/environments" element={<ListScreen />} />
    <Route path="/environments/:name" element={<EnvironmentRoute />} />
  </>
);
