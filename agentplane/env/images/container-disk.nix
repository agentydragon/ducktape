{ pkgs, self }:
import ../../../nix/lib/kubevirt-container-disk.nix {
  inherit pkgs self;
  guest = "agentplane-environment-vm";
  name = "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-environment-vm";
  labelSource = false;
}
