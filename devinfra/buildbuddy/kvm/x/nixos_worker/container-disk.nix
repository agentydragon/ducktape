{ pkgs, self }:
import ../../../../../nix/lib/kubevirt-container-disk.nix {
  inherit pkgs self;
  guest = "buildbuddy-kvm-worker-spike";
  name = "git.allegedly.works/ducktape-ci/buildbuddy-kvm-worker-spike";
  labelSource = true;
}
