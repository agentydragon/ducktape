import { addProvisioningEnvironment } from "../../environments/testing/environment_inventory";
import { environmentFlags } from "../../environments/testing/environment_routes";
import { notificationFlags } from "../../notifications/testing/notification_fixtures";
import { failedTurn } from "../../sessions/testing/failed_turn";
import { modelFlags } from "../../sessions/testing/model_routes";
import { systemFlags } from "../../system/testing/system_routes";
import { sessionFlags } from "../../testing/dispatcher_inventory_fixtures";
import { registerRoutes } from "../../testing/fetch_mock";
import { ageOutage } from "../../testing/outage";
import { centralSamplerOnEnvironment } from "../../testing/session_environment_fixtures";
import { longStandaloneReasoning, nameSession, streamingInterleaved } from "../../testing/session_scenes";
import { mountApp } from "../../testing/visual_app";

/** This page runs one build while the server holds another, as in a tab left open over a rollout. */
function serveNewBuild(): void {
  const meta = document.createElement("meta");
  meta.name = "agentplane-build";
  meta.content = "running-build";
  document.head.append(meta);
  registerRoutes([
    "GET",
    /^\/$/u,
    () =>
      new Response('<!doctype html><html><head><meta name="agentplane-build" content="served-build" /></head></html>', {
        headers: { "Content-Type": "text/html" },
      }),
  ]);
}

declare global {
  interface Window {
    navigationVisual: {
      mountApp: typeof mountApp;
      ageOutage: typeof ageOutage;
      serveNewBuild: typeof serveNewBuild;
      addProvisioningEnvironment: typeof addProvisioningEnvironment;
      centralSamplerOnEnvironment: typeof centralSamplerOnEnvironment;
      failedTurn: typeof failedTurn;
      longStandaloneReasoning: typeof longStandaloneReasoning;
      nameSession: typeof nameSession;
      streamingInterleaved: typeof streamingInterleaved;
      environmentFlags: typeof environmentFlags;
      modelFlags: typeof modelFlags;
      notificationFlags: typeof notificationFlags;
      sessionFlags: typeof sessionFlags;
      systemFlags: typeof systemFlags;
    };
  }
}
window.navigationVisual = {
  mountApp,
  ageOutage,
  serveNewBuild,
  addProvisioningEnvironment,
  centralSamplerOnEnvironment,
  failedTurn,
  longStandaloneReasoning,
  nameSession,
  streamingInterleaved,
  environmentFlags,
  modelFlags,
  notificationFlags,
  sessionFlags,
  systemFlags,
};
