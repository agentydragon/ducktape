# Passwordless sudo for system inspection commands
#
# Grants NOPASSWD sudo access to read-only system inspection commands.
# Command list is imported from nix/lib/inspection-commands.nix (SSOT).
{
  config,
  lib,
  username,
  ...
}:
let
  inspection = import ../../lib/inspection-commands.nix;

  # NixOS requires fully-qualified paths in sudoers
  # System packages are symlinked to /run/current-system/sw/bin/
  allRules = map (rule: {
    command = "/run/current-system/sw/bin/${rule.cmd} ${rule.args}";
    options = [ "NOPASSWD" ];
  }) inspection.exports.sudoRules;
in
{
  options.ducktape.systemInspectionSudo = {
    enable = lib.mkEnableOption "passwordless sudo for system inspection commands";
  };

  config = lib.mkIf config.ducktape.systemInspectionSudo.enable {
    security.sudo.extraRules = [
      {
        users = [ username ];
        commands = allRules;
      }
    ];
  };
}
