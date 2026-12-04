{ pkgs, ... }:

let
  guard = pkgs.writeShellScript "buildbuddy-work-disk-headroom" (builtins.readFile ./guard.sh);
  # The nested VM suite declares EstimatedFreeDiskBytes=30GB, parsed by BuildBuddy as GiB.
  budget = "/buildbuddy ${toString (30 * 1024 * 1024 * 1024)}";
  unit = "buildbuddy-executor.service";
in
{
  systemd.services.buildbuddy-executor.serviceConfig = {
    ExecStartPre = "${guard} wait ${budget}";
    # Admission can wait for cleanup while node-exporter continues serving disk metrics.
    TimeoutStartSec = "infinity";
  };

  systemd.services.buildbuddy-disk-pressure-drain = {
    description = "Drain the BuildBuddy executor when its shared work disk is low";
    path = [ pkgs.coreutils ];
    unitConfig.RequiresMountsFor = "/buildbuddy";
    serviceConfig = {
      Type = "oneshot";
      ExecCondition = [
        "${pkgs.systemd}/bin/systemctl is-active --quiet ${unit}"
        "${guard} pressured ${budget}"
      ];
      # Reuse the executor's graceful ExecStop. A pending shutdown or operator stop takes precedence.
      ExecStart = "${pkgs.systemd}/bin/systemctl --no-block --job-mode=fail try-restart ${unit}";
    };
  };

  systemd.timers.buildbuddy-disk-pressure-drain = {
    wantedBy = [ "timers.target" ];
    timerConfig = {
      OnBootSec = "15s";
      OnUnitInactiveSec = "15s";
      AccuracySec = "1s";
    };
  };
}
