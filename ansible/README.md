# Ansible

Run from `ansible/` in a `devel` checkout. Use the full `ansible` package for
`community.general`. Install [Galaxy roles](requirements.yaml) into the default
`~/.ansible/roles` with `ansible-galaxy role install -r requirements.yaml` before
running GPD or checking both playbooks.

[Inventory](inventory.yaml) determines **where each playbook runs**.

- **Atlas** — `ansible-playbook atlas.yaml` connects over SSH as `root@atlas`.
  Verify host identity and access with a key in [the playbook](atlas.yaml)
  before applying. The `ssh` tasks replace root’s `authorized_keys`.
  [Home Manager](../nix/home/hosts/atlas.nix) owns the user’s file.
  Review task selection explicitly. Tags were not designed for `--skip-tags`.
- **GPD Win Max 2** — run `ansible-playbook gpd.yaml --ask-become-pass`
  **on the laptop** as `agentydragon`. The local connection modifies the
  machine running Ansible, regardless of its hostname.

## Host prerequisites

- For Atlas Nebula, the controller reads certificates from `secrets/nebula/`.
  [Decryption](roles/nebula/tasks/main.yml) runs **on Atlas** with its SSH
  host key. The encrypted `atlas.sops.key` must be readable there at the path
  derived from the controller’s `playbook_dir` in [atlas.yaml](atlas.yaml).
- For a target checkout, verify Git host keys and register the target’s public
  key with the relevant forges. Use `~/code/ducktape` on `devel`.
  Follow [standalone Home Manager setup](../nix/README.md#standalone-home-manager-configs-atlas-nixos-vm-claude-web)
  for Atlas (`--impure` for nixGL). GPD still uses [`legacy_gui`](TODO.md).
