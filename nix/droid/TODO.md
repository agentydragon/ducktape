# Phone TODO

## ActivityWatch

- [ ] Restore a reliable `nix-on-droid switch` path, then build the phone ActivityWatch importer. The current switch fails because Android SELinux denies Nix PTY terminal-attributes ioctl; confirmed evidence and repair options are in [the bring-up investigation](debug/nix_on_droid_495_pty.md).
- [ ] Import phone events from aw-android local server to the cluster bearer-gated write route, preserving desktop importer idempotence and provenance. Add a phone age key as recipient of the write-token SOPS file, and schedule imports through Termux:Boot and `termux-job-scheduler`.

## SSH

- [ ] Verify key-only SSH from the phone to mesh machines such as `wyrm2`; confirm the phone client/key path and host-side Nebula/firewall policy.
- [ ] Decide whether emergency SSH back to the phone has a real use case. If so, test Termux/OpenSSH keys and background-execution behavior before enabling a listener.
