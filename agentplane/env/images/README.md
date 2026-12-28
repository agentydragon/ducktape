# Environment images

## VM guest mount contracts

[`vm_guest_contract.json`](vm_guest_contract.json) records the KubeVirt disk serials and guest
mount paths shared by the NixOS guest and the rendered VM template. The Nix module uses it to build
the evaluated `fileSystems` table, and a NixOS assertion checks those mounts against the contract.

The executable erofs disk keeps the KubeVirt serial `agentplane-runner` and mounts at
`/run/agentplane/environment`. The config disk contains `environment-runtime.json` and
`environment-runtime.env`; the launch disk mounts at `/run/agentplane/sandbox`. The Runtime TLS
Secret stays behind a root-only private virtiofs directory, with the public Runtime path exposed as
a symlink. The trust-manager bundle mounts separately as public trust data.

## Release and image inputs

Bazel builds the runner disk image (`//agentplane/env/images:disk_image`) from source at the same commit
as the runner. The VM guest does not embed the runner: the image packs it, the executor companion
and the `agentplane` command into a read-only erofs (`disk/runner.img`) that the `environment-vm` template
attaches beside the guest; the same image also carries them as plain files under `bin/`, which the
runner Pod templates mount at `/run/agentplane/environment` and start the runner and companion from, so
the Pod's tools image (`image.nix`) holds neither. The k3s fixture mounts the same image. A runner,
companion or CLI change therefore republishes the runner disk image but not the `runner` tools
image. The `agentplane-cli` artifact pin still feeds the Action sandbox images, which rebuild on
any pin bump.

### Removing the writable Runtime claim

Publish the runner disk and the NixOS guest before switching templates. Verify the image
references in the rendered workloads. The new runner ignores an old `runtime_dir` setting.
Older runners require that setting, and older guests require the `runtime` virtiofs tag at
`/runtime` during boot. Pod ConfigMaps keep the setting while an older runner can restart
in place. The setting does not create a claim or mount. Once all such Pods are gone, stop
rendering it and reserve Configuration field 19 and its name.

Before resuming existing environments, check the saved template and its image pins against
the mounted configuration. Check that the controller and template schema accept only the
intended state and workspace bindings. Verify that both claims keep their UIDs across a
replacement and that a Session can continue. Inventory old claims and their contents before
any cleanup. Removing a mount does not authorize deleting a claim.

To roll back, restore the previous template schema, controller bindings, mounts and settings
before using an older runner or guest. Verify the original claim identities and Runtime
readiness after reconciliation.

## KubeVirt VM workspace disk

The guest declares `/state/workspaces` in NixOS `fileSystems` as ext4 with `autoFormat`:
`systemd-makefs` creates the filesystem when `blkid` finds no signature and skips any disk that
has one, so a disk holding data but no recognized signature is formatted too
([why that is accepted](../../controlplane/environments/docs/vm_environments.md#guest-and-storage)).

`systemd.tmpfiles` owns the mounted workspace directory's `agent:agent` ownership, setgid mode and
default ACL. Before Environment Runtime starts, a separate service runs as `agent` and moves an
existing `/state/workspaces/.home` to `/state/home`, or creates the canonical home with mode `0700`.
The state PVC is mounted before this move, and a collision fails closed without merging either tree.

## Ducktape development image

`nix build .#environment-tools-image` builds the `environment-tools` container every staging Pod Environment
runs. It reuses this runner, both harnesses, and the Environment substrate, adding `preCommitPackages`
and `repoBuildClients` from the shared flake tool definitions, plus the repo-configured Gazelle.
This includes `bb`, `bbr`, Bazelisk, pre-commit and the pinned formatters without duplicating their
package/version list.
Tools arrive without changing the runner executable or the internal service-account and
network-policy identities, so it stays the environment's one Pod execution environment.

`nix build .#checks.x86_64-linux.environment-tools` exercises representative repository
hooks in a sandboxed Nix derivation, using the exact tool closure included in the image. The
image workflow runs that check and a thin non-root container smoke test for the assembled
filesystem, entrypoint and tool availability. These prove local tooling, not authenticated BuildBuddy execution;
a deployed Environment must separately prove the normal proxy/CA/credential route for `bbr`.
No credentials are embedded in the image. The staging container workflow is BuildBuddy-hosted
builds, not a local Bazel client with remote actions. Local Bazel execution is deferred until
VM-backed environments; package availability does not imply permission to run it. Adding tools
does not itself establish a tool memory boundary. Isolated Codex execution is configured separately
([executor lifecycle and scope](../runtime/execution/docs/codex_executor.md)). See the
[BuildBuddy execution policy and validation](../../egress/docs/buildbuddy_remote_auth.md#validation-and-execution-policy).
