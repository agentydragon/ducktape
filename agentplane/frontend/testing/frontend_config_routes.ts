/** Mock frontend configuration. */
import { AppService } from "../../app/api/app_service_pb";
import { rpcRoute, type Route } from "./fetch_mock";
import { SceneFlags } from "./scene_flags";

export const frontendConfigFlags: SceneFlags<"authoredThreads" | "runningThread"> = new SceneFlags();

export const frontendConfigRoutes: Route[] = [
  rpcRoute(AppService.method.getFrontendConfig, () => ({
    frontendConfig: {
      authoredThreads: frontendConfigFlags.has("authoredThreads"),
      traceSearch: {
        grafanaBaseUrl: "https://grafana.test.invalid",
        tempoDatasourceUid: "tempo-test",
        deploymentEnvironment: "agentplane-visual-test",
      },
      langfuseSearch: {
        baseUrl: "https://langfuse.test.invalid",
        projectId: "langfuse-visual-test",
        sessionMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id",
        environmentIdentityMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity",
        environmentIdentityUidMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid",
      },
    },
  })),
];
