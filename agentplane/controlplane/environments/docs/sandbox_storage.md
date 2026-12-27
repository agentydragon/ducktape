# Sandbox storage layouts

A Sandbox owns its retained data independently of its current Pod or VM. Ownership does not make
the contents portable: a directory tree, a disk image file, and a filesystem on a block device
require different attachments. Changing the workload kind must preserve both the runner's native
state and the workspace, or refuse the change before starting an incompatible workload.

## Roles, layouts and attachments

`stateVolume` holds runner journals, native harness persistence and the Session records a
successor Environment needs; a HarnessStore Volume can fill it and move between Environments.
`runtimeVolume` holds the Runtime's own records and, for Firecracker, the launcher's checkpoints.
KubeVirt and Firecracker require this Sandbox-owned claim. A native Pod can omit `runtimeVolume`
and the corresponding mounts when its Runtime needs no retained storage. The controller then skips
the claim through launch, suspension and final quiesce. Removing the declaration leaves a previous
claim and its UID binding intact. Redeclaring it reuses the same claim after validation.
`workspaceVolume` holds the agent's working files independently
of that state. The Sandbox owns each of these PVCs that it created; stopping or replacing an
incarnation never deletes them. Deleting the Sandbox removes its owned PVCs after quiesce.

`workspaceVolume.layout` declares the contents, separately from the claim's StorageClass and
`volumeMode`:

| Layout            | PVC mode     | Contents                                                            | Pod attachment                                                | VM attachment       |
| ----------------- | ------------ | ------------------------------------------------------------------- | ------------------------------------------------------------- | ------------------- |
| `DirectoryTree`   | `Filesystem` | Ordinary files and directories                                      | Volume mount                                                  | virtiofs filesystem |
| `RawDiskImage`    | `Filesystem` | Raw `disk.img`, containing ext4 directly, without a partition table | Unsupported; conversion required                              | Virtual disk        |
| `BlockFilesystem` | `Block`      | ext4 directly on the device, without a partition table              | Unsupported; explicit mounting support or conversion required | Virtual disk        |

`DirectoryTree` has no `filesystem` member: the provisioner owns its backing filesystem.
`RawDiskImage` and `BlockFilesystem` require `filesystem: ext4`; other filesystems and partition
layouts are not supported. Unknown or inconsistent declarations are rejected. The template's
workload must attach the named volume in the way the layout permits. Pod containers mount its
name explicitly. VM disk layouts require a disk device of that name; for `DirectoryTree` the
controller adds a virtiofs filesystem. The guest must mount the corresponding disk or virtiofs tag:
the checked-in runner guest currently expects a disk workspace, so a VM directory-tree workspace
also needs suitable guest configuration before activation.

Declared state and Runtime volumes require an explicit `layout: {type: DirectoryTree}` on a
`Filesystem` claim, or an ext4 `RawDiskImage` for Firecracker: a Pod mounts each PVC and a VM
mounts them through virtiofs at `/state` and `/runtime`. The controller records the layout on each
PVC and pins its name, UID and layout in `Sandbox.status.volumes.{state,runtime}` before attaching
it.

A foreign or deleting PVC, a non-filesystem claim, a missing or invalid creation record, or a
changed PVC UID blocks workload start without replacing the claim. An unrecorded owned PVC is
not adopted or rewritten. These records make later explicit layout changes fail closed; they do
not convert or inspect volume contents. A block StorageClass alone does not enable another state
layout.

Kubernetes presents a `Filesystem` claim as a mounted directory and a `Block` claim as a device.
For a filesystem PVC attached as a KubeVirt disk, KubeVirt creates or opens a raw file named
`disk.img`. A Pod mounting that PVC ordinarily sees the image file, not the files inside it.
See [Kubernetes volume modes](https://kubernetes.io/docs/concepts/storage/persistent-volumes/#volume-mode)
and [KubeVirt PVC disks](https://kubevirt.io/user-guide/storage/disks_and_volumes/#persistentvolumeclaim).

## Agent paths in the templates

All three backends mount the workspace inside `/state` at `/state/workspaces`.
The [isolated Pod executor](../../../../cluster/cdk8s/agentplane/environment_sandbox.py)
mounts the workspace there without mounting the state or Runtime claim.

| Backend                                                            | Harness `HOME`                   | `/tmp`                        |
| ------------------------------------------------------------------ | -------------------------------- | ----------------------------- |
| [Pod](../../../../cluster/cdk8s/agentplane/environment_sandbox.py) | `/home/runner`, 5 GiB `emptyDir` | 20 GiB `emptyDir` on the node |
| [KubeVirt](../../../env/images/vm.nix)                             | `/state/home`                    | 1 GiB tmpfs                   |
| [Firecracker](../../../env/images/firecracker-image.nix)           | `/state/home`                    | Guest root filesystem         |

See [guest mounts](../../../env/images/README.md#vm-guest-mount-contracts) and
[guest harness settings](../../../../cluster/cdk8s/agentplane/environment_guest.py).
[Launch presets](../../../../cluster/cdk8s/agentplane/app_settings.py) default to a Session
directory under the workspace. [Runtime](../../../env/runtime/internal/workspace/workspace.go)
rejects working directories outside the configured root, including retained paths after a move.

## Template examples

These workspace excerpts assume a workload and state volume. VM templates also need a Runtime
volume. Deployed Pod templates still declare one for run-once bootstrap. Roll out the updated
CRD and all Environments readers before omitting it in any Pod template.

After the accepting CRD schema and controller images are pinned, a state volume can declare its
currently supported layout explicitly:

```yaml
spec:
  stateVolume:
    name: state
    layout:
      type: DirectoryTree
    claim:
      storageClassName: piraeus-hdd-local
      volumeMode: Filesystem
      accessModes: [ReadWriteOnce]
      resources:
        requests:
          storage: 20Gi
```

A Pod workspace containing ordinary files:

```yaml
spec:
  workspaceVolume:
    name: workspace
    layout:
      type: DirectoryTree
    claim:
      storageClassName: lvm-proxmox-ssd
      volumeMode: Filesystem
      accessModes: [ReadWriteOnce]
      resources:
        requests:
          storage: 20Gi
```

A VM workspace backed by a disk image on a filesystem PVC:

```yaml
spec:
  workspaceVolume:
    name: workspace
    layout:
      type: RawDiskImage
      filesystem: ext4
    claim:
      storageClassName: piraeus-hdd-local
      volumeMode: Filesystem
      accessModes: [ReadWriteOnce]
      resources:
        requests:
          storage: 20Gi
```

A VM workspace backed by a block device:

```yaml
spec:
  workspaceVolume:
    name: workspace
    layout:
      type: BlockFilesystem
      filesystem: ext4
    claim:
      storageClassName: piraeus-ssd-2-autodiskful
      volumeMode: Block
      accessModes: [ReadWriteOnce]
      resources:
        requests:
          storage: 20Gi
```

The class names illustrate existing provisioner choices, not availability on every node.
A node-local volume retains its node affinity when its workload stops. Making node-local,
capacity-enforcing storage available across the cluster is independent of choosing a layout.
The replicated Piraeus class permits attachments within its configured OVH zone. Both state
and workspace must use portable storage for the VM to move; raw block mode alone does not
remove node affinity. The deployed VM layout and basic live acceptance are documented in
[VM Sandboxes](vm_sandboxes.md#fresh-vm-trial-readiness).

## Retained volume identity

The template describes what to provision; it is not evidence of what an existing PVC contains.
The controller records a new workspace's layout durably with its creation and binds the retained
workspace to that PVC's identity. The creation-time
`agentplane.allegedly.works/workspace-record` annotation records the declared layout and claim;
`status.volumes.workspace` projects its `name`, `uid` and `layout`. Restarting the controller must
recover the recorded contract,
not copy the current template onto an unclassified existing PVC.

A template change that disagrees with the retained layout is `VolumeLayoutMismatch`. A foreign or
deleting PVC is a conflict. Reusing a name does not make a replacement PVC the old volume. Neither
a workload-kind switch nor a StorageClass or `volumeMode` edit converts existing contents. A
retained workspace must not disappear from the workload merely because its new template omits
the workspace declaration.

The recorded layout is a provisioning contract, not a claim that formatting or mounting has
succeeded. Guest initialization checks the declared filesystem before using a disk; the controller
does not inspect or repair filesystems through the Kubernetes API.

## Formatting and conversion

The VM guest mounts the disk with NixOS `fileSystems.*.autoFormat`: it formats a disk as ext4 only
when `blkid` finds no signature and leaves a recognized filesystem alone, so an ext4 formatted on
an earlier boot or by an earlier guest keeps its contents. Existing data is never reformatted
merely because the desired layout changes.

Conversion is an accepted option for much later, tracked separately.
It does not gate workspace ownership or template rollout; incompatible changes are rejected until
a converter exists. A fresh Sandbox can use new matching claims without converting an existing
Sandbox's data. Resetting an existing Sandbox requires the operator to accept its exact data loss;
the controller never deletes mismatched retained data automatically. A future conversion must:

- Require a suspended Sandbox, with every old writer terminated before mounting either volume.
- Allocate a destination with an explicit layout, preserving files, ownership, permissions, links
  and any filesystem metadata the source data needs.
- Verify the copied data and the destination's native mount before switching the recorded binding.
- Survive interruption without selecting a partial destination or losing the source.
- Keep the source until its cleanup is explicitly authorized; account for both volumes in quota.

Conversion is separate from first-use formatting and from runner-internal journal schema changes.
Using the same ext4 filesystem type in two layouts does not remove the need for conversion.
