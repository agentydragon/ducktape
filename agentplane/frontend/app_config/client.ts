import { create } from "@bufbuild/protobuf";

import { appServiceClient } from "../transport/app_service_client";
import {
  type GetEnvironmentFormResponse,
  type ListModelsResponse,
  type ListEnvironmentPresetsResponse,
} from "../../app/api/app_service_pb";
import {
  FrontendConfigSchema,
  NewEnvironmentDefaultsSchema,
  type FrontendConfig,
  type NewEnvironmentDefaults,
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

/** Every preset's `sessionPreset` is a key of `sessionPresets`. */
export async function listEnvironmentPresets(): Promise<ListEnvironmentPresetsResponse> {
  const response = await appServiceClient.listEnvironmentPresets({});
  for (const preset of response.presets) {
    const thread = response.sessionPresets[preset.sessionPreset];
    if (thread === undefined) throw new Error(`Environment preset ${preset.name} names an unknown SessionPreset.`);
    knownHarness(thread.harness);
  }
  return response;
}

export async function getFrontendConfig(): Promise<FrontendConfig> {
  const response = await appServiceClient.getFrontendConfig({});
  return response.frontendConfig ?? create(FrontendConfigSchema);
}

/** Settings without new_environment_defaults leave every starting value at its default. */
export async function getEnvironmentForm(): Promise<
  GetEnvironmentFormResponse & { newEnvironmentDefaults: NewEnvironmentDefaults }
> {
  const response = await appServiceClient.getEnvironmentForm({});
  return {
    ...response,
    newEnvironmentDefaults: response.newEnvironmentDefaults ?? create(NewEnvironmentDefaultsSchema),
  };
}
