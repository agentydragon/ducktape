{ pkgs, lib }:
let
  # Only branches listed here are fetched by an ordinary `git fetch origin`.
  branches = [ "devel" ];
in
pkgs.writeShellApplication {
  name = "ducktape-clone-config";
  runtimeInputs = [ pkgs.git ];
  text = ''
    branches=(${lib.escapeShellArgs branches})
    ${builtins.readFile ../../devinfra/git/clone_config.sh}
  '';
}
