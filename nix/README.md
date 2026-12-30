# Nix Configuration

NixOS and home-manager configurations. The flake is at the repo root (`flake.nix`).

## Directory Structure

```
nix/
├── nixos/         # NixOS system configurations
│   ├── modules/   # Shared NixOS modules
│   └── hosts/     # Per-host system config
├── home/          # home-manager user configurations
│   ├── home.nix   # Shared home-manager config
│   ├── hosts/     # Per-host home config
│   ├── modules/   # Shared Home Manager modules
│   ├── programs/  # Reusable Home Manager program modules
│   └── skills.nix # Shared AI-tool skill deployment helper
├── docs/          # Maintained Nix notes
├── droid/         # Android (phone) configurations — see droid/README.md
├── flake/         # Flake output composition
│   ├── artifact-checks.nix
│   ├── devtools.nix
│   └── packages.nix
├── packages/      # Custom Nix packages
├── lib/           # Shared Nix helpers
└── TODO.md        # Future improvements
```

## Maintained Nix Notes

- [Telegram Desktop poll timer crash](docs/telegram_poll_timer.md): historical
  crash evidence and the current locked source status.
- [Retired workstation features](docs/workstation_retired_features.md): removed
  features and what to consider before restoring them.
- [Private Gaffer artifacts](docs/private_flake_inputs.md): `gaffer-private` is
  not a flake input; its binaries are pinned store closures from a private
  cache.

## Usage

All commands run from `~/code/ducktape/`.

### NixOS Hosts (iguana, rugged, wyrm2)

These hosts inline home-manager through the NixOS system configuration, so a
single `nixos-rebuild` applies both system and user config.

```bash
# System + inline home-manager configuration (requires sudo)
sudo nixos-rebuild switch --flake ~/code/ducktape#<hostname>
```

### Standalone Home-Manager Configs (atlas, nixos-vm, claude-web)

These are the current standalone `homeConfigurations` exposed by the flake:

```bash
home-manager switch --flake ~/code/ducktape#nixos-vm
home-manager switch --impure --flake ~/code/ducktape#atlas
home-manager switch --impure --flake ~/code/ducktape#claude-web
```

Note: `atlas` needs `--impure` because it uses nixGL on a non-NixOS system.
`claude-web` needs `--impure` because it reads `home.username`/`home.homeDirectory`
from `$USER`/`$HOME` so the same profile works for whatever user the web container runs as.

### Phone (pixel6)

Different runtime (Android via nix-on-droid, not NixOS/home-manager) — see
[droid/README.md](droid/README.md) for prerequisites and bring-up.

## Available Hosts

### NixOS System Configs (`nixosConfigurations`)

| Host        | Type     | Description                                               |
| ----------- | -------- | --------------------------------------------------------- |
| `iguana`    | Physical | ThinkPad X1 Extreme                                       |
| `rugged`    | Physical | Dell Rugged 12 tablet                                     |
| `wyrm2`     | VM       | Dev workstation VM (Proxmox)                              |
| `gecko`     | VM       | Parked headless CLI-only VM for Claude Code / Codex       |
| `agent-box` | VM       | Parked headless multi-user VM for unattended Codex agents |
| `bootstrap` | VM/Image | Minimal bootstrap image                                   |

### Home-Manager Configs (`homeConfigurations`)

| Host         | OS        | Description                                                                                                                          |
| ------------ | --------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `atlas`      | Proxmox   | Proxmox VE host home config                                                                                                          |
| `nixos-vm`   | NixOS VM  | Simplified standalone HM config                                                                                                      |
| `claude-web` | Web (any) | Headless Claude Code web-session profile; installed by `web_setup.sh` (home-manager mode). Reads `$USER`/`$HOME` → needs `--impure`. |

### Phone Configs (`nixOnDroidConfigurations`)

| Host     | OS      | Description                                     |
| -------- | ------- | ----------------------------------------------- |
| `pixel6` | Android | Phone, via nix-on-droid — see `droid/README.md` |

## Compatibility

Covers these configs, `ansible/`, and everything installed from `artifact-pins.json`, such as `claude-hook` and the
`agentplane` CLI.

- **Runs:** the hosts above, the Ansible hosts, and Claude Code web sessions.
- **Cut:** 7 days after the new version's pin or config lands on `devel`. A host not switched since may break until
  it is switched.

## Common Commands

```bash
# Test NixOS host build without applying
sudo nixos-rebuild build --flake ~/code/ducktape#<hostname>

# Test standalone home-manager config without applying
home-manager build --flake ~/code/ducktape#nixos-vm
home-manager build --impure --flake ~/code/ducktape#atlas

# Apply a NixOS host directly from GitHub (system + inline HM)
sudo nixos-rebuild switch --flake github:agentydragon/ducktape?ref=devel#<hostname>

# Apply a standalone home-manager config directly from GitHub
home-manager switch --flake github:agentydragon/ducktape?ref=devel#nixos-vm
home-manager switch --impure --flake github:agentydragon/ducktape?ref=devel#atlas

# Apply the phone config directly from GitHub (nix-on-droid)
# (no --impure: the nix-on-droid CLI injects it itself when --flake is given)
nix-on-droid switch --flake github:agentydragon/ducktape?ref=devel#pixel6

# List standalone home-manager generations
home-manager generations

# Roll back a standalone home-manager config
home-manager rollback
```
