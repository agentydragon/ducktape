# Agentplane Firecracker experiment

We withdrew this backend from Agentplane to rethink storage ownership and suspension.
The files in `legacy/` preserve the implementation by original path for reference. For
the complete working tree, including the parts shared with Pods and KubeVirt, see
[the pre-removal implementation](https://github.com/agentydragon/ducktape/tree/fe778fd2f97cf9067bdb0e48b360b0f43dfd44e3/agentplane/firecracker).
This concerns Agentplane guests only. BuildBuddy uses Firecracker independently.

## Two layers shared one claim

The launcher Pod ran the VMM. The Environment Runtime ran **inside** its guest.
The host mounted a claim called the Runtime volume. The guest only saw a disk
image from that claim at `/runtime`. Its sole Runtime database tracked run-once
bootstrap. The launcher also used the claim for its owner lock, private writable
root, generated configuration ISOs and checkpoint generations. Removing guest
bootstrap does not remove the launcher's storage needs.

The last version read the kernel, optional initramfs and runner directly from
immutable image mounts. It pinned their digests and the read-only ISOs at boot.
Suspension saved RAM, CPU and device state together with every writable disk,
including copies of the independently provisioned workspace and harness storage.
Resume restored those disks. Editing them elsewhere during suspension could lose
writes. Checkpoints contain secrets and require the same protection as live memory.

## Before reviving it

- Give launcher storage a Firecracker-specific contract. Keep it separate from
  guest-visible volumes. Account for two generations during checkpoint replacement.
- Decide whether suspend preserves live processes or releases scheduling capacity.
  The old implementation exited the VMM but kept the same launcher Pod and its
  reservation. It could not recover a checkpoint on a replacement Pod.
- Specify how credentials, clocks and network access recover on thaw. A restore
  must verify the original inputs and ownership before changing guest disks.
- Low priority: consider multiple retained checkpoints. Keep a single resume point
  and make rollback explicit. External effects and Session History do not rewind.
