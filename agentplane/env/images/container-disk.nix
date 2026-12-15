{ pkgs, self }:
import ../../../nix/lib/kubevirt-container-disk.nix {
  inherit pkgs self;
  guest = "agentplane-environment-vm";
  name = "git.allegedly.works/ducktape-ci/agentplane-environment-vm";
  labelSource = false;
}
