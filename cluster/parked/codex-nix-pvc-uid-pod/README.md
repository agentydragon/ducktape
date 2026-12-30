# Non-root Nix store experiment

Parked. Despite the directory name, only home and workspace used a PVC.
The [init container](scripts/seed-nix.sh) copied the upstream image's
`/nix` into a disk-backed `emptyDir` at `/nix-pvc` and gave it to UID/GID 1000. The [main container](pod.yaml) mounted it at `/nix` with the
[missing user and group entries](configmap.yaml) supplied by ConfigMap.
This avoided node affinity for the store at the cost of a cold start on
every Pod replacement.

## Live result

On 2026-06-29, node-local seeding took ~36 s of a ~77 s cold start
(20 GiB ephemeral request, 80 GiB limit). SeaweedFS had copied only a few
MiB in several minutes. As `1000:1000`, direnv with nix-direnv and
`use flake` ran GNU Hello. The former `codex-pod.allegedly.works` SSH
ProxyCommand reached [loopback sshd](scripts/start-sshd.sh) via
`kubectl exec` with Nix on the session path.

## Secret bootstrap

Only the root init container mounted the Secret. It copied the old
`agent-box-codex-user` key to persistent `/home/codex/.ssh/id_ed25519`
as `1000:1000` mode `0600`. The public key matched. Removing the Secret
would leave that copy in home. The [Kustomization](kustomization.yaml)
includes ciphertext and needs SOPS decryption before apply.

## Before reuse

- Replace the [retired SeaweedFS class](../../AGENTS.md#storage-selection)
  on the [home claim](pvc.yaml). Provision fresh approved credentials.
- The [later custom image](../../../x/codex_pod_image/default.nix) baked in
  [Home Manager files](../../../x/codex_pod_image/home.nix) and took secrets
  at runtime. It left in-Pod sops-nix activation without user systemd
  unverified. See [retirement and revival blockers](../../../x/codex_pod_image/deploy/README.md).
