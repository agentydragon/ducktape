# Keep the normal OpenCode config and skills. Use a private server so the
# provider restriction applies even when the background server is running.
{
  lib,
  pkgs,
  pkgsUnstable,
  ...
}:
let
  inherit (import ./rugged-opencode-models.nix { inherit lib; }) provider localOnly;
in
{
  ducktape.opencode.providers.rugged = provider;
  xdg.configFile."opencode/rugged.json".text = builtins.toJSON (localOnly "rugged");
  home.packages = [
    (pkgs.writeShellScriptBin "rugged-opencode" ''
      export OPENCODE_CONFIG="''${XDG_CONFIG_HOME:-$HOME/.config}/opencode/rugged.json"
      exec ${lib.getExe pkgsUnstable.opencode} --standalone "$@"
    '')
  ];
}
