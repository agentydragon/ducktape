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
          qwen = name: {
            inherit name;
            capabilities = {
              tools = true;
              reasoning = {
                supported = true;
                effort = [
                  "low"
                  "medium"
                  "high"
                ];
              };
            };
            compatibility.reasoningField = "reasoning_content";
            # OpenCode client budget, including its 8K output reserve.
            limit = {
              context = 262144;
              output = 8192;
            };
          };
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
          "basalt/oai-chat/qwen4-35b-a3b-nvfp4-1m" = localModel "Qwen4 35B-A3B NVFP4 (1M)" 1048576 32768 [
            "high"
          ];
          "basalt/oai-chat/muse-glimmer-1.5-30b-nvfp4-128k" =
            localModel "Muse Glimmer 1.5 30B NVFP4 (128K)" 131072 16384
              [
                "low"
                "high"
              ];
          "basalt/oai-chat/mistral-5-nano-mxfp4-128k" =
            localModel "Mistral 5 Nano Preview MXFP4 (128K)" 131072 16384
              [ "high" ];
          "basalt/oai-chat/mistral-5-nano-abliterated-mxfp4-32k" =
            localModel "Mistral 5 Nano Abliterated MXFP4 (32K)" 32768 8192
              [ "high" ];
          "tabbyapi/oai-chat/qwen3.8-flash-next-exl3-256k" = qwen "Qwen3.8 Flash-Next EXL3 2.68 bpw (256K)";
          "tabbyapi/oai-chat/qwen3.8-flash-next-exl3-3.18bpw" =
            qwen "Qwen3.8 Flash-Next EXL3 3.18 bpw (256K)";
          "tabbyapi/oai-chat/qwen3.8-flash-next-abliterated" =
            qwen "Qwen3.8 Flash-Next Abliterated (EXL3 2.50 bpw)";
        }
        // lib.optionalAttrs (cfg.machine == "wyrm2") {
          "tabbyapi/oai-chat/qwen4-35b-a3b-exl3-5.13bpw-1m" =
            localModel "Qwen4 35B-A3B EXL3 5.13 bpw (1M)" 1048576 32768
              [
                "high"
                "low"
                "xhigh"
              ];
        };
    };

  };
}
