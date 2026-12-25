# OpenCode local-LLM provider wiring for rugged's on-device inference.
{
  lib,
  pkgs,
  pkgsUnstable,
  ...
}:
let
  inherit (import ./rugged-opencode-models.nix { inherit lib; }) provider selectModel dispatch;
  dailyLauncher = pkgs.writeShellApplication {
    name = "rugged-opencode";
    text = ''
      ${selectModel (_: "")}
      ${dispatch {
        inherit (pkgsUnstable) opencode;
        providerName = "rugged";
      }}
    '';
  };
in
{
  ducktape.opencode.providers.rugged = provider;

  home.packages = [ dailyLauncher ];
}
