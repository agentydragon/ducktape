# Runtime assignments and gateway observations

**Planned control-plane API.** An operator should be able to answer “where should this
Runtime be?” even if every gateway is down. Publish the expected inventory from the
control plane. Each gateway replica watches it and separately reports what it can reach.

```mermaid
flowchart LR
  subgraph CP[Control plane]
    L[Environment lifecycle] -->|transaction| A[(Runtime assignments)]
    A --> D[Discovery]
    D --> S[Runtime status]
    L -->|desired lifecycle| S
    O[Replica observations] --> S
  end
  G[Gateway replica] -->|WatchRuntimeAssignments| D
  G -->|ReportRuntimeObservations| O
  G <-->|authenticated WatchState and typed calls| R[Runtime]
  UI[Operator App and CLI] -->|Get, List, Watch| D
  UI -->|Get and Watch| S
```

## RPCs and authority

The control plane serves all three services. Clients initiate the streams. Keep the
existing [typed forwarding APIs](../environments/runtimeproxy/SPEC.md) on the gateway.

```proto
service RuntimeAssignmentService {
  rpc GetRuntimeAssignment(GetRuntimeAssignmentRequest) returns (GetRuntimeAssignmentResponse);
  rpc ListRuntimeAssignments(ListRuntimeAssignmentsRequest) returns (ListRuntimeAssignmentsResponse);
  rpc WatchRuntimeAssignments(WatchRuntimeAssignmentsRequest) returns (stream WatchRuntimeAssignmentsResponse);
}

service RuntimeObservationService {
  rpc ReportRuntimeObservations(stream ReportRuntimeObservationsRequest)
      returns (stream ReportRuntimeObservationsResponse);
}

service RuntimeStatusService {
  rpc GetRuntimeStatus(GetRuntimeStatusRequest) returns (GetRuntimeStatusResponse);
  rpc WatchRuntimeStatuses(WatchRuntimeStatusesRequest) returns (stream WatchRuntimeStatusesResponse);
}
```

- Gateways can discover assignments in their authorized scope. Authenticate each reporting
  stream with mTLS and bind it to one replica process lifetime. A claimed instance ID
  alone grants no authority. Revalidate stream grants and terminate on revocation.
- Operators can inspect inventory and diagnostics through the App or CLI, including
  internal addresses and expected peer URIs. Keep those fields out of ordinary agent
  views. Read access never grants reporting, assignment writes or forwarding rights.
- Only lifecycle management changes assignments. Keep discovery, reporting and existing
  HarnessHost, Executor and EnvironmentRuntime method grants separate.

## Expected inventory

An assignment describes one authorized Runtime connection, distinct from the compute
placement assignment. Get by Environment UID. List and Watch cover the authorized scope
with an optional exact UID filter. A missing assignment means no endpoint is assigned;
consult lifecycle status to distinguish an intentional suspension from a pending launch.

```proto
message RuntimeAssignment {
  string environment_uid = 1;
  uint64 generation = 2;
  string incarnation_uid = 3;
  string expected_peer_uri = 4;
  oneof transport {
    DialRuntime dial = 5;
    AcceptRuntime accept = 6;
  }
  RuntimeAdmission admission = 7;
  optional string accepted_boot_id = 8;
}
```

Start with dial host and port. Defer inbound enrollment by registration UID. The gateway
has enough information to authenticate its peer without database, Kubernetes or Secret
access. Reject unspecified admission. Observe-only permits an authenticated handshake.
Serving requires the exact accepted incarnation and boot. Draining rejects new work
while preserving authorized shutdown calls and diagnostics. A new boot stops forwarding
for the old boot and requires renewed authorization. Preserve the controller's binding
authority during migration. A proxy observation alone cannot advance it.

Move `sandbox_record.object.status.runtimeAssignment` into a PostgreSQL
`runtime_assignment` table keyed by Environment UID. Use typed columns for generation,
incarnation UID, host, port, expected peer URI, admission and accepted boot ID.
Keep the row with its generation and clear the target on withdrawal. This distinguishes
a withdrawn assignment from an Environment that has never had an assignment.

Update the assignment in the same transaction as the corresponding Environment
change, including closing wake admission and entering draining.
Reapplying an identical generation is safe; reject older or conflicting values.

During rollout, keep JSON authoritative while old writers exist. Have upgraded writers
update both representations in the same transaction. After the last old writer exits,
backfill under row locks and compare both reads, including withdrawals and boot changes.
Switch reads to columns once they agree. Keep dual writes through the rollback window,
then remove the JSON field and its custom admission codec.

## Watch and failure handling

Start with a complete snapshot on each connection. Subscribe before reading a consistent
snapshot, buffer changed keys and reread them authoritatively afterwards. Emit
`SnapshotBegin`, upserts, `SnapshotEnd`, then full upserts or removals carrying UID and
generation. Stage the replacement until the end marker. A truncated snapshot cannot
withdraw routes. On notification loss, overflow or reconnect, resynchronize. A fresh
replica cannot forward before sync. Never infer deletion from stream failure.

List is a point-in-time read. Use Watch with initial snapshot to avoid a List/Watch gap.
Only add resume from a List revision with a commit-ordered change history and explicit
expired-cursor recovery. A PostgreSQL sequence alone does not order commits. Keep
inventory cursors separate from per-Environment assignment generations.

Bound the validity of installed routes during control-plane outages. Set lease duration
and renewal rules before live use; test revocation during a partition and rolling
restarts. Expiry closes new admission. Preserve admitted work and never replay a
possibly delivered mutation. Runtime-side Quiesce or PrepareSuspend evidence remains
mandatory for the corresponding shutdown barrier, even after every replica acknowledges
draining.

## Observed state and operator views

Each reporting stream starts with replica identity, version, sync state and a fresh
snapshot. Send heartbeats, applied assignment generations, application errors and
coalesced full observations. Acknowledge reports or request resynchronization on the
return stream. Applying configuration proves neither connectivity nor readiness.

Key observations by replica lifetime and Environment UID. Check assignment generation,
incarnation, connection generation and authenticated boot. Include Runtime facts, sample
times or a bounded disconnect reason. Fence superseded streams and late callbacks.
Expire freshness on stream loss or heartbeat timeout. Every Environments replica can
receive reports and serve combined reads. Share transient observations through unlogged
PostgreSQL tables and use `NOTIFY` to prompt a reread after commit. Replace the serialized
report snapshot with typed observation rows keyed by replica lifetime and Environment
UID. Replace a replica's rows and update its stream generation and heartbeat atomically.
Losing transient rows must leave durable assignments and accepted bindings intact.
Replica A's connection cannot authorize forwarding through B.

Build the frontend from Environment records left-joined to assignments and replica
observations. Watch statuses with an initial snapshot. Show expected endpoint, peer,
generation, admission and accepted boot beside each replica's applied generation,
observed boot, last contact and diagnostic. Distinguish unsynchronized, unassigned,
dial failure, authentication failure, boot mismatch and stale reports. Show replica
version, heartbeat, sync and counts in a gateway view. Link infrastructure and resource
details from their existing APIs; viewing inventory never wakes compute.

Test with all gateways down, two replicas disagreeing, withdrawal during reconnect,
partial snapshots, stale reports after replacement and an active Session through leader
handover. See the [rollout gates](control_plane_rollout.md#2-extract-the-runtime-gateway).
