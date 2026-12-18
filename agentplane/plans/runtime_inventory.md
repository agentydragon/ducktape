# Runtime assignments and gateway observations

**Current contract.** Environments publishes expected Runtime endpoints even if all
gateway replicas are down. The gateway watches assignments and authenticates each
connection locally. The elected controller independently observes and binds workloads.
The migration-only observation reports and comparison UI have been retired.

```mermaid
flowchart LR
  App -->|List and Get| E[EnvironmentService]
  E --> A[(Typed Runtime assignments)]
  G[Runtime Gateway] -->|WatchRuntimeAssignments| E
  G <-->|WatchState, HarnessHost and Executor| R[Runtime]
  C[Elected controller] -->|observe and bind| R
  C -->|publish accepted binding| A
```

## RPCs and authority

[EnvironmentService](../environments/v1/environment_service.proto) serves all three
assignment reads. The [App](../app/frontend/sandboxes/client.ts) pages through
`ListRuntimeAssignments` and can fetch a single assignment by Environment UID.
`WatchRuntimeAssignments` admits the gateway service identity. Discovery grants no
permission to change a binding or submit work. See the [method grants](../environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization).

## Expected inventory

The [record store](../environments/internal/recordstore/) keeps typed `runtime_assignment`
rows keyed by Environment UID. Each identifies a generation, incarnation, dial address,
expected peer URI, admission mode and accepted boot. An empty incarnation withdraws a
route while retaining its generation. An absent assignment supplies no endpoint.
Neither case proves compute stopped or a disk is safe to move.

## Watch and failure handling

The [watch](../environments/internal/service/runtime_assignments.go) sends complete
replacement snapshots on changes and every five seconds. Publish the new set only
on `snapshot_complete`. A partial snapshot neither withdraws a route nor renews it.
A complete withdrawal fences new calls immediately. A disconnected replica can still
admit calls until its last complete snapshot expires (30 seconds by default).
Runtime heartbeat freshness is a separate check. See the [gateway contract](../environments/runtimegateway/SPEC.md)
for generation checks and handling of already admitted work.

## Observed state and operator views

An assignment tells an operator where a Runtime should be. It cannot attest that a
particular replica has a working connection. Use local gateway evidence for reachability;
never let one replica's observation authorize another's calls. The temporary report table
was [removed](../environments/internal/recordstore/migrations/00017_drop_runtime_report.sql).
The proposed reporting path below is a design option for [lifecycle handoff](control_plane_rollout.md#2-extract-the-runtime-gateway),
not a deployed RPC. Reassess which observations must cross the boundary before implementing it.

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
