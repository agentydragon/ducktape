# Workstation module - Docker, GUI apps, creative/productivity tools,
# and the full CLI diagnostic/debug toolkit. Imported by real workstation
# hosts (wyrm2/iguana/rugged). Kept out of `bootstrap` to shrink that image.
{
  pkgs,
  username,
  ...
}:
{
  imports = [ ./tmp-leak-reaper.nix ];

  programs.chromium = {
    enable = true;
    extensions = [
      # ActivityWatch Web Watcher — reports active tabs to the local aw-server.
      "nglaklhklhcoonedhgnpgddginnjdadi"
    ];
  };

  # Attendant runs Chrome remotely. Let its authenticated desktop ask this
  # machine's Chrome to use a local security key for the site in that desktop.
  # This trusts every script on the viewer origin to request WebAuthn for
  # other sites. Keep it to the exact HTTPS origin and Google Chrome only.
  # Chrome 159 still requires enterprise affiliation. Newer Chrome accepts
  # this machine policy without enrolling the user's personal profile.
  environment.etc."opt/chrome/policies/managed/attendant.json".text = builtins.toJSON {
    WebAuthenticationRemoteDesktopAllowedOrigins = [ "https://attendant.allegedly.works" ];
  };

  environment.systemPackages =
    (with pkgs; [
      gnome-terminal
      google-chrome

      # Creative/CAD
      freecad
      openscad
      xournalpp

      # Graphics/Audio editing
      gimp
      krita
      inkscape
      audacity

      # Development & Analysis
      vscode
      wireshark

      # Media & Downloads
      vlc
      transmission_4-gtk

      # Communication (Electron apps)
      discord
      element-desktop

      # CLI shell convenience (Neovim and Tmux are managed per user by Home Manager.)
      mosh
      ripgrep
      tree
      pv
      home-manager

      # Disk + system inspection
      htop
      btop
      bottom
      procs
      iotop
      nix-du
      dust
      ncdu

      # Network diagnostics
      dig
      tcpdump
      iperf3
      conntrack-tools
      ethtool
      bpftools
      net-tools
      traceroute
      nmap
      iftop
      mtr
      bandwhich
      nethogs

      # System diagnostics / tracing
      bpftrace
      gdb
      lsof
      ltrace
      strace
      usbutils
      pciutils
      acpi
      inotify-tools

      # Binary inspection / debugging
      file
      binutils
      elfutils
      patchelf
      valgrind
      heaptrack

      # Profiling / performance
      sysstat

      # Compression
      zip
      unzip

      # Serial/network utilities
      socat
      minicom
      zbar
      speedtest-cli

      # Secrets/credentials
      libsecret

      # PDF utilities
      poppler-utils
    ])
    ++ [
      pkgs.perf
    ];

  # Docker
  virtualisation.docker = {
    enable = true;
    package = pkgs.docker_29;
    autoPrune.enable = true;
  };

  # Add user to docker group
  users.users.${username}.extraGroups = [ "docker" ];

}
