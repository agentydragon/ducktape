# Provisioner comparison protocol

The provisioner opens outbound gRPC watches. The control plane sends requested state; the
provisioner reports observations. The first implementation is only registered in tests. It
does not authorize Kubernetes writes. Each watch carries successive complete inventories;
discard a partial snapshot on disconnect. Never infer a delete from a missing row.

- `WatchInventory` describes Environment requests. A request to run is insufficient to start
  compute: the controller still owns idle policy, teardown and wake reconciliation.
- `WatchDesiredVolumes` independently refreshes all active Volume requests, including those
  awaiting their first claim. This prototype assumes one installation-wide provisioning
  namespace and one trusted backend. Add explicit assignments before admitting another.
- `ReportPVC` compares a point-in-time observation to the current immutable pin and intent
  revision. A matching identity says nothing about mountability. A missing pinned claim or
  a replacement with the same name requires intervention. A report cannot authorize adoption.
  Before transferring writes, preserve [allocation retry and ownership checks](../internal/volumebacking/provision.go)
  and serialize outstanding creates against deletion across the RPC boundary.

## RAM and disk readings during extraction

Preserve [the App resource RPCs](../SPEC.md#sandbox-resource-readings) and their operator-only
authorization. Keep Mimir queries with the control plane during the split. Batch once per
namespace as today. The provisioner must supply Kubernetes facts over authenticated gRPC
before management loses its Kubernetes reader. The following are cutover requirements,
not fields provided by the initial comparison protocol:

| Source              | Facts needed to attribute a sample                                                                                                                                                                                                        |
| ------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| cAdvisor via Mimir  | Provisioner reports Pod UID, running state, container names, start times and memory limits. Match the UID in the cgroup path and reject data from earlier runs. Show working set against the limit.                                       |
| kubelet via Mimir   | Verify current PVC UID against the pin and require the claim creation time. Name-only samples older than the claim are invalid. Show available and capacity bytes and inodes for filesystem PVCs.                                         |
| Runtime via gateway | Verify workload incarnation and Runtime boot ID. Keep guest RAM and mounted filesystem readings for at most 30 seconds. Distinguish a raw image's backing filesystem from its guest filesystem; block storage has only the guest reading. |

Reject stale or missing ownership evidence, and recheck the target after the query. Never
wake compute to read metrics. Missing samples stay unknown, with no warnings; a lost gateway
must not suppress valid host readings. Before cutover compare current and replacement RPCs
for Pod restart, same-name PVC replacement, guest restart, stale samples and Mimir outage.
