# Standalone Runtime Gateway

The Runtime Gateway serves HarnessHost for Sessions and Executor for Central Sampler. It reuses one Environments channel for the assignment watch. The gateway opens an authenticated Runtime stream per assigned endpoint, verifies the peer URI, Environment and incarnation, and only forwards to the accepted boot.

Each complete snapshot replaces the local inventory. A disconnect or partial refresh neither withdraws assignments nor extends their lifetime. Readiness and new RPCs (including operations on existing handles) expire 30 seconds after the last complete snapshot by default. During that window a missed withdrawal can still admit calls. A received withdrawal fences new calls immediately. Already admitted streams are never replayed; draining permits only held Executor operations.

## Settings

The binary reads a strict settings file from `AGENTPLANE_RUNTIME_GATEWAY_CONFIG_FILE`. The standalone `RuntimeGatewaySettings` message contains the gRPC listener, EnvironmentService target and client TLS, file-backed Runtime mTLS credentials, metrics and health-probe addresses, and optional timing. The reconnect delay applies to watch retries. Assignment freshness and Runtime heartbeat liveness have independent deadlines. A conflicting or regressing generation rejects the entire refresh without extending freshness. Each process keeps generation floors for removed UIDs until restart.

```yaml
rpc:
  listen_address: ":8083"
  tls:
    cert_file: /run/agentplane/runtime-gateway/tls.crt
    key_file: /run/agentplane/runtime-gateway/tls.key
  spiffe:
    ca_file: /run/agentplane/workload-trust/ca.crt
environments_target: environments.agentplane.svc:8082
environments_tls:
  ca_file: /run/agentplane/workload-trust/ca.crt
  server_uri: spiffe://agentplane/sandbox-controller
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
reconnect_delay: 5s
assignment_timeout: 30s
runtime_heartbeat_timeout: 30s
```

The listener, EnvironmentService client and Runtime client use the `spiffe://agentplane/runtime-proxy` identity. EnvironmentService must admit that identity to WatchRuntimeAssignments. The Runtime assignment watch remains read-only. The gateway does not call any binding or lifecycle mutation API.

The Bazel image target is `//agentplane/environments:runtime_gateway_image`; its image name is `agentplane-runtime-gateway`.
