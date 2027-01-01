# Environment execution service

Environment Runtime owns readiness, health and fencing for the typed
[`Executor` API](../../api/executor.proto). Native execution also serves Codex over WebSocket.
See [admission, lifetime and recovery](SPEC.md).

## Backend configuration

Setting `environment.executor` starts `agentplane-execution-service serve`; omitting it selects
local tools. A running Environment does not fall back to local tools on executor failure.

Set a supported `environment.executor.shell` with an absolute path in the executor's filesystem.
Both `limits.native` and `limits.codex` are required. See the [preset](../../execution_limits.py)
and [schema](../../config.proto). Durations use protobuf notation (`"30s"`); changes take effect
on backend restart.

`limits.native.process_service` and its `retention` are required. During the rename, Runtime also
accepts `unary_processes` in place of `process_service`. Closed Session processes use
`limits.native.process_retention`. Limits do not grant access.

See the [owner and placement rules](../docs/config.md#file-fields) and the
[operator guide](docs/codex_executor.md) for the Pod companion command, VM placement and recovery.
[Isolation and resources](ISOLATION.md) explains the shared resource and trust boundaries.

`//agentplane/env/e2e:test_executor_container` checks that Codex shell tools run in the companion
and that the companion fences and replaces a lost executor without restarting the app-server.

TODO: Reconsider embedding the native execution server in Environment Runtime once the ownership,
resource isolation, and failure behavior of that arrangement have been evaluated.

## Executor connection capacity

Environment Runtime reports connection slots through its OpenTelemetry meter. To export to
Mimir, set `OTEL_METRICS_EXPORTER=otlp` on Runtime with the existing OTLP/gRPC endpoint and
cumulative temporality. The Pod and VM templates opt into traces only by default: enabling
metrics also exports process metrics under a fresh instance ID per Runtime.

Find instances at or above 90% of `environment.executor.max_open_connections`:

```promql
agentplane_executor_connections_active / agentplane_executor_connections_limit >= 0.9
```

Each gauge covers one live adapter (`implementation="native"`). Active includes
opening and established connections. Resuming a session reuses its slot. The gauges disappear
when the adapter closes. Missing data can also mean export is disabled.

Check for rejected opens even when a short burst falls between gauge samples:

```promql
sum by (implementation, reason) (increase(agentplane_executor_connections_rejections_total[10m]))
```

`reason="capacity"` means the local connection limit blocked a new open. Check for held
streams before raising the limit. `reason="admission"` covers other refusals before reserving a
slot, including invalid requests, scope checks and shutdown. Backend failures after reservation
and per-connection outstanding-call limits are outside this counter.

## Restarting an executor

Native sessions and processes are in-memory state. Before restarting an executor, inventory the retained
sampler execution bindings and reconcile unfinished operations. Preserve authored files, Session journals and
volumes, and read [staging data preservation](../../../docs/staging_data_preservation.md) before a deployment
rollback.
