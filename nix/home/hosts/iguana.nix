# iguana (ThinkPad X1 Extreme) host-specific home-manager configuration
#
# To apply: sudo nixos-rebuild switch --flake ~/code/ducktape#iguana
{
  ducktapePackages,
  ...
}:
{
  imports = [
    ../home.nix
    ../modules/atlas-inference.nix
    ../modules/forgejo-ssh.nix
    ../modules/github-ssh.nix
    ../modules/karere.nix
    ../modules/kubeconfig.nix
    ../modules/talosconfig.nix
  ];

  ducktape.codex.chatgptPackage = ducktapePackages.chatgpt;

  ducktape.sessionBackup = {
    enable = true;
    host = "iguana";
  };

  ducktape.atlasInference.machine = "iguana";

  ducktape.forgejoSsh.sopsFile = ../../../ssh_keys/iguana-forgejo.sops.key;
  ducktape.githubSsh.sopsFile = ../../../ssh_keys/iguana-github.sops.key;

  ducktape.attic = {
    enable = true;
    sopsFile = ../../../secrets/hosts/iguana-attic.yaml;
  };

  home.packages = [
    ducktapePackages.claude-desktop
  ];

  # ActivityWatch capture + import into the central server. The importer folds this
  # host's buckets into iguana::<bucket> over the bearer-gated write route, using the
  # shared dual-recipient write token the cluster write-proxy checks.
  ducktape.activitywatch.sync = {
    enable = true;
    dest.device = "iguana";
  };

  home.stateVersion = "24.11";
}
