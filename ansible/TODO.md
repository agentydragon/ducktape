# Ansible follow-ups

- Migrate GPD to Home Manager. Add a `gpd` flake output, port or retire
  [remaining GNOME extensions](roles/legacy_gui/meta/main.yml) and
  [Syncthing autostart](roles/legacy_gui/tasks/syncthing_autostart.yml).
  After activation, remove the last [caller](gpd.yaml) and `roles/legacy_gui/`.
- Replace deprecated `apt_repository` in [Element cleanup](roles/gui/tasks/main.yml)
  before ansible-core 2.25. Preserve removal of the legacy apt source and keyring.
- Set the VM hostname instead of relying on its IP. Document host-specific
  `gh` and `glab` authentication for new machines.
- Remove stale libsecret entries matching `service=ansible-vault account=ducktape`.
