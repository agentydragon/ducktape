# The daily OpenCode provider and the on-demand evaluation package share this picker.
{ lib }:
let
  models = {
    "qwen3-4b" = {
      id = "qwen3:4b-instruct-2507-q4_K_M";
      name = "Qwen3 4B | 32k | tools OK";
      context = 32768;
      output = 4096;
      toolCall = true;
    };
    "gemma4-e2b" = {
      id = "gemma4:e2b-it-qat";
      name = "Gemma4 E2B QAT | 32k | tools OK";
      context = 32768;
      output = 8192;
      toolCall = true;
    };
    "gemma4-e2b-long-128k-experimental" = {
      id = "gemma4:e2b-it-qat-long-128k-b128";
      name = "Gemma4 E2B QAT | 128k EXP | recall 1/3";
      context = 131072;
      output = 4096;
      toolCall = true;
    };
    "qwen3.5-0.8b-long-256k-experimental" = {
      id = "qwen3.5:0.8b-long-256k-b256";
      name = "Qwen3.5 0.8B Q8 | 256k EXP | tools OK";
      context = 262144;
      output = 4096;
      toolCall = true;
    };
    "qwen3.5-9b-128k" = {
      id = "qwen3.5:9b-q4_K_M-128k";
      name = "Qwen3.5 9B Q4 | 128k | slow prefill";
      context = 139264;
      output = 4096;
      toolCall = true;
      reasoningField = "reasoning_content";
    };
    "minicpm5-15b-160k" = {
      id = "minicpm5:15b-a2.5b-q4_K_M-160k";
      name = "MiniCPM5 15B-A2.5B Q4 | 160k EXP";
      context = 163840;
      output = 8192;
      toolCall = true;
    };
    "flint11-40b-160k" = {
      id = "flint:1.1-40b-a2.5b-ud-iq3_xxs-160k";
      name = "Flint 1.1 40B-A2.5B IQ3 | 160k EXP";
      context = 163840;
      output = 32768;
      toolCall = true;
      reasoningField = "reasoning_content";
    };
    "gemma4-e4b" = {
      id = "gemma4:e4b";
      name = "Gemma4 E4B | 32k | tools OK";
      context = 32768;
      output = 4096;
      toolCall = true;
    };
  };
  providerModels = builtins.listToAttrs (
    map (model: {
      name = model.id;
      value = {
        inherit (model) name;
        capabilities = {
          reasoning.supported = model ? reasoningField;
          tools = model.toolCall;
        };
        limit = { inherit (model) context output; };
      }
      // lib.optionalAttrs (model ? reasoningField) {
        compatibility = { inherit (model) reasoningField; };
      };
    }) (builtins.attrValues models)
  );

  selectModel = extra: ''
    case "''${RUGGED_OPENCODE_MODEL:-qwen3-4b}" in
      ${lib.concatStringsSep "\n" (
        lib.mapAttrsToList (selector: model: ''
          ${selector})
            selected_model="${model.id}"
            ${extra selector}
            ;;
        '') models
      )}
      *)
        echo "unsupported local model selector: $RUGGED_OPENCODE_MODEL" >&2
        exit 2
        ;;
    esac
  '';
in
{
  inherit models selectModel;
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
