# OpenClaw image

`gateway.nix` builds the stable OpenClaw gateway from nix-openclaw's pinned
npm-package and source metadata, then applies the downstream dist patch and
install fixups described there.
[`default.nix`](default.nix) packages the gateway with the proxy preload,
Matrix and Brave runtime plugins, and the command-line toolset for the
[parked public-coder agent](../cluster/parked/public-coder-agent/README.md#resuming).
The archive still has the old Forgejo image name. Follow the revival
instructions before publishing it.

Build `nix build .#openclaw-image` on each update. The pinned nix-openclaw
revision determines release and npm lock. [Bump checks](AGENTS.md#version-bumps)
cover the dist patch and installed output.

## Diagnostics

- [2026.8.1 state migration](debug/2026_8_1_recovery/README.md) for restored legacy databases.
- [Heap retention](debug/2026_09_session_store_copy_leak.md) for V8 exit 134.
- [State database I/O](debug/2026_09_state_db_io.md) for missed health checks and verifier costs.
