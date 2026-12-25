{ pkgs, lib }:
let
  # Only branches listed here are fetched by an ordinary `git fetch origin`.
  branches = [ "devel" ];
  # Git follows tags into fetched history independently of branch refspecs.
  tagOpt = "--no-tags";
in
pkgs.writeShellApplication {
  name = "ducktape-clone-config";
  runtimeInputs = [ pkgs.git ];
  text = ''
    branches=(${lib.escapeShellArgs branches})
    tag_opt=${lib.escapeShellArg tagOpt}
    ${builtins.readFile ../../devinfra/git/clone_config.sh}
  '';
}
