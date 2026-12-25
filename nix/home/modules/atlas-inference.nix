# Shared OpenCode access to the Atlas-hosted models.
{ config, lib, ... }:
let
  cfg = config.ducktape.atlasInference;
  secretName = "atlas_inference_${cfg.machine}_key";
in
{
  options.ducktape.atlasInference.machine = lib.mkOption {
    type = lib.types.str;
    description = "Machine name used by its Atlas inference client key.";
  };

  config = {
    sops.secrets.${secretName} = {
      sopsFile = ../../../cluster/k8s/litellm/crossplane-keys/litellm-atlas-inference-${cfg.machine}-key.sops.yaml;
      key = "stringData/api-key";
    };

    ducktape.opencode.providers.atlas-inference = {
      name = "Atlas inference";
      package = "@opencode/ai/providers/openai-compatible";
      settings = {
        baseURL = "https://litellm.allegedly.works/v1";
        apiKey = "{file:${config.sops.secrets.${secretName}.path}}";
        # Checkpoint switches and cold prefills can take several minutes.
        headerTimeout = 900000;
      };
      # Keep these route IDs in sync with the host's model lanes in
      # model_catalog/policies.py, used by cluster/cdk8s/litellm/crossplane_keys.py.
      models =
        let
          localModel = name: context: output: effort: {
            inherit name;
            capabilities = {
              tools = true;
              reasoning = {
                supported = true;
                inherit effort;
              };
            };
            compatibility.reasoningField = "reasoning_content";
            limit = {
              inherit context output;
            };
          };
        in
        {
          "basalt/oai-chat/muse-glimmer-1.5-30b-nvfp4-1m" =
            localModel "Muse Glimmer 1.5 30B NVFP4 (1M)" 1048576 16384
              [
                "high"
                "low"
              ];
          "basalt/oai-chat/mistral-5-nano-mxfp4-1m" =
            localModel "Mistral 5 Nano Preview MXFP4 (1M)" 1048576 16384
              [ "high" ];
          "basalt/oai-chat/qwen4-35b-a3b-abliterated-nvfp4-1m" =
            localModel "Qwen4 35B-A3B Abliterated NVFP4 (1M)" 1048576 32768
              [ "high" ];
        };
    };

  };
}
