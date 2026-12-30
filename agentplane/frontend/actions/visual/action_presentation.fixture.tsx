import "@mantine/core/styles.css";

import "../../shell/sidebar.css";

import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders, liveRoutes } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";
import { ActionRenderingContext } from "../rendering/dispatch";
import { appActionRendering } from "../rendering/index";
import { ActionRequestsProvider } from "../requests";
import { ActionsSidebarSection } from "../sidebar";
import { actionRoutes, showActionPreview } from "../testing/action_routes";

registerRoutes(...liveRoutes, ...actionRoutes);

/** The Actions section at the open sidebar's width: a desktop column, the whole screen on a phone. */
function mountSection(): void {
  mountPage(
    "/",
    <ActionRenderingContext.Provider value={appActionRendering}>
      <LiveProviders>
        <ActionRequestsProvider>
          <nav className="agentplane-sidebar agentplane-sidebar-open" style={{ width: 240 }}>
            <div className="agentplane-sidebar-body">
              <ActionsSidebarSection />
            </div>
          </nav>
        </ActionRequestsProvider>
      </LiveProviders>
    </ActionRenderingContext.Provider>
  );
}

declare global {
  interface Window {
    presentation: {
      mountSection: typeof mountSection;
      showActionPreview: typeof showActionPreview;
    };
  }
}
window.presentation = { mountSection, showActionPreview };
