# OpenCode local-LLM provider wiring for rugged's on-device inference.
{
  lib,
  pkgs,
  pkgsUnstable,
  ...
}:
let
  inherit (import ./rugged-opencode-models.nix { inherit lib; }) provider selectModel;
  dailyLauncher = pkgs.writeShellApplication {
    name = "rugged-opencode-offline";
    text = ''
      ${selectModel (_: "")}
      case "''${1:-}" in
        run|mini)
          command="$1"
          shift
          exec ${pkgsUnstable.opencode}/bin/opencode "$command" --model "rugged/$selected_model" "$@"
          ;;
        ""|-*)
          exec ${pkgsUnstable.opencode}/bin/opencode mini --model "rugged/$selected_model" "$@"
          ;;
        *)
          exec ${pkgsUnstable.opencode}/bin/opencode "$@"
          ;;
      esac
    '';
  };
in
{
  ducktape.opencode.providers = {
    rugged = provider;

    # Gemma 4 on local Intel iGPU via Google LiteRT-LM. Start separately:
    #   litert-lm serve --host 127.0.0.1 --port 9379 --enable-speculative-decoding=true
    rugged-litert = {
      package = "aisdk:@ai-sdk/openai-compatible";
      name = "Rugged local LiteRT-LM";
      settings.baseURL = "http://127.0.0.1:9379/v1";
      # The current Gemma 4 E2B LiteRT artifact rewrites its magic-number target
      # to 32000 tokens, so advertise that as the usable full context here rather
      # than the larger GGUF context.
      models."gemma4-e2b-it,gpu,32000" = {
        name = "Gemma 4 E2B LiteRT-LM MTP 32k (rugged iGPU)";
        capabilities = {
          reasoning.supported = false;
          # The endpoint requires max_completion_tokens (max_tokens is ignored).
          # Three raw structured tool calls and a tool-result follow-up passed;
          # a full OpenCode agent task is still unverified, so keep calls disabled.
          tools = false;
        };
        limit = {
          context = 32000;
          output = 8192;
        };
      };
    };
  };

  home.packages = [ dailyLauncher ];
}
