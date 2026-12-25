# What is true of every NixOS host in this flake, and nothing else. Anything that assumes a
# person logs in -- the operator account, sudo, NetworkManager, editors -- lives in operator.nix,
# which hosts with a human import. Deeper workstation tooling is in workstation.nix.
{
  pkgs,
  inputs,
  hostname,
  ...
}:
let
  nixSettings = import ../../lib/nix-settings.nix;
in
{
  imports = [ inputs.sops-nix.nixosModules.sops ];
  # Boot (UEFI with systemd-boot)
  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  # Networking
  networking.hostName = hostname;

  # Timezone
  time.timeZone = "America/Los_Angeles";

  nix = {
    inherit (nixSettings) gc;
    settings = {
      inherit (nixSettings) experimental-features;
      auto-optimise-store = true;
    };
  };

  boot.loader.systemd-boot.configurationLimit = 10;

  # Allow unfree packages
  nixpkgs.config.allowUnfree = true;

  # Zsh as default shell
  programs.zsh.enable = true;

  # SSH
  services.openssh = {
    enable = true;
    settings = {
      PasswordAuthentication = false;
      PermitRootLogin = "no";
    };
  };

  # Bare minimum for every host including `bootstrap`: what scripts and the Nix machinery reach
  # for. Editors and interactive extras are in operator.nix; diagnostics in workstation.nix.
  environment.systemPackages = with pkgs; [
    git
    curl
    openssl
  ];

  system.stateVersion = "25.11";
}
