# The daily OpenCode provider and the on-demand evaluation package share this picker.
{ lib }:
let
  inherit (lib.importJSON ../../nixos/hosts/rugged/llama_router_artifacts.json) profiles;
  models = lib.mapAttrs (_: entry: entry // { id = profiles.${entry.profile}.alias; }) {
    minicpm5-15b-160k = {
      profile = "rugged-minicpm5-15b-160k";
      name = "MiniCPM5 15B-A2.5B Q4 | 160k";
      context = 163840;
      output = 8192;
      reasoning = false;
    };
    flint11-40b-160k = {
      profile = "rugged-flint11-40b-160k";
      name = "Flint 1.1 40B-A2.5B IQ3 | 160k";
      context = 163840;
      output = 32768;
      reasoning = true;
    };
    qwen4-35b-128k = {
      profile = "rugged-qwen4-35b-128k";
      name = "Qwen4 35B-A3B IQ3 | 128k";
      context = 139264;
      output = 16384;
      reasoning = true;
    };
    muse-glimmer-30b-32k = {
      profile = "rugged-muse-glimmer-30b-32k";
      name = "Muse Glimmer 1.5 30B INT4 | 32k";
      context = 32768;
      output = 8192;
      reasoning = true;
    };
    neutrino2-64k = {
      profile = "rugged-neutrino2-64k";
      name = "Neutrino-2 packed | 64k";
      context = 65536;
      output = 8192;
      reasoning = true;
    };
    "qwen3.5-9b-128k" = {
      profile = "rugged-qwen35-9b-128k";
      name = "Qwen3.5 9B Q4 | 128k";
      context = 139264;
      output = 4096;
      reasoning = true;
    };
  };
  providerModels = lib.mapAttrs' (
    _: entry:
    lib.nameValuePair entry.id (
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

  selectModel = extra: ''
    case "''${RUGGED_OPENCODE_MODEL:-minicpm5-15b-160k}" in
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

  # Only run and mini take the local model and optional agent. Forward other
  # subcommands unchanged, including their own flags.
  dispatch =
    {
      opencode,
      providerName,
      standalone ? false,
      agent ? null,
    }:
    ''
      case "''${1:-}" in
        run|mini) command="$1"; shift ;;
        ""|-*) command=mini ;;
        *) command="" ;;
      esac
      if [[ -n "$command" ]]; then
        set -- "$command" --model "${providerName}/$selected_model" ${
          lib.optionalString (agent != null) "--agent ${lib.escapeShellArg agent}"
        } "$@"
      fi
      exec ${opencode}/bin/opencode ${lib.optionalString standalone "--standalone"} "$@"
    '';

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
