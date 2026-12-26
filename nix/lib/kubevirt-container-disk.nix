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
in
pkgs.dockerTools.buildLayeredImage {
  inherit name;
  contents = [ ];
  includeStorePaths = false;
  maxLayers = 2;
  extraCommands = ''
    mkdir -p disk
    cp --dereference -- ${diskImage}/*.qcow2 disk/disk.qcow2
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
