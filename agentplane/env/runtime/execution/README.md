# Environment execution service

Environment Runtime embeds the typed [`Executor` API](../../api/executor.proto) and owns backend readiness,
health and fencing. Native execution is independent of a harness, model provider or integration
app. The native backend serves typed gRPC and the Codex WebSocket protocol. Generated Go and Python
clients live with the typed protocol. [SPEC.md](SPEC.md) defines admission, lifetime and recovery.

## Backend configuration

Configuring `environment.executor` starts `agentplane-execution-service serve`. Omitting it
selects local tools at configuration time. An executor failure cannot switch a running
Environment to local tools.

The executor requires `environment.executor.shell` with a supported shell name and an absolute
executable path in the executor's environment.

The Runtime requires both `environment.executor.limits.native` and `limits.codex` (the WebSocket
shim). See the [deployment preset](../../execution_limits.py) for a complete example and the
[settings schema](../../config.proto) for validation. Durations use protobuf notation, such as
`"30s"`. Changes take effect on backend restart.

The optional `limits.native.unary_processes` block supplies the policy for caller-owned process
calls. Without it only the session-based API has limits configured. The block requires four
positive values: `start_wait` for short commands, `max_wait` for a single start or read,
`max_idle_timeout` for a process, and `max_output_bytes` shared across the streams in one reply.
Its positive `retention` duration controls how long closed processes remain readable. Until
both placements supply it, omission inherits the session API's `limits.native.process_retention`.
The start wait must fit within the maximum wait and the output budget within the native
`max_read_bytes`. Configuring limits grants no access to the Executor.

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

## Source ownership

- `envpolicy/` translates the Executor environment policy for Codex and builds native child environments.
- `native/`: process, session and file ownership.
- `typedbackend/` and `typedproxy/`: internal typed operations and Runtime admission.
- `codexshim/`: Codex WebSocket compatibility surface.
- `backend/`: shared backend configuration, launch, health monitoring and fencing.
- `companion/`: Pod PID-1 ownership protocol and its client, shared reaper integration.
- `service/`: environment identity and embedded adapter lifetime under Runtime ownership.
- `cmd/`: `agentplane-execution-service` entrypoint (`companion`, `serve`, `command-helper`); `testing/`: shared companion container fixtures.

**Deviation:** the proto keeps the published `agentplane.executor` wire package while source and
client import paths live under `env/runtime/execution`. Relocation changes neither RPC method names nor
message fields, so current Gateway, Runtime and sampler versions still agree during deployment.

## Restarting an executor

Native sessions and processes are in-memory state. Before restarting an executor, inventory the retained
sampler execution bindings and reconcile unfinished operations. Preserve authored files, Session journals and
volumes, and read [staging data preservation](../../../docs/staging_data_preservation.md) before a deployment
rollback.
