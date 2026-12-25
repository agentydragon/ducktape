# A cached marker proves the package build (including import/install checks)
# succeeded without pulling that package's runtime closure onto each CI runner.
{
  pkgs,
  artifacts,
  packages,
}:
let
  registry = builtins.fromJSON (builtins.readFile ../../devinfra/ci/artifact_targets.json);
  availableReleases = pkgs.lib.unique (
    pkgs.lib.mapAttrsToList (_: pin: pin.release) (
      pkgs.lib.filterAttrs (name: _: builtins.hasAttr name artifacts) registry.pins
    )
  );
  releases = pkgs.lib.filterAttrs (
    name: release: release.nixPackage && builtins.elem name availableReleases
  ) registry.releases;
  # The old wheel release keeps its identifier during the Go cutover.
  packageNames = {
    workspace-gc = "workspace-gc-python";
    workspace-gc-native = "workspace-gc";
  };
in
pkgs.lib.mapAttrs' (
  name: _:
  let
    checkedPackage = packages.${packageNames.${name} or name};
    # The render test image can lag the desktop Shell. Check the ZIP installed
    # from this PR against the version our NixOS desktops actually select.
    checkPackage =
      if checkedPackage ? extensionUuid then
        ''
          uuid=${pkgs.lib.escapeShellArg checkedPackage.extensionUuid}
          metadata="$checkedPackage/share/gnome-shell/extensions/$uuid/metadata.json"
          major=${pkgs.lib.versions.major pkgs.gnome-shell.version}
          if ! ${pkgs.lib.getExe pkgs.jq} -e --arg major "$major" \
            '."shell-version" | type == "array" and any(.[]; . == $major)' "$metadata" >/dev/null; then
            echo "$metadata must list GNOME Shell $major in shell-version" >&2
            exit 1
          fi
        ''
      else
        ''test -e "$checkedPackage"'';
  in
  pkgs.lib.nameValuePair "artifact-${name}" (
    pkgs.runCommand "${name}-artifact-check"
      {
        inherit checkedPackage;
        allowedReferences = [ ];
      }
      ''
        ${checkPackage}
        touch "$out"
      ''
  )
) releases
// {
  # Rugged installs both applications into one Home Manager profile. Build the
  # same pair together so wheel or package changes cannot introduce profile
  # path collisions that separate artifact checks miss.
  rugged-desktop-applications =
    let
      applications = pkgs.buildEnv {
        name = "rugged-desktop-applications";
        paths = [
          packages.dashboard-desktop
          packages.claude-statusline
        ];
      };
    in
    pkgs.runCommand "rugged-desktop-applications-check"
      {
        allowedReferences = [ ];
      }
      ''
        test -x "${applications}/bin/dashboard"
        test -x "${applications}/bin/claude-statusline"
        touch "$out"
      '';
}
