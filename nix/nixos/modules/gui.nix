# GNOME desktop environment
{
  config,
  pkgs,
  lib,
  username,
  ...
}:
{
  imports = [ ./timekpr.nix ];

  # GNOME Desktop
  services.xserver.enable = true;
  services.displayManager.gdm.enable = true;
  services.desktopManager.gnome.enable = true;

  # GNOME settings
  services.gnome.gnome-keyring.enable = true;
  # gnome-keyring 50.0 aborts in OpenSession when the caller's client entry is
  # missing; D-Bus then starts a second daemon that PAM never unlocks.
  # CLEANUP(added 2026-12-21): drop once nixpkgs' gnome-keyring carries an
  #   upstream fix (GNOME/gnome-keyring!112 or !119; issues #196, #211).
  nixpkgs.overlays = [
    (_final: prev: {
      gnome-keyring = prev.gnome-keyring.overrideAttrs (old: {
        patches = (old.patches or [ ]) ++ [ ./gnome-keyring-open-session-missing-client.patch ];
      });
    })
  ];
  programs.dconf.enable = true;

  # Show the machine name on the GDM greeter before login, so it's always
  # obvious which host a login screen belongs to (multiseat, streamed, and
  # picture-in-picture setups otherwise look identical).
  programs.dconf.profiles.gdm.databases = [
    {
      settings."org/gnome/login-screen" = {
        banner-message-enable = true;
        banner-message-text = config.networking.hostName;
      };
    }
  ];

  # GSConnect — phone integration via GNOME Shell extension.
  # Default programs.kdeconnect to the gsconnect package to open the required
  # firewall ports (TCP+UDP 1714-1764). Desktop-manager modules such as Plasma
  # may override the implementation package; the GNOME extension itself is
  # enabled for the user via programs.gnome-shell.extensions in home.nix.
  programs.kdeconnect = {
    enable = true;
    package = lib.mkDefault pkgs.gnomeExtensions.gsconnect;
  };

  # Screen time management
  ducktape.timekpr = {
    enable = true;
    users.${username} = {
      lockoutType = "lock";
      allowedHours = [
        # 22:00-01:00: allow :00-:50 (forced 10-min break before each hour)
        {
          hours = [
            22
            23
            0
          ];
          minuteRange = "00-50";
        }
        # 01:00-05:00: allow :00-:15 (mostly locked out overnight)
        {
          hours = lib.range 1 4;
          minuteRange = "00-15";
        }
        # 05:00-22:00: full access
        {
          hours = lib.range 5 21;
          minuteRange = "00-60";
        }
      ];
    };
  };
}
