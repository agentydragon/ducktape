# The daily OpenCode provider and the on-demand evaluation package share this picker.
{ lib }:
let
  inherit (lib.importJSON ../../nixos/hosts/rugged/llama_router_artifacts.json) profiles;
  models = {
    rugged-minicpm5-15b-160k = {
      name = "MiniCPM5 15B-A2.5B Q4 | 160k";
      context = 163840;
      output = 8192;
      reasoning = false;
    };
    rugged-flint11-40b-160k = {
      name = "Flint 1.1 40B-A2.5B IQ3 | 160k";
      context = 163840;
      output = 32768;
      reasoning = true;
    };
    rugged-qwen4-35b-128k = {
      name = "Qwen4 35B-A3B IQ3 | 128k";
      context = 139264;
      output = 16384;
      reasoning = true;
    };
    rugged-muse-glimmer-30b-32k = {
      name = "Muse Glimmer 1.5 30B INT4 | 32k";
      context = 32768;
      output = 8192;
      reasoning = true;
    };
    rugged-neutrino2-64k = {
      name = "Neutrino-2 packed | 64k";
      context = 65536;
      output = 8192;
      reasoning = true;
    };
    rugged-qwen35-9b-128k = {
      name = "Qwen3.5 9B Q4 | 128k";
      context = 139264;
      output = 4096;
      reasoning = true;
    };
  };
  providerModels = lib.mapAttrs' (
    profile: entry:
    lib.nameValuePair profiles.${profile}.alias (
      {
        inherit (entry) name;
        capabilities = {
          reasoning.supported = entry.reasoning;
          tools = true;
        };
        limit = { inherit (entry) context output; };
      }
      // lib.optionalAttrs entry.reasoning {
        compatibility.reasoningField = "reasoning_content";
      }
    )
  ) models;
in
{
  localOnly = providerName: {
    model = "${providerName}/${profiles.rugged-minicpm5-15b-160k.alias}";
    policies = [
      {
        action = "provider.use";
        resource = "*";
        effect = "deny";
      }
      {
        action = "provider.use";
        resource = providerName;
        effect = "allow";
      }
    ];
  };

  provider = {
    package = "aisdk:@ai-sdk/openai-compatible";
    name = "Rugged local llama.cpp router";
    settings = {
      baseURL = "http://127.0.0.1:11436/v1";
      timeout = false;
      headerTimeout = false;
      chunkTimeout = false;
    };
    models = providerModels;
  };
}
