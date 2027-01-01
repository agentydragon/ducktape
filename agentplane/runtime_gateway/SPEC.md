# Standalone Runtime Gateway

The Runtime Gateway serves HarnessHost for Sessions and lifecycle calls for the Environment controller.
Central Sampler calls [Executor on Environments](../controlplane/environments/runtimeproxy/SPEC.md#executor-routing) with Session delegation. The Gateway has no Executor handler or method grant, and staging grants the Sampler no network path to this listener.

The Gateway reuses one Environments channel for the assignment watch. The gateway opens an authenticated Runtime stream per assigned endpoint, verifies the peer URI, Environment and incarnation, and only forwards to the accepted boot.

A stream's opening set replaces the local inventory at its first `caught_up`; later upserts and removals apply at once, and each `caught_up` renews the inventory's freshness. A disconnect or partial opening neither withdraws assignments nor extends their lifetime. Readiness and new RPCs expire `assignment_timeout` after the last `caught_up`. During that window a missed withdrawal can still admit calls. A received withdrawal fences new calls immediately. Already admitted streams are never replayed; only lifecycle calls can enter while an assignment is draining.

## Controller lifecycle

Only the Environment Controller identity can call [GatewayLifecycleService](../env/api/environment_runtime.proto).
The controller requires [`lifecycle_gateway_target`](../controlplane/environments/config.proto) for Quiesce and observations. Before forwarding a lifecycle operation and before accepting its result, the gateway checks the draining generation and has Environments verify the [unexpired Environment owner and revision](../controlplane/environments/internal/recordstore/ownership.go) and saved operation. Wake, takeover or reconnect can invalidate a receipt after the command took effect. Never replay a lost Quiesce reply over another transport.

The controller makes a direct authenticated observe-only call to bind the workload and learn
its boot ID. It closes that stream without publishing the frame. The gateway checks the pinned
host, peer, Environment, incarnation and boot against its own authenticated connection, then
opens an independent state stream on that connection. This also works before serving admission:
requiring an accepted boot in the assignment here would make readiness depend on itself.
Only fresh matching frames reach reconciliation. A stream failure forces another binding and
a fresh observation; old controller callbacks cannot renew the successor's evidence.

Keep the target available through [control plane rolls](../controlplane/README.md#rollout-with-active-sessions).

## Settings

The binary reads a strict settings file from `AGENTPLANE_RUNTIME_GATEWAY_CONFIG_FILE`. The standalone `RuntimeGatewaySettings` message contains the gRPC listener, EnvironmentService target and client TLS, file-backed Runtime mTLS credentials, metrics and health-probe addresses, and optional timing.

The assignment watch and each Runtime observation reconnect with jittered exponential backoff from 100 ms up to `max_reconnect_delay`, reset by a complete assignment snapshot or by a Runtime that authenticated. Assignment freshness and Runtime heartbeat liveness have independent deadlines. A conflicting or regressing generation rejects the entire refresh without extending freshness. Each process keeps generation floors for removed UIDs until restart.

The Environments channel also uses `max_reconnect_delay` to bound the pause between connection
attempts, including jitter. The first dial failure reaches the assignment watch. During gRPC
redial the watch waits for the channel to leave transient failure. Every `assignment_timeout`
it tries again to surface the current error if the outage persists. The reconnect counter counts
failed watches, so several transport dials can share one failure report. Only a complete assignment
snapshot refreshes readiness. Lifecycle RPCs on this channel remain fail-fast.

```yaml
rpc:
  listen_address: ":8083"
  tls:
    cert_file: /run/agentplane/runtime-gateway/tls.crt
    key_file: /run/agentplane/runtime-gateway/tls.key
  spiffe:
    ca_file: /run/agentplane/workload-trust/ca.crt
environments_target: sessions.agentplane.svc:8080
environments_tls:
  ca_file: /run/agentplane/workload-trust/ca.crt
  server_uri: spiffe://agentplane/session-dispatcher
  cert_file: /run/agentplane/runtime-gateway/tls.crt
  key_file: /run/agentplane/runtime-gateway/tls.key
  client_uri: spiffe://agentplane/runtime-proxy
runner_security:
  mtls:
    cert_file: /run/agentplane/runtime-gateway/tls.crt
    key_file: /run/agentplane/runtime-gateway/tls.key
    ca_file: /run/agentplane/workload-trust/ca.crt
metrics_bind_address: ":8080"
health_probe_bind_address: ":8081"
environments_min_connect_timeout: 20s
http_read_header_timeout: 10s
shutdown_timeout: 5s
max_reconnect_delay: 5s
assignment_timeout: 30s
runtime_heartbeat_timeout: 30s
```

The listener, EnvironmentService client and Runtime client use the `spiffe://agentplane/runtime-proxy` identity. EnvironmentService must admit that identity to WatchRuntimeAssignments. The Runtime assignment watch remains read-only. Only the controller binds the Runtime. The gateway can request a read-only lifecycle check from Environments.

The Bazel image target is `//agentplane/runtime_gateway:image`; its image name is `agentplane-runtime-gateway`.

## Metrics

The [Runtime Gateway dashboard](../../cluster/cdk8s/monitoring/dashboards/agentplane_runtime_gateway.py)
reads `agentplane_runtime_gateway_snapshot_age_seconds`,
`agentplane_runtime_gateway_authenticated_connections`,
`agentplane_runtime_gateway_watch_reconnects_total` and
`agentplane_runtime_gateway_admission_rejections_total` from each replica's metrics listener. The
rejection counter appears after a replica's first rejection. On 2026-12-22 both ready staging
replicas reported the snapshot-age, connection and reconnect series.
