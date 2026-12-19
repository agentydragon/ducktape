# Host kernel support for a Piraeus (LINSTOR) satellite. LINSTOR owns every DRBD
# resource, so this deliberately does not enable `services.drbd` (a static
# drbd.conf brought up by `drbdadm up all`).
{
  config,
  inputs,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.ducktape.piraeusHost;
in
{
  options.ducktape.piraeusHost = {
    enable = lib.mkEnableOption "DRBD 9 kernel support for a Piraeus satellite";
    drbdPackage = lib.mkOption {
      type = lib.types.package;
      # The stable channel's DRBD 9.2.16 fails to build against kernel 7.2+ (`struct
      # sockaddr_unsized`, 2026-10-27); unstable's 9.3.3 builds. Its protocol range 118-124
      # overlaps the other satellites' 9.2.16 (118-123). The kernel series is pinned in
      # `kernel-series.nix`.
      default =
        config.boot.kernelPackages.callPackage "${inputs.nixpkgs-unstable}/pkgs/by-name/dr/drbd/driver.nix"
          { };
      defaultText = lib.literalExpression "nixpkgs-unstable's drbd/driver.nix built for the host's kernel";
      description = "Out-of-tree DRBD 9 kernel module, built for the host's kernel.";
    };
  };

  config = lib.mkIf cfg.enable {
    # The kernel's in-tree drbd is 8.4, which LINSTOR cannot drive; the
    # out-of-tree module shadows it. Modules load from the booted system, so a
    # newly enabled host needs a reboot before `modinfo drbd` reports 9.x.
    boot.extraModulePackages = [ cfg.drbdPackage ];
    boot.kernelModules = [
      "drbd"
      "drbd_transport_tcp"
      "dm_thin_pool"
    ];
    # LINSTOR reacts to DRBD state changes itself; Piraeus requires the kernel's
    # usermode helper to be off.
    boot.extraModprobeConfig = ''
      options drbd usermode_helper=disabled
    '';
    services.udev.packages = [ pkgs.drbd ];
  };
}
