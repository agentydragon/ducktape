import { create, fromJsonString } from "@bufbuild/protobuf";

import { createAppServiceClient } from "../transport/app_service_client";
import {
  GetFrontendConfigResponseSchema,
  GetSandboxFormResponseSchema,
  ListModelsResponseSchema,
  ListSandboxPresetsResponseSchema,
  type GetSandboxFormResponse,
  type ListModelsResponse,
  type ListSandboxPresetsResponse,
} from "../../app_service_pb";
import {
  FrontendConfigSchema,
  NewSandboxDefaultsSchema,
  type FrontendConfig,
  type NewSandboxDefaults,
} from "../../public_config_pb";
import { Harness } from "../../../proto/session_pb";

// A tab may outlive several server releases. Keep validating known fields below.
const readOptions = { ignoreUnknownFields: true };

const APP_CONFIG_PATH = "/upstream/app-config/v1";
const appConfigClient = createAppServiceClient(APP_CONFIG_PATH);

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
  const response = fromJsonString(
    ListModelsResponseSchema,
    await appConfigClient.getText("/models?include_route_groups=true"),
    readOptions
  );
  for (const offer of response.harnesses) knownHarness(offer.harness);
  return response;
}

/** Every preset's `threadPreset` is a key of `threadPresets`. */
export async function listSandboxPresets(): Promise<ListSandboxPresetsResponse> {
  const response = fromJsonString(
    ListSandboxPresetsResponseSchema,
    await appConfigClient.getText("/presets"),
    readOptions
  );
  for (const preset of response.presets) {
    const thread = response.threadPresets[preset.threadPreset];
    if (thread === undefined) throw new Error(`Sandbox preset ${preset.name} names an unknown ThreadPreset.`);
    knownHarness(thread.harness);
  }
  return response;
}

export async function getFrontendConfig(): Promise<FrontendConfig> {
  const response = fromJsonString(
    GetFrontendConfigResponseSchema,
    await appConfigClient.getText("/frontend-config"),
    readOptions
  );
  return response.frontendConfig ?? create(FrontendConfigSchema);
}

/** Settings without new_sandbox_defaults leave every starting value at its default. */
export async function getSandboxForm(): Promise<GetSandboxFormResponse & { newSandboxDefaults: NewSandboxDefaults }> {
  const response = fromJsonString(
    GetSandboxFormResponseSchema,
    await appConfigClient.getText("/sandbox-form"),
    readOptions
  );
  return { ...response, newSandboxDefaults: response.newSandboxDefaults ?? create(NewSandboxDefaultsSchema) };
}
