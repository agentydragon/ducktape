import "@mantine/core/styles.css";

import { Route, Routes } from "react-router";
import { Harness } from "../../../proto/session_pb";
import { AppService } from "../../../app/api/app_service_pb";
import { environmentNamed } from "../../environments/testing/environment_inventory";
import { registerRoutes, rpcRoute } from "../../testing/fetch_mock";
import { launchRoutes } from "../../environments/testing/launch_routes";
import { LiveProviders, liveRoutes } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";
import { NewSessionPage } from "../new_session_page";
import { modelFlags, modelRoutes } from "../testing/model_routes";

const presets = rpcRoute(AppService.method.listEnvironmentPresets, () => ({
  presets: [{ name: "test-ready-preset", sessionPreset: "test-codex" }],
  sessionPresets: {
    "test-existing": {
      harness: Harness.CENTRAL_SAMPLER,
      title: "Sampler with existing Identity",
      instructions: "Work under the Session workspace.",
      identity: { case: "existingIdentity" as const, value: "referenced-identity" },
    },
    "test-new": {
      harness: Harness.CENTRAL_SAMPLER,
      title: "Sampler with new Identity",
      instructions: "Work under the Session workspace.",
      identity: { case: "newIdentity" as const, value: { policySets: ["pypi"] } },
    },
    "test-sampler-with-setup": {
      harness: Harness.CENTRAL_SAMPLER,
      title: "Sampler with setup",
      cwd: "/state/workspaces/{session_id}",
      setupScript: "mkdir -p checkout",
    },
    "test-codex": {
      title: "Codex with an Environment",
      harness: Harness.CODEX,
      cwd: "/state/workspaces/{session_id}",
    },
  },
}));
registerRoutes(
  ...liveRoutes,
  ...modelRoutes,
  ...launchRoutes.filter((route) => Array.isArray(route) || route.path !== presets.path),
  presets
);

function mountApp(route: string): void {
  mountPage(
    route,
    <LiveProviders>
      <Routes>
        <Route path="/sessions/new" element={<NewSessionPage />} />
      </Routes>
    </LiveProviders>
  );
}

function seedNewSessionPresets(): string {
  modelFlags.set("centralSamplerEnabled");
  const environment = environmentNamed("ready-environment")!;
  environment.configuration!.preset = "test-ready-preset";
  environment.identityUid = "identity-referenced-identity";
  return environment.uid;
}
declare global {
  interface Window {
    newSessionPage: {
      seedNewSessionPresets: typeof seedNewSessionPresets;
      mountApp: typeof mountApp;
    };
  }
}
window.newSessionPage = { seedNewSessionPresets, mountApp };
