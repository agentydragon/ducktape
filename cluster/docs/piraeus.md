# Piraeus block storage

Piraeus (LINSTOR + DRBD) supplies the cluster's local and replicated block
storage on Talos, with NixOS workers Wyrm2 and Rugged also enrolled as satellites.
One Flux-owned operator and one LINSTOR cluster are declared in
[`cluster/cdk8s/piraeus.py`](../cdk8s/piraeus.py); every OVH node and the OptiPlex
run a satellite with an LVM_THIN pool. Node maintenance, evacuation and
reimaging follow the [node runbook](runbooks/piraeus_node_roll.md).

## Disk ownership

```text
System disk: Talos boot/state + EPHEMERAL (+ ETCD on control planes) + CRI + KUBELET + LOG
Data disk:   whole device -> Piraeus VG (piraeus_ssd or piraeus_hdd) -> thin pool `data`
```

Talos owns the system disk; its split volume sizes per role live in
`piraeus_talos_node_layouts` and `piraeus_system_volume_sizes`
([`ovh-nodes.tf`](../terraform/main/ovh-nodes.tf)), and the OptiPlex's in
[`home-nodes.tf`](../terraform/main/home-nodes.tf) (one disk, with a raw
`r-piraeus` partition instead of a data disk). Piraeus initializes the whole data
device from the by-id path in its per-node satellite configuration
(`source.hostDevices`), with 4 GiB thin metadata, a 4 GiB spare and 64 KiB chunks.
There is no local-path or Talos user volume on a data disk. System volumes never
depend on a Piraeus PVC.

Some parked manifests still reference OVH local-path classes removed by the
migration. Update their storage class before reviving those applications.

LINSTOR creates thin pools at `100%FREE`; creation arguments do not resize an
existing pool, and automatic pool growth is not enabled. Capacity grows by
adding pools on other nodes and moving volumes.

**Gotcha:** creating the 4 GiB metadata and spare on an HDD can exceed LINSTOR's
default external-command wait. HDD satellites set `ExtCmd/WaitTimeout=180000`.

**Gotcha:** a thin pool can come back from a reboot with a few leaked data blocks
(cause unknown; nothing deactivates pools at shutdown, and `drbd-shutdown-guard` only
forces DRBD Secondary). Satellites mount
[`piraeus-lvmlocal.conf`](../cdk8s/piraeus-lvmlocal.conf) so `thin_check` repairs them
during activation; without it a leak keeps the pool, and every LINSTOR volume in the
same satellite batch, down after boot
([#23196](https://github.com/agentydragon/ducktape/issues/23196)).

## Storage classes

| Class                       | Pool  | Copies | Reclaim | Access / use                                                                                       |
| --------------------------- | ----- | -----: | ------- | -------------------------------------------------------------------------------------------------- |
| `piraeus-ssd-local`         | `ssd` |      1 | Retain  | Strict-local: the PV pins its node; remote access disabled                                         |
| `piraeus-ssd-local-delete`  | `ssd` |      1 | Delete  | Strict-local; rebuildable BuildBuddy executor work/cache disks                                     |
| `piraeus-hdd-local`         | `hdd` |      1 | Retain  | Strict-local                                                                                       |
| `piraeus-ssd-2-autodiskful` | `ssd` |      2 | Retain  | Synchronous copies on distinct OVH nodes, diskless attach in-zone, auto-diskful, quorum suspend-io |
| `piraeus-hdd-2`             | `hdd` |      2 | Retain  | Synchronous copies on distinct OVH nodes, diskless attach in-zone, auto-diskful, quorum suspend-io |

All are WaitForFirstConsumer and expandable; none is the cluster default.
Use `piraeus-ssd-local-delete` only for rebuildable BuildBuddy executor work/cache data:
deleting its PVC deletes the local LINSTOR volume and frees that node's SSD space. A
running worker keeps its disk for as long as its PVC exists. This class must not hold
user-authored or otherwise irreplaceable data. The other strict-local classes retain
volumes and keep the default DRBD layer; they rely on the
application's own replication (CNPG, Seaweed, ClickHouse, Valkey, Mimir/Loki
peers) or backups for durability. Do not add a second Piraeus copy under an
application that already replicates.

The replicated classes keep copies and attachments within `hil-ovh`, never across
the home/OVH link. Auto-diskful starts after a diskless consumer has been primary
for 1 minute (`piraeus-ssd-2-autodiskful`) or 10 minutes (`piraeus-hdd-2`) and can resynchronize a full replica before cleaning up an excess
copy; monitor HDD pool space and resync traffic when workloads move.
SSD node-loss failover is accepted by the diskless-primary test
([results](../debug/drbd_canary/failover/results.md)); the accepted test took
84 seconds with the HA controller and did not require a separate data-copy-loss
or resync exercise. HDD failure recovery and replicated-volume expansion are not yet accepted; see the
[production plan](../plans/piraeus_production.md).

## NixOS worker pools

Wyrm2 and Rugged also run LINSTOR satellites through the shared
[`piraeus-host.nix`](../../nix/nixos/modules/piraeus-host.nix) module. Their
host-local pools are single-copy resources; they do not add independent replicas
to the OVH replicated class.

Wyrm2 is a Proxmox VM on Atlas. Its hotplugged 600 GiB SSD and 500 GiB HDD
backing disks have serials `piraeus-ssd` and `piraeus-hdd`; Proxmox backup and
replication are disabled for those disks. The
[Terraform VM declaration](../terraform/main/proxmox-vms.tf) records their device
identities and zvols: `rpool/data/vm-110-piraeus-ssd` and
`tank/vm-110-piraeus-hdd`. Atlas's 2026-10-27 inventory found the SSD `rpool` on
one NVMe with no host-level redundancy and the HDD `tank` on four-disk RAIDZ2.
The SSD pool therefore depends on preserving `rpool` through an Atlas reinstall
or draining it first; recheck the host inventory before that work. The same
inventory found Atlas's LVM `global_filter` excludes `/dev/zd*`, so the host
does not activate guest volume groups.

Rugged's interim SSD pool uses a dedicated LUKS partition, unlocked after the
encrypted root is mounted and then initialized by LINSTOR as an LVM physical
volume. Its full LVM layout remains for the next reinstall. See the
[Wyrm2](../../nix/nixos/hosts/wyrm2/default.nix) and
[Rugged](../../nix/nixos/hosts/rugged/default.nix) host configurations.

## Capacity policy

Aggregate logical PVC capacity may exceed a pool's physical thin-data size,
provided each PVC's size is bounded and actual pool use is monitored. Logical
capacity is not a reservation. When a pool's provisioned total exceeds its
physical capacity, track the excess and its exit plan (rebalancing, moving
workloads) in an issue; low current use does not close it. The live HDD case is
[#11786](https://github.com/agentydragon/ducktape/issues/11786).

Monitor thin data and metadata independently of PVC sizes. Pool metrics come
from LINSTOR plus the per-node collector in
[`piraeus_metrics.py`](../cdk8s/piraeus_metrics.py); the accounting contract is in
[the observability notes](../debug/piraeus_migration/observability.md). Before
evacuation or node maintenance, require fresh samples and the agreed headroom.

## SeaweedFS HDD space reclamation

The [Piraeus storage classes](../cdk8s/piraeus.py) request online discard with
`linstor.csi.linbit.com/mountOpts: discard`. CSI copies this setting into the
volume context at provisioning. For older PVs, check `spec.mountOptions` too.
A StorageClass change alone cannot update an existing mount.

On 2026-12-15, all three SeaweedFS HDD servers (`102453`, `103656`, `103711`)
had `discard` on their ext4 `/data0` mounts. During compaction on `103656`,
DRBD and the underlying device mapper each recorded about 12.4 GiB of discards
over the same 20 minutes. These counters measure the same requests at two layers.
The [November reclaim test](../debug/piraeus_migration/2026-11-02-reclaim-test.md)
used mounts without `discard`. Its manual trim step does not apply to these
servers. The proposed weekly `fstrim` jobs are retired.

When a deletion appears to free little space, check each stage separately.

1. **SeaweedFS.** An S3 deletion leaves tombstones. Check deleted bytes on
   each replica with `volume.list`. Vacuum rewrites the live data and frees
   filesystem blocks when it replaces the old volume files.
2. **Filesystem and discard.** Run the following read-only check on each HDD
   volume server. Look for `ext4` and `discard` after the separator. The
   third field identifies the mounted device by major and minor number.

   ```sh
   kubectl -n seaweedfs exec seaweedfs-volume-hdd-piraeus-103656-0 -c volume -- \
     cat /proc/self/mountinfo | awk '$5 == "/data0"'
   ```

   Compare `node_disk_discarded_sectors_total` on that device before and after
   compaction. Multiply the increase by 512 for bytes submitted.

3. **Thin pool.** Compare `linstor_volume_allocated_size_bytes` for the PVC's
   backing resource and `linstor_storage_pool_capacity_free_bytes` for its
   node and pool. Concurrent writes, snapshots and other PVCs can change the
   net space recovered. Check fresh pool readings alongside SeaweedFS
   `SeaweedFS_volumeServer_resource{type="avail"}` before resuming maintenance.

## Control plane and networking

- Satellites use host networking and advertise their Nebula addresses; DRBD
  replication uses TCP `7000-7999`, one port per resource on each node.
  **Gotcha:** a `Retain` volume keeps its LINSTOR resource, and so its port, after
  its PVC is deleted. When a node runs out, every new volume placed there fails with
  "pool of free TCP/IP port numbers is exhausted". Count resources per node with
  `kubectl get resources.internal.linstor.linbit.com`. Switching a satellite back to the Pod network
  requires resetting DRBD paths or rebooting every involved node.
- Internal and API TLS come from cert-manager. Controller-to-satellite traffic is
  mTLS on `3367`; CSI and API clients use mTLS on `3371`, the only port the
  controller's NetworkPolicy admits. Plain HTTP `3370` serves health probes only.
- DRBD Reactor metrics are patched to `127.0.0.1:9942` and scraped by the local
  Alloy DaemonSet; the chart's satellite PodMonitor is removed.
- The LINSTOR datastore is Kubernetes. The controller, CSI controller and
  affinity controller run on prepared OVH nodes, independent of any one pool.
- The HA controller runs; the NFS server is disabled.

**Gotcha:** LINSTOR places diskless tiebreakers on any satellite, including a
cordoned node about to be wiped. Fence a node before maintenance with
`linstor node set-property NODE AutoplaceTarget false`, and clear it afterward
with `linstor node set-property NODE AutoplaceTarget`.
