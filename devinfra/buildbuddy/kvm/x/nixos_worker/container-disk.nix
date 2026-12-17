{ pkgs, self }:
import ../../../../../nix/lib/kubevirt-container-disk.nix {
  inherit pkgs self;
  guest = "buildbuddy-kvm-worker-spike";
  name = "registry-gitlab.allegedly.works/agentydragon/ducktape/buildbuddy-kvm-worker-spike";
  labelSource = true;
}
