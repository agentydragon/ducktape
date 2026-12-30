/** Mock model catalog. */
import { create } from "@bufbuild/protobuf";
import { AppService, ListModelsResponseSchema } from "../../../app/api/app_service_pb";
import { Harness } from "../../../proto/session_pb";
import { rpcRoute, type Route } from "../../testing/fetch_mock";
import { SceneFlags } from "../../testing/scene_flags";
import { TEST_REASONING_EFFORTS } from "./model_catalog";

export const modelFlags: SceneFlags<"routeGroups" | "centralSamplerEnabled" | "claudePaused"> = new SceneFlags();

export const modelRoutes: Route[] = [
  rpcRoute(AppService.method.listModels, () =>
    create(ListModelsResponseSchema, {
      grouping: modelFlags.has("routeGroups")
        ? {
            groups: [
              { id: "sub", displayName: "Subscription", models: ["harness-claude-model", "harness-codex-model"] },
              { id: "api", displayName: "API", models: ["next-model"] },
            ],
          }
        : undefined,
      models: [
        {
          model: "harness-claude-model",
          displayName: "Harness Claude Model",
          reasoningEfforts: TEST_REASONING_EFFORTS,
        },
        { model: "next-model", displayName: "Next Model", reasoningEfforts: TEST_REASONING_EFFORTS },
        {
          model: "harness-codex-model",
          displayName: "Harness Codex Model",
          reasoningEfforts: TEST_REASONING_EFFORTS,
        },
      ],
      harnesses: [
        {
          harness: Harness.CLAUDE,
          models: modelFlags.has("claudePaused") ? [] : ["harness-claude-model", "next-model"],
        },
        { harness: Harness.CODEX, models: ["harness-codex-model"] },
        ...(modelFlags.has("centralSamplerEnabled")
          ? [{ harness: Harness.CENTRAL_SAMPLER, models: ["harness-codex-model"] }]
          : []),
      ],
    })
  ),
];
