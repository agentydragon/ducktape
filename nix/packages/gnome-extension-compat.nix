{ lib, pkgs }:

# These personal extensions may attempt new GNOME versions before they are tested.
''
  ${lib.getExe pkgs.jq} --arg shellVersion ${lib.escapeShellArg (lib.versions.major pkgs.gnome-shell.version)} \
    '.["shell-version"] |= (if index($shellVersion) then . else . + [$shellVersion] end)' \
    "$extensionDir/metadata.json" > "$extensionDir/metadata.json.tmp"
  mv "$extensionDir/metadata.json.tmp" "$extensionDir/metadata.json"
''
