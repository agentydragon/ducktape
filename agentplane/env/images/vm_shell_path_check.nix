# Exercise the environment file sourced by NixOS login shells for the KubeVirt guest.
{ pkgs, guest }:
pkgs.runCommand "agentplane-vm-shell-path-check" { } ''
  (
    export PATH=/inherited/executor/path
    . ${guest.system.build.setEnvironment}
    case ":$PATH:" in
      *:/run/agentplane/environment/bin:*) ;;
      *) echo "runtime disk missing from login PATH: $PATH" >&2; exit 1 ;;
    esac
    case ":$PATH:" in
      *:/run/current-system/sw/bin:*) ;;
      *) echo "system tools missing from login PATH: $PATH" >&2; exit 1 ;;
    esac
  )
  touch "$out"
''
