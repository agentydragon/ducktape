# Per-machine SSH identity registered with GitLab. Named for Forgejo, where it was first
# registered; renaming moves the key path and its SOPS files.
# Decrypted from SOPS at home-manager activation time using ~/.ssh/id_ed25519.
{
  config,
  lib,
  ...
}:
let
  cfg = config.ducktape.forgejoSsh;
in
{
  options.ducktape.forgejoSsh.sopsFile = lib.mkOption {
    type = lib.types.path;
    description = "Path to the SOPS binary-encrypted Forgejo SSH private key.";
  };

  config = {
    sops.secrets.forgejo_ssh_key = {
      inherit (cfg) sopsFile;
      format = "binary";
      path = "${config.home.homeDirectory}/.ssh/agentydragon_forgejo_id_ed25519";
      mode = "0600";
    };

    # home-manager only writes ~/.ssh/config (and thus the settings block below) when
    # programs.ssh is enabled. Full home.nix hosts set this explicitly; slim profiles
    # may not — so default it on here, or this module's settings block is silently
    # dropped and git falls back to port 22 + the default
    # key (Permission denied). mkDefault lets home.nix's explicit value still win.
    programs.ssh.enable = lib.mkDefault true;
    # Silence the home-manager "default values will be removed" warning: the only ssh
    # config these slim agent profiles need is the settings block below; the system
    # /etc/ssh/ssh_config covers the rest.
    programs.ssh.enableDefaultConfig = lib.mkDefault false;

    programs.ssh.settings =
      lib.mapAttrs
        (host: port: {
          HostName = host;
          User = "git";
          Port = port;
          IdentityFile = "~/.ssh/agentydragon_forgejo_id_ed25519";
          IdentitiesOnly = true;
        })
        {
          "gitlab.allegedly.works" = 2223;
        };
  };
}
