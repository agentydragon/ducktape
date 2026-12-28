{
  config,
  lib,
  ducktapePackages,
  ...
}:
let
  cfg = config.ducktape.dashboard;
  package = ducktapePackages.dashboard-desktop;
in
{
  options.ducktape.dashboard = {
    enable = lib.mkEnableOption "Personal dashboard CLI and GNOME indicators";

    apiUrl = lib.mkOption {
      type = lib.types.str;
      default = "https://dashboard.allegedly.works";
      description = "HTTPS base URL of the Dashboard API.";
    };

    oidcIssuer = lib.mkOption {
      type = lib.types.str;
      default = "https://auth.allegedly.works/application/o/dashboard-desktop/";
      description = "Authentik OIDC issuer used for Dashboard sign-in.";
    };

    oidcClientId = lib.mkOption {
      type = lib.types.str;
      default = "dashboard-desktop";
      description = "Public Authentik OIDC client ID registered for the desktop PKCE flow.";
    };
  };

  config = lib.mkIf cfg.enable {
    home.packages = [ package ];
    programs.gnome-shell.extensions = [ { inherit package; } ];

    dconf.settings = {
      "org/gnome/shell/extensions/dashboard" = {
        quota-panel-show-pace-unit = false;
        quota-popup-use-exhaustion-icon = true;
        quota-popup-show-reset-in = false;
        spend-panel-order = [
          "status"
          "balance"
          "pace-window"
          "pace"
          "sparkline"
        ];
        spend-panel-visible = [
          "pace"
          "sparkline"
        ];
        spend-pace-window = "7d";
        spend-pace-format = "offset";
        spend-sparkline-anchor-zero = true;
        spend-sparkline-show-leash = true;
        spend-sparkline-leash-color = "";
        spend-sparkline-history-days = "30";
      };
    };

    systemd.user.services.dashboard = {
      Unit = {
        Description = "Dashboard desktop client";
        After = [ "graphical-session.target" ];
        PartOf = [ "graphical-session.target" ];
      };
      Service = {
        Type = "simple";
        ExecStart = "${package}/bin/dashboard-daemon";
        Environment = [
          "DASHBOARD_API_URL=${cfg.apiUrl}"
          "DASHBOARD_OIDC_ISSUER=${cfg.oidcIssuer}"
          "DASHBOARD_OIDC_CLIENT_ID=${cfg.oidcClientId}"
          "PYTHONUNBUFFERED=1"
        ];
        UMask = "0077";
        NoNewPrivileges = true;
        Restart = "on-failure";
        RestartSec = 5;
      };
      Install.WantedBy = [ "graphical-session.target" ];
    };
  };
}
