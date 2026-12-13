{ pkgs, self }:
import ../../nix/lib/kubevirt-container-disk.nix {
  inherit pkgs self;
  guest = "cpap-gateway";
  name = "ghcr.io/agentydragon/cpap-gateway";
  # A new image tag restarts the VM. Publish only when the guest changes.
  labelSource = true;
}
