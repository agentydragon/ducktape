# Runtime proxy connection and authorization contracts

Environments replicas serve EnvironmentRuntime on `controlplane:8080`. Callers pin
`spiffe://agentplane/session-dispatcher`. The standalone [Runtime Gateway](../../../runtime_gateway/SPEC.md)
serves HarnessHost and Executor on `runtime-gateway:8082`. Clients pin
`spiffe://agentplane/runtime-proxy`. Both deployments dial Runtimes, independently of the
Environment owner's binding observer.

## Runtime observation and independent replica connections

Every Environments replica resolves the current Environment and workload independently and opens a direct
`WatchState` to the Runtime on private port `9090`. It uses the Environment UID and current workload Pod
UID from Kubernetes and requires the response to match both identities and return a nonempty Runtime
boot ID. A VM's workload Pod is its current virt-launcher Pod. A watch can only observe the
incarnation already bound by the Environment Controller's authenticated direct watch; the proxy
cannot establish or advance that binding. Each replica can then serve the Runtime connection
locally.

Each forwarded RPC is fenced by the current Environment UID, workload Pod UID and Runtime boot ID.
Environments resolves the target from its inventory. The gateway uses a bounded assignment
snapshot from EnvironmentService. Both verify the Runtime observation locally.
Runtime rejects a stale Environment, workload incarnation or
process boot before admitting work. Loss of one replica's observation closes that replica's local
connection; it does not revoke another replica's connection or cancel Runtime-owned admitted work.
An uncertain mutation is never replayed after reconnect or failover.

A replacement observer waits for its predecessor to exit before publishing the new connection.
Dispatcher delivery Leases coordinate queue delivery independently of proxy connectivity.

## Destination and deadline

HarnessHost, EnvironmentRuntime and Executor callers name the Environment in the request field
selected by the method's `environment_route` option ([`routing.proto`](../../../proto/routing.proto)).
The proxies decode the request and read that field through [`environmentroute`](../../../grpc/environmentroute/);
they return `INVALID_ARGUMENT` for a missing UID. Environments returns `NOT_FOUND` for an unknown
UID; the Runtime Gateway requires a callable assignment and returns `UNAVAILABLE` when none is
available. Actions expose the Environment UID as an ordinary request argument.

Executor uses the top-level `environment_uid` for routing and checks the explicit incarnation in
`scope.expected_incarnation_uid` (see [Executor routing](#executor-routing)). `ListSessions` and
`GetStatus` may also set the incarnation fence named by the method option's
`expected_incarnation_field`. After validating the destination, the proxy returns `ABORTED` if that
optional fence differs from the current incarnation.

Runtime rejects a set route that names another Environment. Central Sampler requires the route
field to be empty; Dispatcher selects Runtime Gateway or Central Sampler from Session placement.
Runtime and Central Sampler refuse an expected incarnation without an Environment UID on methods
that name an `expected_incarnation_field`. Only the proxy writes the last-hop
`agentplane-{environment-uid,incarnation-uid,environment-runtime-boot-id}` headers, from the verified
Runtime connection. Callers do not send these headers. Forwarded calls retain the caller's deadline.

## Environment Runtime proxy authorization

Admission uses mTLS. Bearer metadata is refused even alongside an admitted certificate.

- The [gateway method grants](forwarding/gateway.go) admit Sessions for HarnessHost (including
  inspection and restore during handoff) and Central Sampler for Executor.
- On Environments, `environment_service.runtime_proxy.readers` grants EnvironmentRuntime
  `GetStatus`. The `controller_callers` list grants `Quiesce`. `WatchState` remains private to Runtime observation.
- Environments serves Executor and ProcessService only when `environment_service.runtime_proxy.identity_executor`
  is present. The [Session Dispatcher](../../session_dispatcher/component/server.go) reflects each
  registered service so the CLI and tool hosts can discover its methods. An empty block enables
  direct workload Identity calls. Its optional
  `service_delegation` grants exact actors permission to [delegate](../../../docs/delegated_authorization.md)
  on named methods. Staging grants Central Sampler the ten listed native Executor methods
  (session open, process operations and file reads). The Sampler sends the Session as provenance;
  this service grant trusts the actor to select the Identity. It does not verify Session ownership.
  New methods require a grant change. The separate `process_delegation` grant covers the annotated unary
  ProcessService methods together and rejects extra method names. Its `tool_hosts`
  flag admits MCP Edge with Connection provenance and Central Sampler with Session
  provenance. Neither grant admits a direct service call.

For each Identity call, including operations on held handles, Environments matches the live
effective Identity UID to the current Environment row before disclosing routing state.
A missing binding, empty UID or different UID returns `PERMISSION_DENIED`. The Identity name is for display only.
The same row must have a serving assignment matching the ready workload and authenticated
Runtime endpoint, peer, incarnation and boot. A queued command sent after rebind fails this
check even if the caller previously opened a stream. Each stream response rechecks credentials,
binding and connection. Revocation does not undo work already admitted.

Identity clients must omit `scope.attribution`. Environments supplies `identity_uid`
from the admitted caller. The standalone gateway requires Central Sampler's `session_id`.
These are distinct alternatives in [ExecutionScope](../../../env/api/executor.proto).
Workload certificates at the gateway return `UNAUTHENTICATED` even for the bound Identity:
only a service certificate can enter that path.

The unary [ProcessService](../api/process_service.proto) follows the same per-call Identity
binding check. Environments constructs the internal scope and forwards each operation over
the current authenticated Runtime connection. Start and write must have the same delegated
actors. No Environments replica holds a process attachment. The connection checks the current
Runtime incarnation and boot; the [backend lifetime](../../../env/runtime/execution/SPEC.md#caller-owned-processes)
in the process ID fences subsequent calls. The standalone gateway does not register ProcessService.

The backend provisionally restricts process access to the starting Identity or Session
until the operator decides whether to share processes within an Environment. This choice does not
change the binding check for direct or delegated callers.

Runtime Session creation and commands, including queued interrupts, are writes: the proxy
refuses forwarding once its inventory observes `Quiescing` or deletion. Diagnostics
remain available while quiescing, and the controller's authorized `Quiesce` can still complete the
seal. Inventory observation is asynchronous; this routing check does not make Kubernetes
`deletionTimestamp` atomic with Runtime admission.

### Managed Environment deletion

For ordinary managed deletion, the receiver barrier is the exact incarnation's completed Runtime
quiescence: every Session has closed final admission, sealed its journal and received History's seal
acknowledgement before the controller removes the workload. A request already past proxy routing
must still pass Runtime's admission gate. Runtime's initial lameduck permits exact-turn interrupts;
its final Session cutoff refuses new command IDs, including interrupts. Existing command IDs retain
journal reconciliation. Deleting an Environment's record or children by hand bypasses this managed
protocol and supplies no such proof. The
[deletion system test](../../../system_tests/scenarios/session_deletion.py) holds an interrupt after
routing, completes the seal, and verifies the receiver rejects it while preserving sealed History
and fencing a same-name replacement.

### Executor routing

A fresh Executor `OpenSession` may omit `scope.expected_incarnation_uid`. After exact Environment
resolution, the proxy verifies the current Runtime connection against the observed incarnation,
sets the forwarded scope to that incarnation, and returns it as `incarnation_uid` in the first
response. This permits initial binding without a caller-supplied incarnation. Resuming an execution
session and every unary operation still require an explicit incarnation fence. Missing, stale or
foreign Runtime connections cannot establish the initial binding; Runtime continues to check the
explicit fence forwarded by the proxy.

In staging, a native gRPC client in an Environment reaches
[`agentplane.executor.Executor`](../../../env/api/executor.proto) through the sidecar's
platform listener. The sidecar routes by service name to Environments. The request's
`environment_uid` selects the target, which must be bound to the caller's Identity.
Sessions sharing that Identity can use the same Environments.

Send `scope: {}` on
the first open and keep its stream alive. Use the returned `execution_session_id` and
`scope.expected_incarnation_uid` set to the returned `incarnation_uid` for `StartProcess`,
`WriteProcess` and `ReadProcess`. Supply the same `environment_uid` on every request.
Stdin and output chunks carry arbitrary bytes. Reflection supports discovery and unary CLI
calls; the CLI cannot hold the stream. Executor has no annotated Actions.

## Internal diagnostic reads

EnvironmentService uses `RuntimeStatus` internally with the exact Environment and an incarnation
from an uncached Environment read. This reuses the existing ready-Pod route and authenticated watch,
replaces outgoing metadata with the transport fence, and rejects a mismatched response boot ID or
an observation replaced/lost during the read. It grants no extra Runtime method to external callers.

## Contracted Runtime API

EnvironmentRuntime forwards only `GetStatus` and `Quiesce`;
`WatchState` remains the private observation transport. Session creation, commands and inventory
use HarnessHost exclusively. An old Runtime can keep serving until its Environment restarts: its
HarnessHost, lifecycle and diagnostic methods remain compatible. Calls to the removed
EnvironmentRuntime Session paths stop at Environments with `UNIMPLEMENTED` and never reach that
Runtime. An old Runtime's `GetStatus` can still contain field 2 (Session rows); Environments selects
only process, boot and lifecycle diagnostic fields before returning it, including through
EnvironmentService.GetRuntimeDiagnostics. Unknown legacy Session data is not forwarded.

## Standalone forwarding

Sessions sends HarnessHost commands and watches to `runtime-gateway:8082`. When configured for Gateway, Central Sampler
opens Executor sessions there and keeps the same transport for operations on their handles.
Both clients verify the Runtime proxy SVID. They do not retry a failed RPC on another route.
Both clients dial the configured Runtime gateway address.

Environments owns lifecycle calls and binding observation. The gateway admits calls from its [bounded local assignment snapshot](../../../runtime_gateway/SPEC.md). It never establishes a binding.
