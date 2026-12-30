/** Mock launch form choices: policy sets, defaults and presets. */
import { AppService } from "../../../app/api/app_service_pb";
import { Harness } from "../../../proto/session_pb";
import { TEST_CODER_POLICY_SETS } from "../../policy/testing/policies";
import { rpcRoute, type Route } from "../../testing/fetch_mock";

export const launchRoutes: Route[] = [
  rpcRoute(AppService.method.getEnvironmentForm, () => ({
    policySets: [...TEST_CODER_POLICY_SETS, "pypi", "github-public"],
    newEnvironmentDefaults: { wakeOnSend: false },
  })),
  rpcRoute(AppService.method.listEnvironmentPresets, () => ({
    presets: [
      {
        name: "test-coder",
        backend: {
          case: "kubernetesPod" as const,
          value: {
            resources: {
              requests: { cpu: "250m", memory: "1Gi", ephemeralStorage: "2Gi" },
              limits: { cpu: "2", memory: "8Gi" },
            },
          },
        },
        identity: { case: "newIdentity" as const, value: { policySets: [...TEST_CODER_POLICY_SETS] } },
        sessionPreset: "test-coder-session",
        workspace: { poolName: "builds", capacityBytes: 20n << 30n },
        harnessStore: { poolName: "builds", capacityBytes: 8_000_000_000n },
      },
    ],
    sessionPresets: {
      "test-coder-session": {
        title: "Test coder session",
        harness: Harness.CODEX,
        model: "harness-codex-model",
        cwd: "/state/workspaces/{session_id}",
        reasoningEffort: "medium",
        instructions: "Work on public repositories only.",
        setupScript: "",
      },
    },
  })),
];
