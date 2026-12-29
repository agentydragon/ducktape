# Environment storage layouts

An Environment can retain data across Pod or VM replacements. Ownership does not make
the contents portable: a directory tree, a disk image file, and a filesystem on a block device
require different attachments. Changing the workload kind must preserve both the runner's native
state and the workspace, or refuse the change before starting an incompatible workload.

## Roles, layouts and attachments

Each Environment names two [Volumes](../internal/service/SPEC.md#independent-volumes). The HarnessStore holds runner
journals, native harness persistence and the Session records a successor Environment needs. The workspace holds the
agent's working files. Both outlive the Environment and can move to another one.

A Volume's `layout` declares its contents, separately from the claim's StorageClass and `volumeMode`:

| Layout            | PVC mode     | Contents                                                            | Pod attachment                                                | VM attachment       |
| ----------------- | ------------ | ------------------------------------------------------------------- | ------------------------------------------------------------- | ------------------- |
| `DirectoryTree`   | `Filesystem` | Ordinary files and directories                                      | Volume mount                                                  | virtiofs filesystem |
| `RawDiskImage`    | `Filesystem` | Raw `disk.img`, containing ext4 directly, without a partition table | Unsupported; conversion required                              | Virtual disk        |
| `BlockFilesystem` | `Block`      | ext4 directly on the device, without a partition table              | Unsupported; explicit mounting support or conversion required | Virtual disk        |

`DirectoryTree` has no `filesystem` member: the provisioner owns its backing filesystem.
`RawDiskImage` and `BlockFilesystem` require `filesystem: ext4`; other filesystems and partition
layouts are not supported.

The HarnessStore is a `DirectoryTree`: a Pod mounts it and a VM gets it through virtiofs, at `/state`. A Pod's workspace
is a `DirectoryTree` and a VM's is a `BlockFilesystem`. The service checks this at creation, and the controller checks each
Volume's claim UID and mode before a start. A foreign, deleting or replaced claim blocks the start without replacing it.
A block StorageClass alone does not enable another HarnessStore layout.

Kubernetes presents a `Filesystem` claim as a mounted directory and a `Block` claim as a device.
For a filesystem PVC attached as a KubeVirt disk, KubeVirt creates or opens a raw file named
`disk.img`. A Pod mounting that PVC ordinarily sees the image file, not the files inside it.
See [Kubernetes volume modes](https://kubernetes.io/docs/concepts/storage/persistent-volumes/#volume-mode)
and [KubeVirt PVC disks](https://kubevirt.io/user-guide/storage/disks_and_volumes/#persistentvolumeclaim).

## Agent paths

All three backends mount the workspace inside `/state` at `/state/workspaces`.
The [isolated Pod executor](../../../../cluster/cdk8s/agentplane/environment_pod.py)
mounts the workspace there without mounting the state claim.

| Backend                                                        | Harness `HOME`                   | `/tmp`                        |
| -------------------------------------------------------------- | -------------------------------- | ----------------------------- |
| [Pod](../../../../cluster/cdk8s/agentplane/environment_pod.py) | `/home/runner`, 5 GiB `emptyDir` | 20 GiB `emptyDir` on the node |
| [KubeVirt](../../../env/images/vm.nix)                         | `/state/home`                    | 1 GiB tmpfs                   |

See [guest mounts](../../../env/images/README.md#vm-guest-mount-contracts) and
[guest harness settings](../../../../cluster/cdk8s/agentplane/environment_guest.py).
[Launch presets](../../../../cluster/cdk8s/agentplane/app_settings.py) default to a Session
directory under the workspace. [Runtime](../../../env/runtime/internal/workspace/workspace.go)
rejects working directories outside the configured root, including retained paths after a move.

## Retained volume identity

A Volume's record fixes its layout and pins its claim's UID. A claim of the same name with another UID is not the old
volume. Neither the workload kind nor a StorageClass or `volumeMode` edit converts existing contents.

A node-local volume keeps its node affinity when its workload stops. Both Volumes must use portable storage for a workload
to move; raw block mode alone does not remove node affinity.

The recorded layout is a provisioning contract, not a claim that formatting or mounting has
succeeded. Guest initialization checks the declared filesystem before using a disk; the controller
does not inspect or repair filesystems through the Kubernetes API.

## Formatting and conversion

The VM guest mounts the disk with NixOS `fileSystems.*.autoFormat`: it formats a disk as ext4 only
when `blkid` finds no signature and leaves a recognized filesystem alone, so an ext4 formatted on
an earlier boot or by an earlier guest keeps its contents. Existing data is never reformatted
merely because the desired layout changes.

Conversion is an accepted option for much later, tracked separately.
It does not gate workspace ownership; incompatible changes are rejected until
a converter exists. A fresh Environment can use new matching claims without converting an existing
Environment's data. Resetting an existing Environment requires the operator to accept its exact data loss;
the controller never deletes mismatched retained data automatically. A future conversion must:

- Require a suspended Environment, with every old writer terminated before mounting either volume.
- Allocate a destination with an explicit layout, preserving files, ownership, permissions, links
  and any filesystem metadata the source data needs.
- Verify the copied data and the destination's native mount before switching the recorded binding.
- Survive interruption without selecting a partial destination or losing the source.
- Keep the source until its cleanup is explicitly authorized; account for both volumes in quota.

Conversion is separate from first-use formatting and from runner-internal journal schema changes.
Using the same ext4 filesystem type in two layouts does not remove the need for conversion.
