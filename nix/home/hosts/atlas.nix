# Atlas host-specific home-manager configuration
# Proxmox VE host with desktop environment
#
# To apply: home-manager switch --flake ~/code/ducktape#atlas --impure
# (--impure needed for nixGL on non-NixOS systems)
_:
let
  keys = import ../../ssh-keys.nix;
in
{
  imports = [
    ../home.nix
    ../modules/atlas-inference.nix
    ../modules/forgejo-ssh.nix
    ../modules/github-ssh.nix
    ../modules/kubeconfig.nix
    ../modules/talosconfig.nix
  ];

  ducktape.atlasInference.machine = "atlas";

  ducktape.forgejoSsh.sopsFile = ../../../ssh_keys/atlas-forgejo.sops.key;
  ducktape.githubSsh.sopsFile = ../../../ssh_keys/atlas-github.sops.key;

  ducktape.attic = {
    enable = true;
    sopsFile = ../../../secrets/hosts/atlas-attic.yaml;
  };

  # Atlas runs on Proxmox VE (Debian-based), not NixOS — no users.users.*.openssh module.
  # home-manager has no authorized_keys option (nix-community/home-manager#4327).
  # home.file creates as 0444 which satisfies sshd (requires not group/world-writable).
  # atlasMcpAgentydragon: ssh-mcp's (cluster/k8s/ssh-mcp) dedicated key for this account.
  home.file.".ssh/authorized_keys".text = with keys; ''
    ${atlas}
    ${wyrm2}
    ${rugged}
    ${atlasMcpAgentydragon}
  '';

  ducktape.aiquota.enable = true;
  ducktape.aiquota.remoteApi.enable = true;
  ducktape.plaidSpend.enable = true;

  # ActivityWatch capture + import into the central server. The importer folds this
  # host's buckets into atlas::<bucket> over the bearer-gated write route, using the
  # shared dual-recipient write token the cluster write-proxy checks.
  ducktape.activitywatch.sync = {
    enable = true;
    dest.device = "atlas";
  };

  # Atlas-specific configuration (Proxmox host with GUI)
  home.stateVersion = "24.05";

}
