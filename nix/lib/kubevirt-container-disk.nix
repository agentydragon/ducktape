# Package a NixOS guest as an ephemeral KubeVirt containerDisk.
{
  pkgs,
  self,
  guest,
  name,
  labelSource,
}:
let
  diskImage = self.nixosConfigurations.${guest}.config.system.build.images.qemu-efi;
  diskRoot = pkgs.runCommand "${guest}-container-disk-root" { } ''
    mkdir -p $out/disk
    cp ${diskImage}/*.qcow2 $out/disk/disk.qcow2
  '';
in
pkgs.dockerTools.buildLayeredImage {
  inherit name;
  contents = [ diskRoot ];
  includeStorePaths = false;
  maxLayers = 2;
  # dockerTools joins contents with symlinks. Replace the build-time link with
  # a regular file before archiving the layer without the Nix store.
  extraCommands = ''
    cp --dereference disk/disk.qcow2 disk/disk.qcow2.real
    rm disk/disk.qcow2
    mv disk/disk.qcow2.real disk/disk.qcow2
  '';
  # KubeVirt runs QEMU as 107. Apply ownership inside the layer only.
  fakeRootCommands = ''
    chown 107:107 disk/disk.qcow2
  '';
  uid = 107;
  gid = 107;
  # devinfra/ci/nix_images.py can skip publishing a new tag for an unchanged guest.
  config = pkgs.lib.optionalAttrs labelSource {
    Labels."works.allegedly.nix-source" = "${diskImage}";
  };
}
