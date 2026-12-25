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
  ducktape.opencode.providers.rugged = provider;

  home.packages = [ dailyLauncher ];
}
