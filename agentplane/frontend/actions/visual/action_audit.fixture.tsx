import "@mantine/core/styles.css";

import { Route, Routes, useParams } from "react-router";
import type { JSX } from "react";

import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders, liveRoutes } from "../../testing/live_page";
import { ageOutage } from "../../testing/outage";
import { mountPage } from "../../testing/page_frame";
import { ActionRequestDetail } from "../detail";
import { ActionHistory } from "../history";
import { ActionsPage } from "../page";
import { ActionRenderingContext } from "../rendering/dispatch";
import { appActionRendering } from "../rendering/index";
import { ActionRequestsProvider } from "../requests";
import { hiddenCodepoints } from "../testing/action_fixtures";
import { actionFlags, actionRoutes, showActionPreview } from "../testing/action_routes";

registerRoutes(...liveRoutes, ...actionRoutes);

function DetailScreen(): JSX.Element {
  return <ActionRequestDetail requestId={useParams().requestId!} />;
}

function mountActions(route: string): void {
  mountPage(
    route,
    <ActionRenderingContext.Provider value={appActionRendering}>
      <LiveProviders>
        <ActionRequestsProvider>
          <Routes>
            <Route path="/actions" element={<ActionsPage history={<ActionHistory />} />} />
            <Route path="/actions/:requestId" element={<DetailScreen />} />
          </Routes>
        </ActionRequestsProvider>
      </LiveProviders>
    </ActionRenderingContext.Provider>
  );
}

declare global {
  interface Window {
    audit: {
      mountActions: typeof mountActions;
      actionFlags: typeof actionFlags;
      ageOutage: typeof ageOutage;
      showActionPreview: typeof showActionPreview;
      hiddenCodepoints: typeof hiddenCodepoints;
    };
  }
}
window.audit = { mountActions, actionFlags, ageOutage, showActionPreview, hiddenCodepoints };
