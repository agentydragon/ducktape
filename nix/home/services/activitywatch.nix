{
  config,
  lib,
  pkgs,
  enableGui,
  ducktapePackages,
  ...
}:
let
  cfg = config.ducktape.activitywatch;
  toTOML = (pkgs.formats.toml { }).generate;
  serverUnit = "activitywatch-server.service";
  systemctl = "${pkgs.systemd}/bin/systemctl --user";
  probeBuckets = ''
    ${pkgs.curl}/bin/curl -q --noproxy '*' --silent --max-time 2 --output /dev/null \
      --write-out '%{http_code}' http://127.0.0.1:${toString cfg.sync.localPort}/api/0/buckets/
  '';
  serverReadyScript = pkgs.writeShellScript "activitywatch-server-ready" ''
    set -eu

    for _ in $(${pkgs.coreutils}/bin/seq 1 30); do
      if status=$(${probeBuckets}) && [ "$status" = 200 ]; then
        exit 0
      fi
      ${pkgs.coreutils}/bin/sleep 1
    done

    echo "ActivityWatch server did not become ready on 127.0.0.1:${toString cfg.sync.localPort}" >&2
    exit 1
  '';
  serverHealthScript = pkgs.writeShellScript "activitywatch-server-health" ''
    set -eu

    ${systemctl} is-active --quiet ${serverUnit} || exit 0
    # aw-server-rust returns 503 on this route when the datastore lock is poisoned.
    # Connection errors and timeouts can also happen while a healthy server is busy.
    for attempt in 1 2; do
      if ! status=$(${probeBuckets}) || [ "$status" != 503 ]; then
        exit 0
      fi
      if [ "$attempt" = 1 ]; then
        ${pkgs.coreutils}/bin/sleep 5
      fi
    done

    # Use the filesystem where aw-server-rust stores SQLite and its journal.
    dataDir="''${XDG_DATA_HOME:-$HOME/.local/share}/activitywatch/aw-server-rust"
    space=$(${pkgs.coreutils}/bin/stat --file-system --format '%a %d %c' "$dataDir")
    read -r blocks inodes total_inodes <<< "$space"
    if [ "$blocks" = 0 ] || { [ "$total_inodes" != 0 ] && [ "$inodes" = 0 ]; }; then
      echo "<4>ActivityWatch bucket reads returned HTTP 503; waiting for free space in $dataDir" >&2
      exit 0
    fi

    echo "<4>ActivityWatch bucket reads repeatedly returned HTTP 503; recycling the server process" >&2
    # Let systemd's automatic restart bring back the server without an explicit
    # stop job.
    exec ${systemctl} kill --kill-whom=main --signal=SIGTERM ${serverUnit}
  '';
in
{
  options.ducktape.activitywatch = {
    sync = {
      enable = lib.mkEnableOption "local ActivityWatch capture plus an importer that pushes to the central server";

      interval = lib.mkOption {
        type = lib.types.str;
        default = "5min";
        description = "systemd timer interval between importer runs.";
      };

      reconciliationLookbackSeconds = lib.mkOption {
        type = lib.types.ints.positive;
        default = 3600;
        description = "Recent destination history to reconcile on each importer run.";
      };

      localPort = lib.mkOption {
        type = lib.types.port;
        default = 5600;
        description = "Local aw-server port used by watchers and the importer's source read.";
      };

      dest = {
        url = lib.mkOption {
          type = lib.types.str;
          default = "https://activitywatch-write.allegedly.works";
          description = "Base URL of the central aw-server's bearer-gated write route that the importer (aw-importer) pushes into.";
        };

        device = lib.mkOption {
          type = lib.types.str;
          description = "Provenance id this host's buckets are namespaced under on the central server (`<device>::<bucket>`).";
        };

        tokenSopsFile = lib.mkOption {
          type = lib.types.path;
          default = ../../../cluster/cdk8s/activitywatch/activitywatch-write-token.sops.yaml;
          description = ''
            SOPS file holding the central write token under `stringData/token`.
            Decrypted to AW_DEST_TOKEN for the importer. The default is the shared
            dual-recipient Secret (cluster + desktops).
          '';
        };
      };
    };
  };

  config = lib.mkIf enableGui (
    lib.mkMerge [
      {
        # aw-server (from the activitywatch bundle) runs headlessly under systemd;
        # awatcher owns window+AFK capture, the importer ships the buckets onward.
        home.packages = [ pkgs.activitywatch ];
      }

      (lib.mkIf cfg.sync.enable {
        # Window/AFK capture: awatcher (https://github.com/2e3s/awatcher) instead of
        # the stock aw-watcher-window/afk. The stock xlib watcher can't see windows on
        # GNOME/Wayland — Mutter doesn't maintain _NET_ACTIVE_WINDOW, and every other
        # out-of-process path is closed there (wlr-foreign-toplevel, Shell.Eval,
        # Introspect.GetWindows). awatcher reads focus via the focused-window-d-bus
        # GNOME Shell extension on GNOME, wlr-foreign-toplevel on wlroots, or xlib on
        # X11. It writes the same aw-watcher-window_<host>/aw-watcher-afk_<host>
        # buckets the stock watchers did, so what the importer ships onward is
        # unchanged. See cluster/docs/activitywatch/gnome-wayland-capture.md.
        home.packages = [ pkgs.awatcher ];

        # GNOME hosts need the in-shell extension that exports focus on the session
        # bus (awatcher polls it). Inert on wlroots/X11 hosts, where awatcher uses
        # the native protocol. Auto-added wherever gnome-shell is enabled.
        programs.gnome-shell.extensions = lib.optional config.programs.gnome-shell.enable {
          package = pkgs.gnomeExtensions.focused-window-d-bus;
        };

        systemd.user.services.awatcher = {
          Unit = {
            Description = "awatcher — ActivityWatch window/AFK watcher";
            Requires = [ "activitywatch-server.service" ];
            After = [
              "activitywatch-server.service"
              "graphical-session.target"
            ];
            PartOf = [ "graphical-session.target" ];
          };
          Service = {
            # The local server also pulls this unit in on start, even if no one is logged in graphically.
            ExecCondition = "${pkgs.systemd}/bin/systemctl --user --quiet is-active graphical-session.target";
            ExecStart = "${pkgs.awatcher}/bin/awatcher";
            # awatcher exits 0 (not a failure) when the focused-window-d-bus extension
            # isn't loaded yet (e.g. shell started before the install).
            # Restart=always retries until it is available; awatcher runs indefinitely
            # once wired.
            Restart = "always";
            RestartSec = 5;
          };
          Install = {
            # Requires stops the watcher when the server stops. Want it again when the server starts.
            WantedBy = [
              "graphical-session.target"
              "activitywatch-server.service"
            ];
          };
        };

        systemd.user.services.aw-watcher-tmux = {
          Unit = {
            Description = "ActivityWatch tmux session activity watcher";
            Requires = [ "activitywatch-server.service" ];
            After = [ "activitywatch-server.service" ];
          };
          Service = {
            ExecStart = lib.getExe ducktapePackages.aw-watcher-tmux;
            # Match tmux's user-runtime socket location (e.g.
            # /run/user/1001/tmux-1001/default) rather than its /tmp fallback.
            Environment = "TMUX_TMPDIR=%t";
            Restart = "on-failure";
            RestartSec = 5;
          };
          Install.WantedBy = [
            "default.target"
            "activitywatch-server.service"
          ];
        };

        xdg.configFile."activitywatch/aw-client/aw-client.toml".source = toTOML "aw-client.toml" {
          server = {
            hostname = "127.0.0.1";
            port = toString cfg.sync.localPort;
          };
        };

        systemd.user.services.activitywatch-server = {
          Unit.Description = "ActivityWatch server";
          Service = {
            ExecStart = "${pkgs.activitywatch}/bin/aw-server --host 127.0.0.1 --port ${toString cfg.sync.localPort}";
            ExecStartPost = serverReadyScript;
            Restart = "always";
            # Keep watchers running while the server recovers.
            RestartMode = "direct";
            RestartSec = 5;
            RestartSteps = 5;
            RestartMaxDelaySec = "5min";
            TimeoutStartSec = 45;
          };
          Install.WantedBy = [ "default.target" ];
        };

        systemd.user.services.activitywatch-server-health = {
          Unit.Description = "Recover ActivityWatch after datastore failure";
          Service = {
            Type = "oneshot";
            ExecStart = serverHealthScript;
            # A healthy run is silent. notice drops the manager's Starting/Finished lines, which were
            # ~1.5 MB/day of journal; failures (err/warning) and the script's <4> messages still log.
            LogLevelMax = "notice";
          };
        };

        systemd.user.timers.activitywatch-server-health = {
          Unit.Description = "Check local ActivityWatch datastore health";
          Timer = {
            OnActiveSec = "1min";
            OnUnitInactiveSec = "5min";
            AccuracySec = "5s";
          };
          Install.WantedBy = [ "timers.target" ];
        };

      })

      # Importer transport: read this host's local aw-server and fold its buckets
      # into the central one over the bearer-gated write route. Replaces the retired
      # aw-sync push.
      (lib.mkIf cfg.sync.enable (
        let
          importScript = pkgs.writeShellScript "activitywatch-import" ''
            set -eu
            export AW_DEST_TOKEN="$(cat ${config.sops.secrets.aw_dest_token.path})"
            exec ${lib.getExe ducktapePackages.aw-importer} \
              --source-url http://127.0.0.1:${toString cfg.sync.localPort} \
              --dest-url ${lib.escapeShellArg cfg.sync.dest.url} \
              --device ${lib.escapeShellArg cfg.sync.dest.device} \
              --lookback-seconds ${toString cfg.sync.reconciliationLookbackSeconds}
          '';
        in
        {
          sops.secrets.aw_dest_token = {
            sopsFile = cfg.sync.dest.tokenSopsFile;
            key = "stringData/token";
            mode = "0400";
          };

          systemd.user.services.activitywatch-import = {
            Unit = {
              Description = "Import local ActivityWatch buckets into the central server";
              Requires = [ "activitywatch-server.service" ];
              After = [ "activitywatch-server.service" ];
            };
            Service = {
              Type = "oneshot";
              ExecStart = importScript;
            };
          };

          systemd.user.timers.activitywatch-import = {
            Unit.Description = "Periodic ActivityWatch import into the central server";
            Timer = {
              OnBootSec = "2min";
              OnUnitActiveSec = cfg.sync.interval;
              Persistent = true;
              Unit = "activitywatch-import.service";
            };
            Install.WantedBy = [ "timers.target" ];
          };
        }
      ))
    ]
  );
}
