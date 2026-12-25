# Dell Rugged 12 tablet
#
# Manual setup steps:
# - SSH keygen and copy to GitHub
#
# TODO: Consider moving some packages from home-manager to system level (zsh, compilers like rustc/go/gcc)
# TODO: Improved OSK extension - waiting for GNOME 49 support (currently only 43-44)
# TODO: auto-cpufreq - services.auto-cpufreq for dynamic CPU governor (power saving on battery, performance on AC)
# TODO: Vulkan crash on Lunar Lake - Snapshot (and likely other GTK4 apps) segfault with VK_ERROR_DEVICE_LOST.
#   Workaround: GSK_RENDERER=gl. Consider adding to environment.sessionVariables or wrapping affected apps.
# TODO: PipeWire - explicit audio config (services.pipewire with pulse/alsa/jack support)
# TODO: bluetooth group - add to extraGroups if direct bluetooth access needed beyond blueman
# TODO: Next time Rugged is repartitioned, give /var/lib/rugged-llm its own encrypted partition
#   so model weights and download staging cannot fill the root filesystem.
# TODO: Make /tmp a separate partition (or a size-capped tmpfs). It shares / with /home, so scratch from agents and
#   Bazel fills the root disk (/ hit 100% on 2026-12-19). Then set a size limit and tmp cleanup that fit it.
{
  config,
  pkgs,
  lib,
  username,
  ...
}:
let
  keys = import ../../../ssh-keys.nix;
in
{
  imports = [
    ../../modules/operator.nix
    ./hardware-configuration.nix
    ../../modules/claude-desktop.nix
    ../../modules/k8s-workstation.nix
    ./ipu7-camera.nix
    ./foxconn-wwan.nix
    ./nebula-underlay-refresh.nix
    ./local_llm_router.nix
    ./local_llm_bearer_proxy.nix
    ./local_llm_npu.nix
    ./gpu-debug.nix
    ./iio-debug.nix
    ../../modules/rapl-metrics.nix
    ../../modules/attic-substituter.nix
    ../../modules/piraeus-host.nix
  ];

  # Pull substituter for cache.allegedly.works/{main,gaffer}. Reader JWT is
  # auto-rotated by attic-jwt-rotation CronJob; the SOPS file is decryptable
  # by the rugged host key + agentydragon user key.
  ducktape.attic-substituter = {
    enable = true;
    sopsFile = ../../../../secrets/hosts/rugged-attic.yaml;
  };

  ducktape.k8sWorker = {
    nodeLabels = {
      "topology.kubernetes.io/region" = "roaming";
      "node.kubernetes.io/role" = "roaming";
      # Kubelet applies this only at registration; the live node was labelled by hand.
      "storage.allegedly.works/piraeus-ready" = "true";
    };
    nodeTaints = [ "node-role.kubernetes.io/roaming=true:NoSchedule" ];
  };

  # IPU7 webcam (Intel Lunar Lake, OV08X40 sensor)
  ducktape.ipu7Camera.enable = true;

  # Claude Desktop Cowork sandboxed-microVM feature (QEMU firmware + virtiofsd
  # at the Debian /usr paths the app probes).
  ducktape.cowork.enable = true;

  # The Arc router and its model provisioner start independently.
  ducktape.localLlm.llamaRouter.enable = true;
  # Allow LiteLLM cluster access through the bearer proxy. OpenCode uses the loopback router directly.
  ducktape.localLlm.bearerProxy.enable = true;

  # Keep the NPU service disabled until its own GGUF models and bounded
  # context are verified. The stock driver does execute NPU work with the
  # correct Level Zero library paths; see the investigation linked below.
  ducktape.localLlm.npu.enable = false;

  # NPU kernel/userspace driver and firmware only, so Level Zero and OpenVINO
  # can be tested on the device without the LLM service. Doc:
  # cluster/docs/inference/rugged_npu_driver.md
  hardware.cpu.intel.npu.enable = true;

  # Separate btrfs subvolume for containerd storage. Create it before first boot with:
  #   sudo mount -t btrfs /dev/mapper/cryptroot /mnt/btrfs-root
  #   sudo btrfs subvolume create /mnt/btrfs-root/@containerd
  #   sudo umount /mnt/btrfs-root
  fileSystems."/var/lib/containerd" = {
    device = "/dev/mapper/cryptroot";
    fsType = "btrfs";
    options = [ "subvol=@containerd" ];
  };

  # Piraeus `ssd` pool: its own LUKS partition behind the shrunk root partition,
  # unlocked after root is mounted by a keyfile on the encrypted root (never in
  # the initrd, which sits unencrypted on the ESP). LINSTOR initializes the opened
  # device as its LVM PV.
  ducktape.piraeusHost.enable = true;
  environment.etc.crypttab.text = ''
    piraeus-ssd /dev/disk/by-partlabel/rugged-piraeus /etc/keys/rugged-piraeus.key luks,nofail,x-systemd.device-timeout=10s
  '';

  # Bluetooth
  hardware.bluetooth = {
    enable = true;
    powerOnBoot = true;
  };
  # IIO sensor proxy for accelerometer (auto screen rotation)
  hardware.sensor.iio.enable = true;

  # High-volume IIO debugging is useful only during an active auto-rotate
  # investigation. Leaving it enabled during normal use flooded journald and
  # caused periodic desktop stalls. See nix/debug/rugged/stalls/README.md.
  ducktape.iioDebug.enable = false;

  # The Intel RAPL counters exist but are root-only on this Lunar Lake host.
  # Keep node-exporter non-root and grant it only read access to energy_uj.
  ducktape.raplMetrics.enable = true;

  zramSwap.enable = true;
  systemd.oomd.enableUserSlices = true;

  # Add Plasma as a parallel Wayland session for tablet/OSK testing while
  # keeping the existing GNOME session and GDM display manager intact.
  # See nix/debug/rugged/osk/README.md for the OSK investigation
  # that motivates this temporary KDE probe.
  services.desktopManager.plasma6.enable = true;
  services.displayManager.defaultSession = "gnome";
  programs.ssh.askPassword = lib.mkForce "${pkgs.seahorse}/libexec/seahorse/ssh-askpass";

  services = {
    avahi = {
      enable = true;
      nssmdns4 = true; # mDNS resolution for .local hostnames (printers, etc.)
    };
    blueman.enable = true;
    fwupd.enable = true;
    printing.enable = true;
    thermald.enable = true; # Intel thermal management
    upower.enable = true; # Battery status (dual battery support)
    logind = {
      settings.Login = {
        KillUserProcesses = false; # Keep tmux alive across GNOME logout/login
        HandleLidSwitch = "suspend";
        HandleLidSwitchExternalPower = "lock";
        HandlePowerKey = "suspend";
        HandlePowerKeyLongPress = "poweroff";
      };
    };
  };

  # WWAN/5G modem support (Foxconn DP25-42843-47)
  networking.modemmanager.enable = true;
  ducktape.foxconnWwan = {
    enable = true;
    # Temporarily capture MHI suspend returns and resource counters.
    # Revert after resolving https://github.com/agentydragon/ducktape/issues/11789.
    debugMhiSuspend = true;
  };

  # Native Wayland for Chrome and Electron apps. Without this, they run under
  # XWayland and can't use the PipeWire camera portal (or screen sharing portal).
  # TODO: Check if NIXOS_OZONE_WL is actually needed for PipeWire camera, or if
  #   WebRtcPipeWireCamera alone suffices (the portal is D-Bus, not display-tied).
  #   We only tested both together.
  environment.sessionVariables.NIXOS_OZONE_WL = "1";

  # Enable PipeWire camera portal in Chrome. IPU7 raw V4L2 nodes are non-functional
  # (the ISP pipeline requires libcamera), so Chrome must use the PipeWire camera
  # source via xdg-desktop-portal instead of enumerating /dev/video* directly.
  # TODO: Check if WebRtcPipeWireCamera alone is enough, or if NIXOS_OZONE_WL is
  #   also required. We only tested both together.
  nixpkgs.overlays = [
    (_final: prev: {
      google-chrome =
        (prev.google-chrome.override {
          # WebRtcPipeWireCamera: IPU7 camera requires PipeWire portal (can't enumerate /dev/video* directly)
          # disable-quic: Google Fi carrier blocks UDP, causing QUIC handshake timeouts before TCP fallback
          commandLineArgs = "--enable-features=WebRtcPipeWireCamera --disable-quic";
        }).overrideAttrs
          (
            # TODO: Drop this overrideAttrs once Stable supports Attendant's WebAuthn
            # viewer policy without enterprise affiliation. Keep the rugged flags above.
            final: old: {
              pname = "google-chrome-beta";
              version = "161.0.8219.4"; # Same viewer as //attendant/webauthn:test_forwarding
              src = prev.fetchurl {
                url = "https://dl.google.com/linux/chrome/deb/pool/main/g/google-chrome-beta/google-chrome-beta_${final.version}-1_amd64.deb";
                hash = "sha256-1AXqNAnE6nBOXUI64y1MW7fV8+VrmkhWD7d+fMZciWQ=";
              };
              installPhase =
                builtins.replaceStrings
                  [ "appname=chrome" "dist=stable" "com.google.Chrome.desktop" ]
                  [ "appname=chrome-beta" "dist=beta" "com.google.Chrome.beta.desktop" ]
                  old.installPhase;
              # Keep the command and Home Manager's HTML handler without a second
              # menu entry. Beta uses its own profile so rollback leaves Stable intact.
              postInstall = ''
                ln -s google-chrome-beta "$out/bin/google-chrome"
                cd "$out/share/applications"
                sed '/^\[Desktop Entry\]$/a NoDisplay=true' google-chrome-beta.desktop > google-chrome.desktop
              '';
              meta = old.meta // {
                mainProgram = "google-chrome-beta";
              };
            }
          );
    })
  ];

  hardware.enableAllFirmware = true;

  # System packages
  environment.systemPackages = with pkgs; [
    kdePackages.plasma-keyboard # Plasma virtual keyboard for OSK window-avoidance testing
    maliit-framework # Alternative Wayland input-method stack for comparison
    maliit-keyboard
    evtest # Input device event inspection for tablet/stylus debugging
    powertop
    snapshot # GNOME camera app (uses libcamera/PipeWire natively)
    telegram-desktop
    xdg-terminal-exec # Used by custom Ctrl+Alt+T keybinding; configure via xdg-terminals.list
    zoom-us

    # WWAN / eSIM management
    lpac # eUICC/eSIM profile management (lpac profile list/download/enable)
    libmbim # mbimcli for MBIM modem queries (signal, UICC, registration)
    libqmi # qmicli for QMI-over-MBIM queries (UIM card status)
  ];

  # Local file sharing across devices (LAN)
  programs.localsend = {
    enable = true;
    openFirewall = true;
  };

  programs.steam.enable = true;

  users.users.${username} = {
    shell = pkgs.zsh;
    # Allow reading system logs without sudo (systemd-journal group)
    # render: /dev/accel/* access for the NPU
    extraGroups = [
      "systemd-journal"
      "render"
    ];
    openssh.authorizedKeys.keys = with keys; [
      iguana
      wyrm2
      atlas
      ruggedMcpAgentydragon
    ];
  };

  users.users.root.openssh.authorizedKeys.keys = [ keys.ruggedMcpRoot ];
  services.openssh.settings.PermitRootLogin = lib.mkForce "prohibit-password";

  # SPICE USB redirection helper (setuid root for USB device passthrough)
  security.wrappers.spice-client-glib-usb-acl-helper = {
    setuid = true;
    owner = "root";
    group = "root";
    source = "${pkgs.spice-gtk}/bin/spice-client-glib-usb-acl-helper";
  };
}
