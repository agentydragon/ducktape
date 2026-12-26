# Image-backed Nix store experiment

Parked. The [Pod](pod.yaml) starts via `/root/.nix-profile/bin/nix`.
Keeping the image's `/nix` visible avoids the [empty PVC problem](../codex-nix-pod/README.md).
Extra devshell paths disappear on Pod replacement.

A failed restart corrupted the Nix tarball/Git cache in persistent home,
causing a crash loop. Keep `XDG_CACHE_HOME=/tmp/xdg-cache` even though each
new Pod starts cold. Replace the [home claim's](pvc.yaml) retired
[SeaweedFS class](../../AGENTS.md#storage-selection) before reuse.

The root-oriented image triggered restricted Pod Security warnings.
See the [non-root experiment](../codex-nix-pvc-uid-pod/README.md).
