# Standalone Runtime Gateway observation

The Runtime Gateway starts beside Environments for the shadow-comparison stage of the control-plane rollout. It watches the controller-published Runtime assignments through EnvironmentService, opens an authenticated `WatchState` stream to each assigned Runtime, and reports its complete observation set through `ReportRuntimeObservations`.

The gateway reports the assigned Environment UID, workload incarnation UID, expected Runtime peer URI and boot ID observed on its authenticated stream. EnvironmentService compares each report with the controller-published assignment and exposes the result as a `RuntimeComparison`. A matching report is diagnostic evidence only. The Sandbox Controller remains the only component that binds an incarnation and accepted boot or changes admission.

The assignment watch is staged until `snapshot_complete`. On disconnect, the last complete inventory stays visible but is marked unsynchronized. A partial snapshot cannot withdraw a target. Runtime connections are authenticated with the configured RuntimeProxy SVID and the exact peer URI in the assignment. Empty or withdrawn assignments are not dialed. A Runtime heartbeat must carry the assigned Environment UID and incarnation UID plus a nonempty boot ID before the report marks it connected.

This stage does not serve Runtime proxy, HarnessHost or Executor methods. The configured gRPC listener serves health only. Existing clients continue using the Environments listener, and the chart must not redirect any client routes to the Runtime Gateway. The gateway reads no Kubernetes objects and has no database connection; assignment authority and observation comparison stay with Environments and the Sandbox Controller.

## Settings

The binary reads a strict settings file from `AGENTPLANE_RUNTIME_GATEWAY_CONFIG_FILE`. The `runtime_gateway` block contains the gRPC health listener, EnvironmentService target and client TLS, file-backed Runtime mTLS credentials, metrics and health-probe addresses, and optional report timing. Report defaults are five seconds between snapshots and a thirty-second timeout.

```yaml
runtime_gateway:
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
  report_interval: 5s
  report_timeout: 30s
```

The listener, EnvironmentService client and Runtime client use the `spiffe://agentplane/runtime-proxy` identity. EnvironmentService must admit that identity to `WatchRuntimeAssignments` and `ReportRuntimeObservations`. The Runtime assignment watch remains read-only. The gateway does not call any binding or lifecycle mutation API.

The Bazel image target is `//agentplane/environments:runtime_gateway_image`; its image name is `agentplane-runtime-gateway`.
