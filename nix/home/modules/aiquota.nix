# AI quota tracker — CLI + GNOME Shell extension.
{
  config,
  lib,
  ducktapePackages,
  ...
}:
let
  cfg = config.ducktape.aiquota;
in
{
  options.ducktape.aiquota = {
    enable = lib.mkEnableOption "aiquota AI quota tracker";

    remoteApi = {
      enable = lib.mkEnableOption "the in-cluster aiquota API";
      url = lib.mkOption {
        type = lib.types.str;
        default = "https://aiquota.allegedly.works";
        description = "URL of the bearer-authenticated in-cluster aiquota API.";
      };
      sopsFile = lib.mkOption {
        type = lib.types.path;
        default = ../../../cluster/k8s/aiquota/aiquota-api-bearer.sops.yaml;
        description = "SOPS file containing the aiquota API bearer token.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    home.packages = lib.mkIf (!config.programs.gnome-shell.enable) [ ducktapePackages.aiquota ];

    programs.gnome-shell.extensions = [
      { package = ducktapePackages.aiquota; }
    ];

    dconf.settings."org/gnome/shell/extensions/aiquota" = {
      panel-show-pace-unit = false;
      popup-use-exhaustion-icon = true;
      popup-show-reset-in = false;
    };

    sops.secrets.aiquota_api_bearer = lib.mkIf cfg.remoteApi.enable {
      sopsFile = cfg.remoteApi.sopsFile;
      key = "stringData/bearer-token";
    };

    sops.templates."aiquota-config.toml" = lib.mkIf cfg.remoteApi.enable {
      path = "${config.xdg.configHome}/aiquota/config.toml";
      mode = "0600";
      content = ''
        [remote_api]
        url = "${cfg.remoteApi.url}"
        bearer_token = "${config.sops.placeholder.aiquota_api_bearer}"
      '';
    };

    systemd.user.services.aiquota-remote-api = lib.mkIf cfg.remoteApi.enable {
      Unit = {
        Description = "AIQuota live desktop view";
        After = [
          "sops-nix.service"
          "graphical-session.target"
        ];
        Requires = [ "sops-nix.service" ];
        PartOf = [ "graphical-session.target" ];
      };
      Service = {
        Type = "simple";
        ExecStart = "${ducktapePackages.aiquota}/bin/aiquota-desktop-daemon";
        UMask = "0077";
        NoNewPrivileges = true;
        Restart = "on-failure";
        RestartSec = 5;
      };
      Install.WantedBy = [ "graphical-session.target" ];
    };
  };
}
