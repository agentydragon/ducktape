import { create } from "@bufbuild/protobuf";

import { appServiceClient } from "../transport/app_service_client";
import {
  type GetSandboxFormResponse,
  type ListModelsResponse,
  type ListSandboxPresetsResponse,
} from "../../app/api/app_service_pb";
import {
  FrontendConfigSchema,
  NewSandboxDefaultsSchema,
  type FrontendConfig,
  type NewSandboxDefaults,
} from "../../app/public_config_pb";
import { Harness } from "../../proto/session_pb";

function knownHarness(harness: Harness): Harness {
  switch (harness) {
    case Harness.CLAUDE:
    case Harness.CODEX:
    case Harness.CENTRAL_SAMPLER:
      return harness;
    default:
      throw new Error(`App configuration returned an unknown harness (${harness}).`);
  }
}

export async function listModels(): Promise<ListModelsResponse> {
  const response = await appServiceClient.listModels({});
  for (const offer of response.harnesses) knownHarness(offer.harness);
  return response;
}

/** Every preset's `threadPreset` is a key of `threadPresets`. */
export async function listSandboxPresets(): Promise<ListSandboxPresetsResponse> {
  const response = await appServiceClient.listSandboxPresets({});
  for (const preset of response.presets) {
    const thread = response.threadPresets[preset.threadPreset];
    if (thread === undefined) throw new Error(`Environment preset ${preset.name} names an unknown ThreadPreset.`);
    knownHarness(thread.harness);
  }
  return response;
}

export async function getFrontendConfig(): Promise<FrontendConfig> {
  const response = await appServiceClient.getFrontendConfig({});
  return response.frontendConfig ?? create(FrontendConfigSchema);
}

/** Settings without new_sandbox_defaults leave every starting value at its default. */
export async function getSandboxForm(): Promise<GetSandboxFormResponse & { newSandboxDefaults: NewSandboxDefaults }> {
  const response = await appServiceClient.getSandboxForm({});
  return { ...response, newSandboxDefaults: response.newSandboxDefaults ?? create(NewSandboxDefaultsSchema) };
}
