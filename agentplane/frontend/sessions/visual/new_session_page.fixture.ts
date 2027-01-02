import { Harness } from "../../../proto/session_pb";
import { AppService } from "../../../app/api/app_service_pb";
import { environmentNamed } from "../../environments/testing/environment_inventory";
import { registerRoutes, rpcRoute } from "../../testing/fetch_mock";
import { mountApp } from "../../testing/visual_app";
import { modelFlags } from "../testing/model_routes";

const sampler = { harness: Harness.CENTRAL_SAMPLER, instructions: "Work under the Session workspace." };
function seedNewSessionPresets(): string {
  modelFlags.set("centralSamplerEnabled");
  const environment = environmentNamed("ready-environment")!;
  environment.configuration!.preset = "test-ready-preset";
  environment.identityUid = "identity-referenced-identity";
  registerRoutes(
    rpcRoute(AppService.method.listEnvironmentPresets, () => ({
      presets: [{ name: "test-ready-preset", sessionPreset: "test-codex" }],
      sessionPresets: {
        "test-existing": {
          ...sampler,
          title: "Sampler with existing Identity",
          identity: { case: "existingIdentity", value: "referenced-identity" },
        },
        "test-new": {
          ...sampler,
          title: "Sampler with new Identity",
          identity: { case: "newIdentity", value: { policySets: ["pypi"] } },
        },
        "test-codex": {
          title: "Codex with an Environment",
          harness: Harness.CODEX,
          cwd: "/state/workspaces/{session_id}",
        },
      },
    }))
  );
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
