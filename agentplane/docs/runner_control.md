# Runner control

The runner serves native gRPC on one private listener: `EnvironmentRuntime`, `HarnessHost`,
`Executor` and standard gRPC health. The Sandbox owner, Environments proxy and Runtime Gateway reach the listener at the workload's
Pod IP and runner port. KubeVirt forwards the port into the guest. The caller's SVID limits
its methods. History ingress travels outbound separately.

Runner configuration requires `control.listen_address` and `control.security.mode`; the Environments proxy
requires the matching `environment_service.runtime_proxy.runner_security.mode`. Each explicitly selects `mtls` or `insecure`. `mtls`
requires a `tls` block with absolute `cert_file`, `key_file` and `ca_file` paths, or a local
`workload_api_socket` Unix URI. A file-backed block may add `client_ca_file`, which then alone
verifies the client certificates this side serves; `ca_file` keeps verifying its own chain and the
servers it dials. Firecracker Runtime selects the Workload API; the proxy uses
projected files. Source forms cannot be mixed. `insecure` rejects a TLS block. Missing/unknown modes and partial or contradictory configuration fail startup.
The service definitions are `env/runtime/control/environment_runtime.proto`, `harness_host/harness_host.proto` and `env/runtime/execution/executor.proto`;
`proto/environment_runtime_state.proto` defines the facts published by `EnvironmentRuntime.WatchState`.

## State observation and fencing

Each Sandbox has [one reconciler](../controlplane/environments/README.md#reconciliation-and-handoff).
The owner's [binding observer](../controlplane/environments/internal/runtimecontrol/observer.go)
calls `WatchState(observe_only=true)` directly. Its narrow SVID grants no command or Executor
authority. The request names the Sandbox UID and workload Pod UID (the virt-launcher Pod
for a VM). Runtime adopts that binding for its process lifetime and returns a fresh boot ID
per process. A reconnect may repeat the binding. No caller can replace it.

The controller closes the direct stream after one authenticated frame. Only a
[matching Gateway observation](../runtime_gateway/SPEC.md#controller-lifecycle) supplies
bootstrap, quiesce, setup, idle and blocker facts for reconciliation. The controller checks
Sandbox, Pod and boot on each frame and fences old callbacks by watch generation.
Takeover starts fresh watches and idle timers. A disconnect retries after one second.
After 30 seconds without a frame, idle eligibility lapses. Connectivity status has a
further minute of grace. Reconnect starts a full idle timer even for an unchanged idle
timestamp. Bootstrap failure stays terminal for the incarnation. Persisted quiesce attempts
survive takeover. A published incarnation must seal before stop or deletion even if unobserved.

## Runner proxy

[Each replica](../controlplane/environments/runtimeproxy/SPEC.md#runtime-observation-and-independent-replica-connections)
verifies its own connection to Runtime. Match the current Sandbox, Pod and boot before forwarding.
A lost stream on one replica leaves other replicas' connections and admitted Runtime work intact.
Never replay an uncertain mutation through another replica. See [receivers](#environments-receiver).

## Event ingress

The SandboxTemplate sets one `ingress.target` for every Session journal in its Sandbox. The
Runtime pushes to that endpoint independently of control RPCs. Deployments that keep History
use the [History ingress transport and writer binding](../history_service/README.md#runner-ingress).
A deployment can instead implement [`SessionJournalIngress.Push`](../history_service/api/ingress/session_ingress.proto)
with its configured authentication. Downstream fan-out belongs to the ingress.

The Runtime opens one stream per Session at startup, on creation, and after stream loss until
the seal is acknowledged. The streams share a connection, so one Session's catch-up does not
hold up another Session's delivery or commands. Every call starts with an `Attached` snapshot.
The ingress replies with the committed cursor, then the Runtime streams the remaining journal
in order and sends the seal after its last entry. History accepts exact replays, so a lost
acknowledgement can be recovered by reconnecting.

The [Runtime ingress client](../env/runtime/ingress/client.go) limits entries in flight and
checks acknowledgements against the local journal. It treats an initial acknowledgement beyond
the local tail as `FAILED_PRECONDITION`. Remote failures retry per Session through
[the shared stream backoff](../env/runtime/stream/retry.go), with the maximum delay for
`PERMISSION_DENIED` or `FAILED_PRECONDITION`. The Runtime persists the latest acknowledgement
and keeps the journal entries on its state volume. Unacknowledged lag is bounded by that volume.

`Quiesce` closes admission and starts draining and sealing the journals. `WatchState` reports
`quiesced` once all Sessions have closed locally and any Sessions without a movable journal
have received their seal acknowledgement. New native Sessions on scoped HarnessStores with a
continuation can leave export to the successor. Repeated `Quiesce` requests continue the same
operation. The Sandbox Controller retries an unfinished request at its one-minute deadline
and reconciles sooner on an observed stage change. The persisted request time survives a
Controller restart. A retained Session blocks deletion of its HarnessStore. A Runtime that cannot report
leaves the Sandbox sealing for the operator.

## Lifecycle operations

[HarnessHost](../harness_host/README.md) owns Session creation, commands and live status. See the
[Runtime Session protocol](../env/runtime/docs/session_protocol.md#commands-and-effects) for
admission, effects and same-ID retry.
[Executor](../env/runtime/execution/SPEC.md) owns native process and file operations.

During `Quiesce`, Runtime waits for running Session setup and Sandbox bootstrap to finish.
Final admission closes before the journal seals described above.

## Authentication and incarnation binding

Environments and the Runtime Gateway dial Runtime over mTLS as
`spiffe://agentplane/runtime-proxy`. The Sandbox owner's direct observation uses
`spiffe://agentplane/sandbox-controller`. A bearer cannot replace a certificate.

Standalone behavior tests can explicitly select insecure transport at both endpoints. It supplies
plaintext without peer authentication; it never fabricates a certificate identity. Live Sandbox/Pod/VM
ownership and incarnation validation, Sandbox/incarnation/boot-ID fencing and command admission
remain enforced.
Every Sandbox incarnation gets a credential; k3s keeps real cert-manager/trust-manager and
mTLS in every stack. Bad mTLS credentials never trigger an insecure retry.

Each Environment Runtime
certificate has exactly one URI SAN, its WorkloadCredential's
`spiffe://agentplane/<namespace>/<sandbox-name>/<credential-id>`.
Certificates must chain to the configured trust roots and permit the peer's client/server EKU.
A CA-valid certificate with the wrong URI is rejected.

Before each workload incarnation the Sandbox Controller requests a credential through the
Sandbox's [WorkloadCredential](workload_authentication.md#workload-registrations); the Policy
Controller mints its ID and cert-manager issues its certificate into a distinct Secret. The workload carries that ID. Proxy authorization checks the current Sandbox UID, current incarnation Pod, owner
chain and credential ID. VM authorization checks the launcher, VMI and Sandbox-owned VM.
An old credential ID never authorizes a replacement workload. Names and addresses
are not identity evidence.

Both ends trust the [workload CA](workload_authentication.md#the-workload-ca) alone.
A leaf signed by the cluster internal CA fails even with the expected URI. This also applies
to the Firecracker guest's Workload API bundle. [Runtime](../env/runtime/control/server.go)
limits the Controller SVID to observation and requires the Runtime proxy SVID for commands.
Pods use projected credential files; KubeVirt guests use a mounted Secret filesystem. Firecracker
launchers stream the same material through the host-initiated vsock Workload API to the root guest
agent, which serves Runtime through its restricted Unix socket. Runtime retains pinned credential
snapshots shared by its control server and History client until joined shutdown. Both ends verify
the peer with go-spiffe against their current roots and authorize exactly the expected SPIFFE ID
and EKU. Replaced files and streamed updates provide credentials for subsequent TLS handshakes. Every control call
and observation snapshot rechecks the peer leaf's validity period. Established gRPC connections close
when either selected leaf expires, so a persistent channel reconnects with rotated credentials. A
connection keeps the roots it was verified with until it closes. Workload deletion or replacement is
checked on continuing observation.

The certificate authenticates the Sandbox workload, not every process within it. Code able to read
the runner's private key can act as that workload. No runner certificate authenticates as the
Runtime proxy, and certificates do not replace command authorization or journal deduplication.

## Heartbeat and liveness

[Runtime](../env/runtime/control/server.go) sends snapshots on change and heartbeats every
10 seconds. A heartbeat timeout, stream failure or lost authority ends the observation.
For a current workload the observer reconnects. A live stream establishes connectivity only.
Check harness readiness, command admission and execution separately. A disconnect leaves
the outcome of admitted work uncertain.

## Path through the egress proxy

```mermaid
flowchart LR
    SECRET[(runner credential Secret)]
    subgraph POD[Sandbox Pod]
        RUNTIME[Environment Runtime]
        SIDECAR[egress-sidecar]
        WORKLOAD[workload and executor<br/>no Secret mount]
    end
    PROXY[egress proxy forward listener :8888]
    DEST[policy-approved external destination]
    PLATFORM[first-party service TLS listener]
    SECRET -->|same projected files| RUNTIME
    SECRET -->|same projected files| SIDECAR
    SIDECAR -->|TLS ClientAuth SVID| PROXY
    RUNTIME -.->|History TLS over CONNECT| PROXY
    PROXY -->|policy and credential substitution| DEST
    PROXY -.->|opaque TLS tunnel| PLATFORM
```

Runtime control uses direct mTLS outside HTTP interception. The same per-incarnation
certificate permits server auth for control and client auth for egress. The central
proxy uses impersonation for policy-granted Kubernetes ServiceAccounts. Through opaque
tunnels first-party services verify their own peers.

For the standard runner Pod, the controller mounts one projected Secret, the cluster trust bundle
(`ca.crt`) and the workload CA (`workload-ca.crt`) into the Environment Runtime and egress sidecar; workload and executor containers do not mount it.
Custom runtime-only templates remain supported and receive the projection only in Runtime. For KubeVirt, the guest Runtime reads the same
Secret from its existing root-only virtiofs mount and each bundle from its own virtiofs mount, while the launcher relay gets a projection of that
Secret into its own sidecar mount. For Firecracker, the launcher and relay receive the projection;
the guest Runtime receives the streamed Workload API source, and workload programs cannot read
either the host projection or the root-only guest socket.
Kyverno checks the VM's accepted-credential annotations against the current VMI UID and credential
label before injection. It reads the VM and VMI, not the Sandbox record or Secret. A missing accepted credential
fails mutation, so KubeVirt retries after the binding is recorded instead of admitting a Pod with
a placeholder Secret name. The sidecar verifies the proxy's fixed SPIFFE identity; the proxy
checks the Runner client identity against current Sandbox/incarnation state.

The [sidecar routes](../egress/README.md#sidecar-routes) distinguish local gRPC from
HTTP origins. Runtime opens its own authenticated History stream through CONNECT.

## Environments receiver

- [Control plane](../controlplane/README.md) at `sessions:8080`. Verify
  `spiffe://agentplane/session-dispatcher`. Each replica serves Dispatcher and
  EnvironmentService independently of Sandbox ownership. App, Actions and managed
  CLIs use EnvironmentService. Dispatcher uses its local API for inventory and automatic wake.
  Enable [status and lifecycle forwarding](../controlplane/environments/SPEC.md#optional-runtime-lifecycle-and-diagnostics-receiver)
  on this listener only after deploying a compatible reader.
- [Runtime Gateway](../runtime_gateway/SPEC.md) at `runtime-gateway:8082`. Verify
  `spiffe://agentplane/runtime-proxy`. Sessions calls HarnessHost, Central Sampler calls
  Executor and the controller uses GatewayLifecycle.

[Forwarding grants](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization)
require exact service peers and methods. Bearers, workload Identities and delegation
grant no forwarding authority.

## EnvironmentService diagnostics

`GetRuntimeDiagnostics` gives the App service peer a live snapshot with Environment UID,
workload incarnation, boot ID and observation time. Environments uses its private fenced Runtime
transport and checks the live Sandbox incarnation before and after reading. Offline state returns
an unavailable error and never triggers wake. The [Environments contract](../controlplane/environments/SPEC.md#live-runtime-diagnostics)
defines its authorization and freshness. The App uses this RPC for on-demand Runtime diagnostics.
Session running marks and the archive guard read Dispatcher activity.
