# Persistent Nix store experiment

Parked. [This Pod](pod.yaml) mounts separate `local-path-ovh` claims for
`/nix` and home/workspace. A fresh store volume hides the image's Nix closure.
Check startup before testing whether the Ducktape devshell in
`/workspace/ducktape` survives Pod replacement.

The [image-backed variant](../codex-nix-image-pod/README.md) keeps the
closure visible. The [non-root variant](../codex-nix-pvc-uid-pod/README.md)
seeds a writable store at startup.
