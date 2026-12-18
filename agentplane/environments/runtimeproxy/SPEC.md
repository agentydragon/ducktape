# Runtime proxy connection and authorization contracts

Environments replicas serve EnvironmentRuntime and HarnessHost on `environments:8082`.
Executor registers when its own grant is configured. Callers pin
`spiffe://agentplane/sandbox-controller`. The outbound proxy uses `spiffe://agentplane/runtime-proxy`,
separate from the leader's incarnation-binding observer. Sessions reaches hosted HarnessHost
through this proxy.

## Runtime observation and independent replica connections

Every Environments replica resolves the current Sandbox and workload independently and opens a direct
`WatchState` to the Runtime on private port `9090`. It uses the Sandbox UID and current workload Pod
UID from Kubernetes and requires the response to match both identities and return a nonempty Runtime
boot ID. A VM's workload Pod is its current virt-launcher Pod. A watch can only observe the
incarnation already bound by the Sandbox Controller's authenticated direct watch; the proxy
cannot establish or advance that binding. Each replica can then serve the Runtime connection
locally.

Each forwarded RPC is fenced by the current Sandbox UID, workload Pod UID and Runtime boot ID.
Those values come from the proxy's live inventory (Kubernetes objects, with Sandboxes from their
Environments database rows when those serve reads) and its authenticated Runtime observation, never
from caller metadata. Runtime rejects a stale Sandbox, workload incarnation or
process boot before admitting work. Loss of one replica's observation closes that replica's local
connection; it does not revoke another replica's connection or cancel Runtime-owned admitted work.
An uncertain mutation is never replayed after reconnect or failover.

A replacement observer waits for its predecessor to exit before publishing the new connection.
Dispatcher delivery Leases coordinate queue delivery independently of proxy connectivity.

## Destination and deadline

EnvironmentRuntime and HarnessHost callers name the environment by sending
`x-agentplane-environment-uid` exactly once, with a non-empty value.

The proxy returns `INVALID_ARGUMENT` for a missing, repeated or empty value, and `NOT_FOUND` when no
environment has that UID. It resolves the UID through the Environments records, then checks for a
matching ready workload and callable local connection. Unavailable routing returns `UNAVAILABLE`.

Callers can also supply one non-empty `x-agentplane-incarnation-uid`. An empty or duplicate
value returns `INVALID_ARGUMENT`. After validating the destination, a changed incarnation
returns `ABORTED` before forwarding. Executor carries destination and incarnation in its
[typed request](../../env/runtime/execution/SPEC.md#ownership-and-admission); the proxy routes on the
destination's environment UID.
Forwarded calls retain the caller's deadline.

## Environment Runtime proxy authorization

Admission uses exact service SVIDs with no TokenReview resolver or proxy bearer audience.
Bearer metadata is refused even alongside an admitted service certificate. Workload Identity
SVIDs and delegation grant no proxy admission.

- `environment_service.runtime_proxy.session_callers` grants HarnessHost `CreateSession`, `FenceSession`, `SubmitInput`, `ChangeModel`,
  `ChangeReasoningEffort`, `InterruptTurn`, `ListSessions` and `WatchSessions`,
  to exact Sessions service actors. Dispatcher workers present their Sessions certificate across replicas; they replace
  outgoing metadata and never forward a caller's credentials. There is no startup TokenReview or own-Pod authentication
  read.
- `environment_service.runtime_proxy.readers` grants EnvironmentRuntime `GetStatus`
  process/lifecycle diagnostics, without command or wake authority. `HarnessHost.ListSessions` admits the union of `readers` and
  `session_callers`, pairing the existing inventory readers with Sessions' watch grant.
  `WatchState` remains private to proxy-to-Runtime observation.
- `environment_service.runtime_proxy.controller_callers` grants `Quiesce`, `PrepareSuspend` and `ResumeAdmission`.
- `environment_service.runtime_proxy.executor_callers` independently enables the Executor methods, including `OpenSession`.
  This does not create a Runtime Session or enter Dispatcher admission.
- Every grant defaults empty. Service roles carry no fabricated account UID or Pod identity.
  Dispatcher delegation and lifecycle wake authorization remain separate boundaries.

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
journal reconciliation. Deleting a Sandbox's record or children by hand bypasses this managed
protocol and supplies no such proof. The
[deletion system test](../../system_tests/suites/test_session_deletion.py) holds an interrupt after
routing, completes the seal, and verifies the receiver rejects it while preserving sealed History
and fencing a same-name replacement.

### Executor routing

A fresh Executor `OpenSession` may omit `scope.expected_incarnation_uid`. After exact Sandbox
resolution, the proxy verifies the current Runtime connection against the observed incarnation,
sets the forwarded scope to that incarnation, and returns it as `incarnation_uid` in the first
response. This permits initial binding without a caller-supplied incarnation. Resuming an execution
session and every unary operation still require an explicit incarnation fence. Missing, stale or
foreign Runtime connections cannot establish the initial binding; Runtime continues to check the
explicit fence forwarded by the proxy.

## Internal diagnostic reads

EnvironmentService uses `RuntimeStatus` internally with the exact Environment and an incarnation
from an uncached Sandbox read. This reuses the existing ready-Pod route and authenticated watch,
replaces outgoing metadata with the transport fence, and rejects a mismatched response boot ID or
an observation replaced/lost during the read. It grants no extra Runtime method to external callers.

## HarnessHost status version

HarnessHost inventory forwarding requires exactly one initial metadata value
`x-agentplane-harness-host-session-version: 1`. The proxy reads and validates the upstream watch
header before receiving any protobuf frame: older Runtimes serve `SessionSummary` fields that
collide with the new `Session` status. It forwards the verified marker with List and Watch responses;
missing, duplicate or unsupported versions return `FailedPrecondition`. Downstream status readers
must likewise validate the initial header before receiving frames, so an older proxy cannot make
an old Runtime appear compatible. Unavailable status must remain unknown to those readers.

## Contracted Runtime API

EnvironmentRuntime forwards only `GetStatus`, `Quiesce`, `PrepareSuspend` and `ResumeAdmission`;
`WatchState` remains the private observation transport. Session creation, commands and inventory
use HarnessHost exclusively. An old Runtime can keep serving until its Sandbox restarts: its
HarnessHost, lifecycle and diagnostic methods remain compatible. Calls to the removed
EnvironmentRuntime Session paths stop at Environments with `UNIMPLEMENTED` and never reach that
Runtime. An old Runtime's `GetStatus` can still contain field 2 (Session rows); Environments selects
only process, boot and lifecycle diagnostic fields before returning it, including through
EnvironmentService.GetRuntimeDiagnostics. Unknown legacy Session data is not forwarded.

## Assignment discovery canaries

After checking per-replica shadow comparisons, set
`environment_service.runtime_proxy.assignment_canary_uids` to the immutable Environment
UIDs to exercise on an mTLS replica. The default list is empty. Remove a UID and roll
the replica back to ordinary workload discovery to undo the opt-in.

A canary requires a complete assignment snapshot. The same observer queue handles
assignment and workload changes. Before dialing, the endpoint must agree with the
independently verified workload address, incarnation and credential. New calls also
require a synchronized watch, the generation from the current Sandbox read, and the
authenticated serving boot. Draining permits controller operations and continuation of
held execution sessions. RuntimeProxy receives periodic complete snapshots at the report
interval; the proxy expires synchronization after the report timeout without a complete
refresh, including when a watch silently stops delivering frames. Disconnects and control
plane failover therefore close admission until a fresh complete snapshot arrives. An
unsynchronized canary cannot start a new observer. Resync with an unchanged destination
reuses the current observer and does not replay or redial held streams. A completed
withdrawal stops the observer. No automatic fallback to the workload alone occurs during
a watch outage. To roll back a canary, remove its UID from
`environment_service.runtime_proxy.assignment_canary_uids` and roll the proxy; new calls
then use ordinary workload discovery while admitted streams continue on their existing
connection.

## Standalone forwarding and retirement

Before selecting a target, open **Sandboxes → Runtime assignments** and refresh across
multiple report intervals. Account for every ready replica of both deployments, including
both standalone gateways. Require fresh, synchronized reports from both `shadow/v1`
and `runtime-gateway/shadow-v1`. For a serving target require CONNECTED for every
replica at the same generation, incarnation, endpoint, peer and accepted boot. A missing
report or empty assignment list is insufficient evidence.

Deploy the assignment reader and gateway before enabling clients. The gateway rechecks
the current assignment through GetRuntimeAssignment on every call, using its RuntimeProxy
SVID. Only the App receives comparisons. The gateway never establishes a binding.

Each access switch mounts an optional operator-managed ConfigMap in the client’s
namespace. Its `environment-uid` key selects one immutable Environment UID in addition
to the startup lists (`harness_gateway_canaries` and `executor_gateway_canaries`).
Leave those lists empty during a live rollback test. Wait for kubelet projection on
each replica after changes; replicas may switch at different times. Missing or
unreadable files select no additional UID. A failed RPC is never retried on the other route.

1. Enable `harness_gateway_access`, then set the UID in `runtime-gateway-harness-canary`.
   Exercise a new command, a watch and a reconnect. Check delivery against the original command ID.
2. After HarnessHost succeeds, enable `executor_gateway_access`, then set the same UID
   in `runtime-gateway-executor-canary`. Exercise OpenSession, a process and a file handle.
3. Rehearse rollback by deleting the respective ConfigMap. Verify new calls
   use Environments while existing streams and handles finish on the original transport.
   Keep network access enabled until those transports drain. Never replay a dispatched
   command to test the other route.
4. Deploy readers before writing `runtime_gateway_default: true` in each client’s
   settings. Enable Sessions (HarnessHost) and Central Sampler (Executor) separately.
   This covers every Environment, including future UIDs. The setting supersedes the
   canary lists and projected UID. To roll back, remove the setting with both
   selectors empty and roll the affected client. Keep both servers serving during rollout.
5. Before removing either embedded service, verify every caller, including reconnect
   paths and newly created Environments, has migrated. An explicit UID list alone cannot
   guarantee this. Confirm every old replica is scraped and all series of
   `agentplane_runtime_proxy_active_calls` for that service are zero through the drain.
   Retire only that service's registration and grants. Preserve the shared listener,
   EnvironmentRuntime lifecycle RPCs and the controller's binding observer.
6. Once both services have drained, set `retire_embedded_runtime_services` in staging.
   To roll back after retirement, clear that flag first and verify every Environments
   replica has restored both services and their caller grants before changing either
   client's routing default.
