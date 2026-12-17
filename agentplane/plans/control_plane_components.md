# Control plane components and interfaces

**Proposed design.** Keep Session delivery, placement, Environment lifecycle and storage
reservations in one control plane. Give the Runtime gateway its own deployment and drain
schedule. Use ordinary Go calls inside the control plane. A backend describes what a
particular installation can manage; its identity includes the cluster or daemon, not just
the driver name. See the [live migration sequence](control_plane_rollout.md).

```mermaid
flowchart TB
  User[App and API clients]
  subgraph CP[Control plane deployment]
    S[Session Dispatcher and delivery]
    E[Environment API and placement]
    L[Lifecycle worker and admission]
    V[Volume reservations and allocation]
    R[Route authority and Runtime observations]
    Q[Resource queries and warnings]
    DB[(Shared PostgreSQL via repositories)]
    subgraph K[Kubernetes backend in process]
      C[Compute: Pod, KubeVirt, Firecracker]
      P[Storage: PVCs and attachment evidence]
      M[Host metrics attribution]
    end
    User --> S
    User --> E
    User --> Q
    User -->|expected inventory and observed status| R
    R -->|durable assignments| DB
    S -->|reserve or wake| E
    S -->|resolve exact route| R
    E --> DB
    S --> DB
    E -->|commit then enqueue| L
    L --> DB
    L --> V
    V --> DB
    V --> P
    L -->|observe and converge| C
    L -->|bind, drain, seal| R
    Q --> M
    Q -->|guest samples| R
    M --> C
    M --> P
  end
  C --> API[Kubernetes API and KubeVirt]
  C --> FC[Firecracker supervisor]
  P --> API
  M -->|Prometheus instant query| MM[Mimir]
  Alloy[Node Alloy: kubelet and cAdvisor] --> MM
  L -->|request and bind credential| Policy[Policy and identity services]
  G[Runtime gateway replicas] -->|watch assignments| R
  G -->|report observations| R
  S -->|HarnessHost| G
  X[Sampler] -->|Executor| G
  G <-->|authenticated Runtime RPCs| RT[Managed guest or enrolled machine]
```

Arrows show calls and evidence flow. Managers and database repositories share a process;
they do not all run as leaders. Each API replica can serve reads. Keep one elected
Environment reconciler and the existing Dispatcher leases. A gateway replica knows what
it can reach; it cannot change desired state, reserve a disk or authorize a new boot.
The policy service remains the credential issuer. Keep Mimir access and Kubernetes grants
off the gateway. The merged management binary inherits those grants; test namespace RBAC,
admission restrictions and monitoring egress before handing it writes.

## What moves where

The first five refactors on `devel` introduced [workload reads](https://github.com/agentydragon/ducktape/tree/devel/agentplane/environments/internal/kubeobserve/),
[decisions](https://github.com/agentydragon/ducktape/blob/devel/agentplane/environments/internal/controller/workload_decision.go),
[claim operations](../environments/internal/volumebacking/),
[RuntimeTarget](https://github.com/agentydragon/ducktape/blob/devel/agentplane/environments/internal/controller/runtime_states.go) and
[KubernetesBackend](https://github.com/agentydragon/ducktape/blob/devel/agentplane/environments/internal/controller/kubernetes.go).
The latter still lives in the controller package. Changing a receiver did not remove
Kubernetes types from lifecycle decisions, API reads or the credential state machine.

| Component                     | Keep or grow                                                                                                                        | Move out                                                                                                              |
| ----------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| Dispatcher                    | Session identity, command receipts, queue, continuation and delivery leases                                                         | Resolve an eligible Environment and route through control-plane services; never inspect a VMI                         |
| Environment API and placement | Authorization, registrations, profiles, requirements, placement, desired generation                                                 | Delegate backend template validation and rendering; keep existing API representations at the edges                    |
| Lifecycle                     | Admission, wake budget, idle policy, shutdown barriers, desired versus observed state                                               | Move Pod phase, VM run strategy, launcher selection, child cleanup and checkpoint mechanics to the Kubernetes package |
| Kubernetes compute            | Combine `kubeobserve`, rendering, concrete workload decisions, watches, VM credential annotations and Firecracker supervisor access | Return typed facts and requests for authorization; receive no Session store, Runtime client or SQL handle             |
| Volume manager                | Volume purpose, layout, exclusive reservation, durable allocation token, pin and retention                                          | Move claim I/O and interpretation to Kubernetes storage. Keep the transactional parts of `recordstore` here           |
| Runtime authority             | Select the accepted identity, issue route revisions, consume authenticated facts, decide when to admit work                         | Move per-replica connectivity, streaming and transport from `runtimecontrol` and `runtimeproxy` to the gateway        |
| Resource service              | Exact-target authorization, per-source freshness, warnings and API formatting                                                       | Move Kubernetes joins from `service/resources.go` into a read-only host provider beside `resourcemetrics`             |

Start with consumer-owned Go interfaces in Environment management. Put small shared value
types in a leaf package. The composition root registers implementations by installation.
The lifecycle package must compile without Kubernetes, KubeVirt, Prometheus or controller-runtime
imports. Keep the existing Kubernetes-specific template schema: placement sees an immutable
profile revision and its guarantees; the selected adapter loads the exact revision through a
read-only catalog and validates it. Do not resolve a mutable template name on retry.

## Go boundaries

These are interface sketches. The identifiers below are distinct types even when stored
as strings. Persist provider-specific evidence in typed backend records keyed by assignment.
Only the backend interprets a Pod UID, VM UID, PVC name or Docker ID.

```go
type Assignment struct {
    Environment EnvironmentID
    Backend     InstallationID
    Epoch       AssignmentID  // changes on reassignment, even to the same installation
}

type Compute interface {
    Capabilities(ctx context.Context, profile ProfileRevision) (Capabilities, error)
    Observe(ctx context.Context, a Assignment) (ComputeState, error)
    Reconcile(ctx context.Context, intent ComputeIntent) (Progress, error)
}

// Explicit volumes survive a cold restart through Storage. Compute describes
// what else must survive suspend and resume. Firecracker preserves both.
type Continuity struct {
    WritableFilesystem bool // writes outside explicitly attached volumes
    LiveProcesses      bool // running processes and their memory
}

type ComputeIntent struct {
    Assignment
    Generation uint64
    Goal       Goal             // Running, Suspended or Removed
    Preserve   Continuity       // zero permits a cold restart
    Launch     *Launch          // fresh start only
    Expected   *WorkloadRef     // pins existing workload and incarnation
    Permit     *StopPermit      // required before disruptive steps
}

type Launch struct {
    Profile     ProfileRevision
    Credential  CredentialRef
    Mounts      []ReservedMount
    Bootstrap   BootstrapSpec
}

type ComputeState struct {
    Phase       Phase            // Absent, Starting, Running, Stopping, Suspended, RecoveryRequired
    Workload    *WorkloadRef     // resource identity can outlive execution
    Candidate   *RuntimeCandidate
    ObservedAt  time.Time
}

type Storage interface {
    Ensure(ctx context.Context, allocation Allocation) (BackingPin, error)
    Observe(ctx context.Context, pin BackingPin) (BackingState, error)
    ReleaseEvidence(ctx context.Context, a Assignment, pin BackingPin) (ReleaseState, error)
    Delete(ctx context.Context, pin BackingPin) (Progress, error)
}

type HostResources interface {
    ReadBatch(ctx context.Context, targets []ResourceTarget) ([]ResourceResult, error)
}
```

`Capabilities` describes supported suspend guarantees, storage layouts, placement constraints
and available readings. Effective permissions also require the caller's grant and the
Environment's management mode. Registering a laptop grants no compute authority. Its Runtime
can connect without a compute or storage driver. A Docker driver could implement cold resume
on retained mounts and reject process preservation. Reject an incompatible profile before
closing admission or spending wake budget.

`Observe` reads the current assignment, including any retained resources. Only a successful,
complete lookup can report absence. Return an error for a failed read, ambiguous ownership
or an incomplete inventory. Watch notifications enqueue keys, including on deletion;
relist after gaps and reread before acting. Keep raw diagnostics available to operators.

`Reconcile` takes one idempotent step. `Progress` distinguishes submitted, waiting (with a
retry deadline), blocked (with reason) and converged. Even a completed create does not
establish Runtime readiness. Compare the persisted assignment and generation under the
lifecycle writer fence, check the expected object and incarnation, and reject a different
intent at the same generation. Persist operation identity before issuing writes; after
timeout observe and match that identity before retry. Fence and drain outstanding calls on
handover. A database generation alone cannot cancel an accepted Kubernetes write. Keep
retired assignments until late effects have been reconciled.

## Kubernetes workload types

Kubernetes is one backend. Each installation explicitly enables the workload types
it accepts for new placements. For example, a cluster supporting all three would use:

```yaml
kubernetes:
  enabled_workload_types: [POD, KUBEVIRT_VM, FIRECRACKER]
```

Default new installations to Pod only. Generate the allowlist and templates from the
same chart settings, mapping `vm_sandboxes` and `firecracker_sandboxes` to their
respective types. Preserve existing opt-ins on upgrade. Enforce the allowlist inside
the backend even for templates submitted directly through the API.

Discovery checks availability; it never enables a type. For example, installing the
KubeVirt CRDs must not enable VM placement. If an enabled type lacks a prerequisite
(such as the VM or VMI API), report a readiness error for that type and reject new
placements with a specific reason. Keep other types available. Advertise capabilities
per profile so a Firecracker checkpoint guarantee cannot satisfy a Pod request.
Generic lifecycle code checks continuity, storage and placement requirements without
branching on Kubernetes workload types.

Retire a type in two steps. First stop new placements while continuing to observe,
resume, drain and delete existing assignments, including suspended guests. Keep the
required watches, credentials and permissions until the last assignment and its
cleanup are gone. Then remove the unused watches and grants. Test a Pod-only cluster
with and without KubeVirt installed, an enabled but unavailable type, and retirement
with a suspended guest.

## Compute and Runtime identity

| Driver      | Identity and authority                                                                                                                                                                      | Suspend and resume                                                                                                                                                                        |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Pod         | Match owner labels and Pod UID. Check resource version too before deleting an unscheduled launcher.                                                                                         | Seal the current Runtime, delete that Pod and wait for removal. Recreate on pinned storage with a fresh credential.                                                                       |
| KubeVirt    | VM UID identifies retained compute. VMI UID identifies an execution; require a unique live launcher controlled by that VMI. The launcher Pod UID remains the current transport incarnation. | Halt the VM, retain disks and wait for the VMI to disappear. Reissue credentials before starting it. A running VM may replace its VMI independently.                                      |
| Firecracker | Pin launcher Pod UID, supervisor phase and authenticated guest boot separately. A running launcher can contain a suspended guest.                                                           | Prepare suspend admission, request checkpoint and confirm suspension before thaw. Resume admission only after guest recovery. A lost launcher requires recovery; preserve the checkpoint. |

A stopping VMI can outlive its VM. Track it for teardown without authorizing a new route.
Distinguish a VM's DataVolume disks from managed workspace PVCs. Block a template change
that would discard a retained disk or reinterpret its contents. A workload spec change
alone never authorizes disrupting a running Session.

The backend emits a candidate address, incarnation and identity evidence. The control
plane asks Policy to issue and accept the exact binding, including the VM/VMI/launcher
chain where relevant. Only then may it publish a callable target. Keep credential bytes
out of the target. Keep today's namespace/name peer URI until the registration migration
has its own compatible rollout. Delivery uses this in-process interface:

```go
type Routes interface { // in-process authority, consulted by delivery
    Resolve(ctx context.Context, session SessionID) (VerifiedRoute, error)
    BeginStop(ctx context.Context, expected VerifiedRoute, mode StopMode) (StopPermit, error)
}
```

The [Runtime inventory API](runtime_inventory.md) exposes expected assignments to gateways
and operators through Get, List and Watch. Each gateway initiates discovery and separately
reports its own authenticated observations. The control plane joins those facts with
lifecycle state for diagnostics. Never send traffic to replica B on the strength of
replica A's connection.

Clients choose the gateway for new work and retain the original channel for
in-flight calls and operations tied to a held execution session. During migration
the proxy reports active calls by service and call type. Moving traffic requires
neither a replica admission switch nor a change to the Runtime's lifecycle state.
See the [client rollout](control_plane_rollout.md#2-extract-the-runtime-gateway).

`Resolve` requires the assigned incarnation, boot and committed Session continuation.
A new boot invalidates old calls and idle evidence. Preserve terminal bootstrap failure
for the incarnation. Reconnect must not replay a possibly delivered command.
`BeginStop` closes admission for the whole affected host, drains calls and collects
the matching Quiesce or PrepareSuspend receipt. Persist the barrier across retries.
A permit binds the assignment, desired generation, incarnation, boot and operation;
invalidate it on replacement. A lost connection is not a receipt. An already absent
workload needs explicit absence and recovery handling, not a fabricated receipt.
Keep existing HarnessHost, Executor and EnvironmentRuntime RPCs and their fences.

## Storage and recovery

1. In PostgreSQL, reserve each Volume for one Environment, including while suspended.
   Keep the HarnessStore reference per Session and plan recovery for every Session on a
   moving host. A reservation is distinct from a Kubernetes attachment.
2. `Allocation` carries the Volume UID, installation, durable provision ID, purpose,
   capacity, class, layout and filesystem. Call `Ensure` only for an unpinned allocation.
   Recover a lost create reply by verifying the same allocation token, ownership and
   spec on the actual PVC. Persist its namespace, name and UID before use. A same-name
   replacement or missing pinned claim blocks recovery. Never silently initialize it.
3. `ReservedMount` binds purpose, Volume UID, reservation revision, layout and exact
   backing pin. Recheck all before launch. Distinguish directory tree, raw disk image
   on a filesystem and block device with guest filesystem. Allow a matching pending
   WaitForFirstConsumer claim to get its first consumer. Pending does not prove mounted.
4. For transfer, require the shutdown barrier and positive evidence that the old writer
   can no longer use the backing. Check consumers, terminating workloads and applicable
   CSI detach evidence; when inconclusive hold the reservation. Reassign atomically.
   Reclaim separately: mark deleting, reject new reservations, delete by UID precondition,
   verify disappearance, then retire. Preserve existing Sandbox-owned claim cleanup rules.

Today `recordstore.EnsureClaim` holds a row lock over the create callback. Keep that
serialization until a dedicated change introduces durable allocation-in-progress state:
commit token and revision, perform I/O, then conditionally install the pin. Deletion
must wait for or recover that attempt; reconcile a late successful create by token
before retiring the row. Test crash before and after each commit and lost replies.

## Resource queries and Mimir

Preserve [the resource API](../environments/SPEC.md#sandbox-resource-readings). An
operator read never wakes compute. Resolve exact UIDs, batch at most 100 targets, group
by installation and namespace and issue one bounded Mimir instant query per group.
Return a result per target in request order. `ResourceTarget` includes assignment,
workload and pinned backings. Read backings even when compute is suspended. Keep the
query path independent of the elected reconciler. Resource metrics cannot establish
ownership, readiness, inactivity or permission to destroy anything.

| Source                            | Required join                                                                                                                             | What it measures                                                                        |
| --------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| cAdvisor via Alloy and Mimir      | Live Running Pod UID in cgroup path, container name and sample at or after the current container start                                    | Host working set and current container limit, including launcher overhead               |
| Kubelet via Alloy and Mimir       | Bound, non-terminating filesystem PVC with exact pin; sample no older than claim creation; combine fields from the same node and instance | Backing filesystem capacity, available bytes and inodes. Requests are allocation intent |
| Authenticated Runtime via gateway | Current Environment, incarnation, boot and fresh connection evidence                                                                      | Guest RAM and writable root, state and workspace mount readings                         |

Keep raw-image backing and guest filesystems separate. Block storage has no host
filesystem reading. Do not add guest RAM to a launcher working set. Preserve source,
resource ID, timestamp, units and missing values. Use the configured Mimir maximum age
(150 seconds in staging) and the 30-second guest limit. Keep disabled metrics as
`NOT_CONFIGURED`. When enabled, return partial results after a source failure and
generate warnings only from fresh samples. Test same-name reuse, container restarts,
replaced claims, old guest boots, unsupported CSI statistics and Mimir outages.

## Implementation order

Each row is a reviewable change or a small series. Keep the existing reconciler as sole
writer throughout. Begin with the normal Pod path and compare outputs before widening.

| Step | Change                                                                                                                                              | Evidence before moving on                                                                                                                               |
| ---- | --------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 6    | Introduce `Assignment`, `ComputeState` and a read-only observer. Translate existing Kubernetes evidence behind it.                                  | Compare old and new decisions on identical Pod, VM, launcher and deletion fixtures. Prove unknown cannot become absent                                  |
| 7    | Move placement guarantees, wake eligibility and stop admission into lifecycle. Keep the existing writer behind the adapter.                         | Fake compute and enrolled-only cases; reject unsupported suspension before side effects                                                                 |
| 8    | Introduce storage pins and attachment evidence at the boundary. Separate reservation policy from the PVC driver.                                    | Lost create, conflicting deletion, retained state, pending first consumer and transfer tests. Keep the row lock until the durable replacement is proven |
| 9    | Move workload decisions and rendering into Kubernetes compute, first Pods, then VM/VMI and Firecracker. Connect `Reconcile` to the existing writer. | Recover creates and deletes by identity, preserve retained disks and checkpoint recovery. Verify credential rotation and late-writer fencing            |
| 10   | Extract host attribution and guest sample lookup from the resource API. Can start after 6 and 8.                                                    | Compare detailed and batch results, warnings, query count and degraded sources                                                                          |
| 11a  | Publish [Runtime assignments](runtime_inventory.md) and the operator inventory.                                                                     | Expected targets remain inspectable with every gateway down                                                                                             |
| 11b  | Shadow assignment discovery in the existing proxy and report per-replica observations.                                                              | Verify parity, stale boot rejection, withdrawal, reconnect and operator diagnostics                                                                     |
| 11c  | Switch discovery inside the proxy before moving traffic to another deployment.                                                                      | Old Runtime compatibility, leader loss, revocation, rollback and drain rehearsal                                                                        |
| 12   | Extract the gateway and combine management, then migrate records.                                                                                   | Follow the [rollout gates](control_plane_rollout.md#2-extract-the-runtime-gateway) separately for each live switch                                      |

The first acceptance test for the boundary runs lifecycle against a fake compute driver
and storage provider, a real PostgreSQL repository and a local Runtime. Queue work on a
suspended host, lose a start reply, replace the Runtime boot during reconnect and prove
one wake, one delivery and no accidental storage release. Repeat the scenario with real
Kubernetes watches in isolation before moving production authority.
