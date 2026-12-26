import { create, type MessageInitShape } from "@bufbuild/protobuf";

import { ListModelsResponseSchema, type ListModelsResponse } from "../../../api/app_service_pb";
import type { ModelOptionSchema } from "../../../../controlplane/environments/runtimeconfig/catalog_pb";
import { Harness } from "../../../../proto/session_pb";

/** Shared model metadata for UI tests that are not specifically testing effort availability. */
export const TEST_REASONING_EFFORTS: string[] = ["low", "medium", "high"];

type ModelOptionInit = MessageInitShape<typeof ModelOptionSchema>;

/** Build the API shape from each harness's offerings, including an empty (disabled) list. */
export function testModelCatalog(claude: ModelOptionInit[], codex: ModelOptionInit[]): ListModelsResponse {
  return create(ListModelsResponseSchema, {
    models: [...claude, ...codex],
    harnesses: [
      { harness: Harness.CLAUDE, models: claude.map((option) => option.model ?? "") },
      { harness: Harness.CODEX, models: codex.map((option) => option.model ?? "") },
    ],
  });
}
