# Standalone Runtime Gateway

The Runtime Gateway serves HarnessHost for Sessions and Executor for Central Sampler. It reuses one Environments channel for the assignment watch. The gateway opens an authenticated Runtime stream per assigned endpoint, verifies the peer URI, Environment and incarnation, and only forwards to the accepted boot.

A stream's opening set replaces the local inventory at its first `caught_up`; later upserts and removals apply at once, and each `caught_up` renews the inventory's freshness. A disconnect or partial opening neither withdraws assignments nor extends their lifetime. Readiness and new RPCs (including operations on existing handles) expire 30 seconds after the last `caught_up` by default. During that window a missed withdrawal can still admit calls. A received withdrawal fences new calls immediately. Already admitted streams are never replayed; draining limits execution to held Executor operations.

## Controller lifecycle

Only the Sandbox Controller identity can call [GatewayLifecycle](../env/runtime/control/environment_runtime.proto).
With `lifecycle_gateway_target` configured, the controller sends Quiesce, PrepareSuspend and
ResumeAdmission over the same mTLS channel. It never retries a lost Quiesce reply on the old path.
The gateway waits for the requested draining generation, then asks Environments to verify the
record version, saved operation and live Lease holder before forwarding and before accepting
the result. A wake, takeover or reconnect can invalidate a receipt after the command took effect.

The controller makes a direct authenticated observe-only call to bind the workload and learn
its boot ID. It closes that stream without publishing the frame. The gateway checks the pinned
host, peer, Environment, incarnation and boot against its own authenticated connection, then
opens an independent state stream on that connection. This also works before serving admission:
requiring an accepted boot in the assignment here would make readiness depend on itself.
Only fresh matching frames reach reconciliation. A stream failure forces another binding and
a fresh observation; old controller callbacks cannot renew the successor's evidence.

Deploy both services before configuring the target. To roll back, remove the setting and roll
the controller before reverting the gateway. Without the setting, the controller observes
directly and sends lifecycle calls through Environments.

## Settings

The binary reads a strict settings file from `AGENTPLANE_RUNTIME_GATEWAY_CONFIG_FILE`. The standalone `RuntimeGatewaySettings` message contains the gRPC listener, EnvironmentService target and client TLS, file-backed Runtime mTLS credentials, metrics and health-probe addresses, and optional timing. The assignment watch and each Runtime observation reconnect with jittered exponential backoff from 100 ms up to `max_reconnect_delay`, reset by a complete assignment snapshot or by a Runtime that authenticated. Assignment freshness and Runtime heartbeat liveness have independent deadlines. A conflicting or regressing generation rejects the entire refresh without extending freshness. Each process keeps generation floors for removed UIDs until restart.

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
