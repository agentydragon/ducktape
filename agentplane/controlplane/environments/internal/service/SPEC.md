# EnvironmentService SPEC

## Purpose

Own Environment creation, management mutations, discovery and observation in the Environments
binary. List/get/watch return facts needed to choose a target and prepare a Session
request. All read and watch methods return the same `EnvironmentDescriptor` contract. `ResumeEnvironment`
delegates guarded mutation to the lifecycle manager. Creation and policy mutations use private
Kubernetes access; no method attaches a Session or grants authorization.

## Descriptor shape

Every list, get, and watch descriptor groups its facts by purpose. `configuration` contains the
[spec](#environment-specs) and Session setup values, including workspace guidance, instructions, runtime
choices, preset, wake/idle-suspend policy and desired running state. `observed_state` contains canonical
controller-reported readiness, conditions, operating mode, phase, incarnation and quiescence,
runner kind, workspace claim and layout, suspension facts, and deletion request time. A suspension
at wake generation zero has explicit presence. Credential material and internal routing state stay
private to the controller.
`actions` contains caller-specific resume availability and the eligibility, generation, and token
used to request an explicit resume. `kubernetes_diagnostics` retains the
current-incarnation Pod projection, including the raw Pod status consumed by the frontend's
conditions and container diagnostics. Raw Kubernetes status supplements `observed_state`; it does
not replace its canonical fields.
`identity_uid` projects the Identity incarnation the Environment spec binds, if any. It is a requested
binding, not proof that a current or prior runtime used that Identity. PolicyService has the Identity's name.

## Caller and object authorization

- List, get, both watches and explicit resume admit workload SVIDs naming the exact live Identity.
  Exact service SVID grants independently admit readers, managers, direct creators and operators.
  Kubernetes bearer credentials are rejected, including mixed SVID/bearer requests. The receiver
  performs no TokenReview. Typed Actions service delegation is opted into by exact full method name;
  its effective Identity never inherits the actor's direct roles.
- [Identity inventory](service.go) includes the caller's own Environments and targets
  covered by an explicit [`read` grant](../../lifecycle/policy.go). Self-read remains
  available during policy outages. Inventory confers no Dispatcher write, Runtime
  proxy or resume authority. [Grant tests](environment_grants_test.go)
- A [bound Identity](../environmentreader/reader.go) must still match its stored name and UID.
  Recreating the name cannot restore access through the old binding.
- Exact configured service readers may read the entire namespace, including creation and deletion
  regardless of workload placement. This grant never crosses Identity delegation.
- Resume independently checks the exact target and explicit authority through the lifecycle manager.
  Direct configured service operators keep requested-stop resume.
  An Identity needs a matching `environment` rule with `resume`, including for an operator-requested
  stop. Automatic wake respects all requested stops. Read permission alone does not
  authorize resume. Ordinary ServiceAccount self-resume remains retired. Missing grants are hidden
  as `NOT_FOUND` when the Identity cannot read the target, otherwise `PERMISSION_DENIED`. A matching
  grant can authorize a resume without granting inventory access.
- Suspend checks the exact target the same way: an Identity needs a matching `environment` rule with `suspend`.
  The wake-on-send and idle suspend settings need `configure`. Direct service callers need the corresponding RPC grant.
  Missing grants are hidden as for resume.
- Direct service callers and admitted delegated Environments admin Actions retain their management
  authority. An Identity calling directly or through method-scoped delegation may also create
  or delete with a matching Environment grant. A read grant alone never authorizes management.
- Identity create requires `create` selecting only `bound_identity: {self: true}`. The caller's live
  Identity UID must equal the proposed Environment binding. It can name a new Environment, the
  Kubernetes Pod backend with its CPU, memory and ephemeral-storage requests and limits, and
  two distinct Volume UIDs with claims for the workspace and harness store. Both Volumes must
  belong to the caller and have no Environment reservation, including a suspended or deleting
  Environment. The insert and both reservations commit together. A rejected attachment commits
  nothing. This path cannot allocate Volumes, select a pool, template or preset, select a VM,
  or set wake-on-send or idle suspend at launch. Change those settings with `configure`.
- Agents call CreateEnvironment directly as themselves (Edge, Sampler, or CLI). The reflected
  Action with a named Identity cannot name the requesting agent's own Identity.
- Create records the authenticated creator and original request. An identical retry by the
  same caller can recover the same UID; a different caller or request cannot adopt the name.
  The controller checks the Identity claim before starting the Environment. A claim neither
  grants authority nor excludes other Environments from using the Identity.
- An Identity needs a `delete` grant on the exact target. The same selectors and missing-grant
  behavior as suspend apply. Create does not grant delete, and delete does not grant suspend.
  A create without a matching grant returns `PERMISSION_DENIED` without looking up the name.
  Delete retains the Volumes for reuse after teardown.
- Suspend, delete and policy changes [take an Environment UID](../../api/environment_service.proto)
  and fence writes on the live record UID and resourceVersion. Delete requires reported
  suspension. Reconcile uncertain outcomes against the same intent before retrying.
- `SetEnvironmentIdentity` changes or clears `spec.identity` with a UID/resourceVersion-fenced write.
  The current Environment must report `stopStage: Stopped` (or have no first status report);
  otherwise the change fails `FAILED_PRECONDITION`. Retained Sessions do not prevent rebinding and
  keep their recorded Identity. Dispatcher rechecks the live Identity
  at admission, placement and command delivery; their next command fails `execution_identity_changed`.
  On bind, the service registers a claim on the selected Identity and stores both its name
  and UID in the Environment spec. A same-name replacement has a different UID.
- Workspace and state volumes carry over a rebind: their [Identity](#volume-identity) becomes the new one in the same
  write, and the next Identity reads whatever the previous one left, including privileged files. Accepted risk
  (operator, 2026-11-10); the app warns when an identity change is requested (`frontend/environments/identity.tsx`).
  Unbinding leaves the Volumes with the old Identity.
- `GetEnvironment` and `WatchEnvironment` take the Environment UID. Identity
  callers get `NOT_FOUND` for missing, replaced, deleting or unreadable targets.
  Broad service readers may see targets during creation and deletion.
- Identity list uses the last visible Environment name as a lexical cursor. A cursor
  can skip items but cannot widen visibility.
  Identity descriptors omit execution-account and automatic-wake authority facts. Resume eligibility,
  generation and token are exposed only while an explicit grant currently authorizes resume. Broad direct readers
  may continue a page using the Kubernetes continuation token because their grant covers that
  namespace.

Delegated calls keep the Actions actor separate from the effective Identity. They receive the same
current `spec.identity` name and UID checks as direct Identity calls. The dispatcher still rechecks
identity at Session admission. Discovery is not an authorization lease and is not a substitute for
mutation-time checks.

## Independent Volumes

Each Volume RPC accepts the configured direct services and admitted delegated Environments admin Actions.
Ordinary Environment create and delete grants do not authorize Volume RPCs.

The App watches these volumes on the Volumes page and fetches them automatically on the Environments page. A reservation
reports the Environment UID even while it is suspended. The launch
form offers unattached Bound and Pending claims; creation checks the requested
slot and layout again. The App requires operator login for Volume routes.

`WatchVolumes` subscribes to committed record changes and Kubernetes PVC changes
before listing the initial inventory, which it sends as one upsert per Volume followed by
`caught_up`. Afterwards it sends individual upserts and removals keyed by Volume UID. Each
change triggers a new read of the record, reservation and pinned claim. An interrupted source
ends the stream; reconnecting opens a replacement inventory.

Use an authorized manager SVID as described by `agentplane environments --help`.
For example, `agentplane rpc environments ListVolumes '{}'` lists one page (continue with
`afterUid`). Use `GetVolume` with `uid`, or `CreateVolume` with `uid`, `identityUid`, `purpose`, `layout`,
`poolUid` and `capacityBytes`. For `CreateEnvironment` supply `name`, `actingIdentityUid`
and a [`spec`](#environment-specs).

A HarnessStore supplies the state volume at `/state`. The controller passes its Volume UID
in `launch.pb`. Suspension preserves the claim.
A replacement can attach the retained HarnessStore and continue its Sessions.

### Environment specs

`CreateEnvironment` requires a `spec`:

```yaml
name: review-1
actingIdentityUid: IDENTITY_UID
spec:
  workspace: { volumeUid: WORKSPACE_UID }
  harnessStoreUid: HARNESS_STORE_UID
  kubernetesPod:
    resources:
      requests: { cpu: 250m, memory: 1Gi, ephemeralStorage: 2Gi }
      limits: { cpu: "2", memory: 8Gi }
```

- Both Volumes are required. They belong to Agentplane, so they are outside the backend's own settings.
- `resources` apply to the container where commands run, as Kubernetes quantities. `ephemeralStorage` is
  optional. Quantities must be positive, and no request may exceed its limit. Agentplane fixes everything else
  about the Pod; unknown fields are refused.
- `kubernetesVm: {}` in place of `kubernetesPod` runs a VM. It has one fixed size, and its workspace needs layout
  `VOLUME_LAYOUT_BLOCK_FILESYSTEM`. Every other workspace, and every harness store, is a
  `VOLUME_LAYOUT_DIRECTORY_TREE`.
- `configuration.spec` returns the stored spec, with quantities in canonical form.

### Storage pools

An Identity with a PolicySet rule `{type: storage_pool, operations: [read]}`
can read every pool, including its StorageClass, ceiling and aggregate usage:

```sh
agentplane rpc environments ListStoragePools '{}'
agentplane rpc environments GetStoragePool '{"name":"builds"}'
```

Pass `nextAfterUid` as `afterUid` for another page. The rule grants no Volume
access, mutation or keyed create recovery. A delegated call needs a separate
actor grant for that RPC and checks the effective Identity's read permission.
The Action Service may list pools through an approved Action.

A manager selects a UID from `ListStoragePools`. Every explicit `CreateVolume`
requires `poolUid`. Retry with the original request. Read the original pool UID
from `volume.poolUid` and the resolved class from `volume.kubernetes.storageClass`.
A pool fixes its StorageClass for life on the service's single Kubernetes client.
A different class requires another pool.

`CreateStoragePool` requires a name, caller-scoped idempotency key and spec.
`GetStoragePool` by name accepts the create key for recovery. Updates and deletion
require the pool UID. Name reuse never reuses a UID. An absent `ceilingBytes`
means unlimited; zero blocks new requests. A ceiling cannot fall below usage.
A pool with any active Volume cannot be deleted.

The pool serializes reservations in PostgreSQL before Kubernetes provisioning.
`requestedBytes` sums active requests including unpinned, pending, detached,
missing and deleting Volumes. Only retirement after confirmed PVC absence
ends a charge. The service never waits for physical storage reclamation:
a Retain PV may still hold data. A pool confers no authority to use a Volume.

Every Volume belongs to a pool. Retired rows keep their UIDs so a late retry
cannot recreate storage under an old UID.

The existing database still requires a resolved class on every Volume. Move
it to Kubernetes-specific storage and retire that constraint before adding a
second backend. A PVC pin is optional during provisioning, so the resolved
class must be available even without a pin.

### Volume Identity

Each Volume belongs to one Identity, named by `identity_uid` on `CreateVolume`, which must be a live Identity
(`INVALID_ARGUMENT` otherwise). A Volume attaches only to an Environment running as its Identity; another
Environment's `CreateEnvironment` fails `FAILED_PRECONDITION`. When an Environment is rebound, its attached Volumes
move to the new Identity with it. A Volume never moves on its own, and its Identity's deletion is not blocked by it:
a Volume of a deleted Identity can only be deleted.

### Volume creation and recovery

Each create supplies a stable UUID, its Identity, a nonzero VolumePurpose and VolumeLayout, a pool UID
and positive capacity in bytes. For example, a workspace can request HDD storage
and a harness store SSD storage. Both request ReadWriteOnce. BlockFilesystem uses
block mode; DirectoryTree and RawDiskImage use filesystem mode.

Retry the same UUID and request after a lost response. The service serializes
attempts and records a random provisioning ID before creating the PVC. Until the
PVC UID is pinned, a retry can recover a matching claim with that provisioning
annotation. A name alone never establishes ownership. Unconfirmed creates from
before this migration still require operator investigation. Once pinned, even
a missing claim cannot be recreated by retrying. Get and List check pinned
claims against Kubernetes. The nested `kubernetes` backing carries the claim namespace,
name, UID, storage class and state. Bound does not verify the data inside the volume.

TODO: Join the disk usage metrics we already collect in Mimir to Volume objects
and report usage alongside requested capacity. Match samples to the pinned PVC
identity so a replacement claim cannot inherit the previous claim's usage.

Deletion uses the pinned UID as a precondition. Retry while the PVC is terminating.
Once the PVC is confirmed absent the service retires the UUID, so a delayed create
cannot recreate the storage. Existing Environment-owned claims are outside this API.
In the shared Sessions database, an open Session's continuation prevents deletion of its
HarnessStore, even after the Environment is deleted (`FailedPrecondition`). Closed and
archived Sessions do not: they cannot attach, and the Dispatcher refuses to reopen a
Session whose HarnessStore is deleting or retired. A HarnessStore whose pinned claim is
missing holds no data to resume from, so no Session blocks its deletion.
HarnessStore deletion returns `Unavailable` until the Dispatcher migration verifies
the continuation index and enforces it on writes.

The [spec](#environment-specs) on `CreateEnvironment` names both Volumes.
Their UIDs must be canonical and distinct. Each Volume must have a pinned
claim in the managed namespace, the purpose and layout the spec needs, and the Environment's Identity.
Allocate each new Volume in a pool with `CreateVolume`
or reuse a compatible retained Volume. A launch never allocates Volumes.

Use the app or a reviewed `environments/CreateEnvironment` with the required Volume UIDs and an existing Identity.

The Environment insert reserves both requested Volumes atomically. Reservations are
exclusive and immutable through suspension and teardown. Removing the Environment row
releases them without deleting the claims. A Volume deletion reserves the Volume
before calling Kubernetes so no new attachment can race the delete. The service briefly
rechecks the pinned claim while Kubernetes removes it. Only confirmed absence retires
the Volume. If removal remains unconfirmed, a manager can retry the same Volume UID.

## Runtime diagnostics

`WatchRuntimeDiagnostics` sends an immediate observation and repeats the fenced read
five seconds after each delivery while the App stream is open. Each read has a ten-second
timeout. A failed read ends the stream. Neither diagnostic RPC wakes an Environment.

`GetRuntimeDiagnostics` is the reader-scoped live diagnostic read described in the
[Environments contract](../../SPEC.md#live-runtime-diagnostics). It uses replica-local fenced
Runtime transport and uncached Environment incarnation checks, separately from inventory and lifecycle
roles. The read has no wake or mutation effect.

## Runtime assignments

EnvironmentService publishes each Environment's expected Runtime endpoint even while every
gateway replica is down. The [record store](../recordstore/) keeps one typed `runtime_assignment`
row per Environment UID: generation, incarnation, dial address, expected peer URI, admission mode
and accepted boot. The Environment owner publishes accepted bindings; the
[Runtime gateway](../../../../runtime_gateway/SPEC.md) watches assignments and authenticates each Runtime
connection itself.

- The App and Runtime gateway can use `WatchRuntimeAssignments`. The App displays the current set
  on the Environments page. Only the App can list assignments or read one
  by Environment UID. Discovery grants no right to change a binding or submit work.
- When reconciling a draining assignment, the controller publishes a boot ID only from a fresh
  authenticated snapshot matching the current target, even if the workload has lost readiness.
  Draining still blocks new work. A previous assignment alone cannot establish the boot ID.
- An empty incarnation withdraws a route but keeps its generation. An absent assignment supplies no
  endpoint. Neither proves that compute stopped or that a disk is safe to move.
- The [watch](runtime_assignments.go) opens with one `upsert` per assignment, then `caught_up`. It
  reads the records again on every change and every five seconds, sends upserts and removals for
  what changed, and ends each read with `caught_up`. Consumers publish the opening only at
  `caught_up` and take each `caught_up` as proof that their view is current; an incomplete opening
  neither withdraws nor renews a route. Expiry of a disconnected replica's last view and
  generation checks are in the gateway contract.
- An assignment says where a Runtime should be. It does not attest that any gateway replica can
  reach it; reachability is local gateway evidence, and one replica's observation never authorizes
  another's calls.

## Snapshot reads and watches

`GetEnvironment` returns the current descriptor without waiting for a condition.
`GetEnvironmentIdentityRecord` reads the Environment's current registration from PolicyService on
demand. It returns an Identity subject only when the registration's holder is the exact Environment
UID. A missing registration, one without an Identity, or one held by another workload gives an
empty record; read failures are reported as unavailable. Credentials are revoked as workloads
stop, and no retained series is available, so this endpoint is not historical proof. `WatchEnvironmentIdentityRecord` follows the same projection through PolicyService,
including changes independent of Environment status. Each observation rechecks the exact target.
`WatchEnvironment` sends an initial `WatchEnvironmentResponse.environment` and subsequent complete
snapshots when descriptor facts change. Changes only to `observed_at` or unprojected Kubernetes
metadata do not emit a new snapshot. There is no readiness predicate or server-side readiness wait.

Observation depends on the control plane, not on a connection to the environment Runtime;
suspended targets remain observable. After authorizing the target,
[WatchEnvironment](watch.go) subscribes to Environment record changes and
watches Pods.
The service rechecks target UID and access after
assembling a descriptor. An already admitted Identity stream never follows a replacement target or
Identity. Credentials are reviewed before sends and periodically while idle; a valid credential
keeps its stream open.
Before returning a target-read error, the service reviews the admitted credential again;
if that review fails, its error ends the stream. Identity deletion or replacement that also
hides the target therefore ends a delegated stream with `PERMISSION_DENIED`.

This is a current-state subscription, not retained transition history. Intermediate states may be
coalesced. Reconnecting starts with a current snapshot and has no cursor. Source closure, expiration,
or failure ends the RPC with `UNAVAILABLE`; a client must reconnect to refresh its observation.
Missing, replaced or no-longer-accessible targets end with `NOT_FOUND`; deletion does so for ordinary callers. Last observations
remain observations of their recorded time; silence or disconnection does not assert readiness.
Client cancellation ends the stream and all source watches. Server writes have a five-second
backpressure bound. A blocked write ends the RPC with `DEADLINE_EXCEEDED` and is not retried.

## Collection watch

`WatchEnvironments` opens with one `upsert` per caller-visible descriptor, followed by `caught_up`.
A client replaces its prior set only at `caught_up`, including for an empty set; it discards an
incomplete opening on disconnect. Afterwards, `upsert` replaces one descriptor and `removed` removes
the given UID. A same-name
replacement removes the prior UID before upserting the new one. Visibility loss also removes an item.
Intermediate changes may be coalesced. Reconnecting opens a fresh set; there is no replay cursor
or transition history. The view spans Environment records and Kubernetes objects.
It has no globally atomic snapshot.

[Collection watches](collection.go) subscribe to record changes before listing
Environments. Reconnects require a fresh inventory. The service watches Pods and indexes current incarnation Pod names,
including VM Pods. Unrelated Pod events do not reread the inventory.
Visibility follows the same self, explicit read and service grants as list.
A missing or stale Pod is never substituted for the
controller-reported incarnation. Source loss ends the stream with `UNAVAILABLE`; the client
reconnects for a fresh snapshot. The admitted credential is reviewed before each frame and
periodically while idle, using the resolver's verdict cache. An expired or revoked credential ends
the stream; a successful review leaves it open. A stalled send is bounded by five seconds.

## Returned facts

Operator resource watches send a summary batch or a single Environment detail immediately,
then sample again 30 seconds after each delivery. Each read rechecks authorization.

- `target` is the Environment object's immutable identity; a runner Pod or VM incarnation UID is separate.
- Diagnostic fields include creation time, preset, controller lifecycle phase, idle
  suspension settings and blockers, controller conditions, and the current Pod. Pod diagnostics are
  present only when name, namespace, and UID match the controller-reported incarnation.
- `identity_uid` describes the recorded Identity binding. The default Pod
  ServiceAccount is shared and does not identify an Environment.
- Readiness and operating state come from the current Environment status; `observed_at` records when the
  descriptor was assembled.
- Explicit-resume eligibility checks a direct service's exact SVID and configured operator
  authority, or an Identity's live UID and current explicit grant. Identity descriptors expose
  `ALLOWED_IDENTITY_GRANT`, wake generation and token only while authorized. A policy-reader outage
  omits those optional facts without denying implied self-reads; explicit resume fails closed as
  `UNAVAILABLE`. Deleting environments remain visible to broad readers without resume eligibility
  or a token. Idle watches refresh caller-specific facts at the credential recheck interval.
- Automatic wake eligibility remains a separate assessment using `wakeOnSend` and Environments'
  configured wake-caller policy. Dispatcher reserves budget for the requester before calling `WakeEnvironment`.
- The descriptor's wake generation and opaque resume token bind an ordinary resume precondition to
  the observed Environment UID and generation. The token is not authority; the manager rechecks current
  identity, policy and state at mutation time.
- Runtime choices and workspace guidance are labeled `DEPLOYMENT_CONFIG` and come from `typed_specs` in
  EnvironmentService's published runtime catalog. Without it they are `UNAVAILABLE`; with no configured workspace path or
  runtime choices they are `ABSENT`.
- Workspace guidance reports whether the configured root is enforced as a cwd boundary.
  Discovery does not add a cwd restriction.
- Instructions are `ABSENT`; no platform prompt is reclassified as target
  instructions.
- Workspace guidance does not validate cwd. The Runner's existing behavior creates the requested
  cwd directory when needed; existing path policy remains owned by the runtime.

## Pagination and errors

`ListEnvironments.limit` is required and ranges from 1 through 100. Identity
callers page over visible Environments with a lexical name cursor; it cannot grant access to another
Environment. Broad readers can continue namespace pages; their grant permits seeing all names.

List, Get, and Get by name accept a `field_mask` relative to the Environment descriptor. In JSON, pass
comma-separated lowerCamelCase paths, such as `name,observedState.readiness,configuration.workspace`.
An omitted mask returns every field; an empty or invalid mask fails `INVALID_ARGUMENT`.
The UID is always returned, and the mask does not change visibility or the list cursor.

Malformed requests and nonempty cursors from ordinary callers fail `INVALID_ARGUMENT`. Object authorization failures fail
`NOT_FOUND`. Reads of the exact candidate or its live ownership fail closed with
`UNAVAILABLE` rather than returning partial facts.

## CLI

`agentplane rpc environments ListEnvironments '{"limit":50}'`, `get` and `resume` are documented in the
[Agent CLI](../../../../cli/SPEC.md#commands).

## Resume and ownership

`ResumeEnvironment` uses the shared [lifecycle contract](../../lifecycle/SPEC.md), including exact
service operator grants, Identity policy checks, generation-bound preconditions
and unknown outcome handling. List/get/watch remain read-only; resume permission is
evaluated independently.
`REQUESTED` means the desired running state was accepted, not that the environment is ready. The
Environment Controller remains responsible for startup and readiness.

Direct service SVIDs need the exact RPC in `service_caller_methods`. `service_operators` gives an admitted direct
caller explicit resume authority, including a requested stop. Delegated callers inherit neither grant.
`service_delegation` admits a service actor for its configured read methods and every
EnvironmentService Action method, using the live effective Identity. Only reads and
`ResumeEnvironment`, with the Identity's explicit resume grants, serve a delegated caller; creating,
deleting, Identity changes, pool writes and Volume calls require a direct service caller and refuse it. Delegation
never supplies operator authority or waives the resume token. This service's `wake_service_callers`
list grants automatic broker eligibility for EnvironmentService assessments and for service
requesters of `WakeEnvironment`. Dispatcher has a separate list and owns service wake budgets keyed
by exact SPIFFE ID.

The `WakeEnvironment` RPC grant admits exact direct service SVIDs. It is a brokered automatic-wake
contract, not delegation: the request names the requester whose delivery waits, and only that
requester's automatic-wake policy (`wakeOnSend`, the Identity's resume-policy opt-in, or a
`wake_service_callers` entry) can permit the write. The executor reserves its budget for the next
generation before calling, and the write is fenced on `expected_wake_generation`, so one reservation
advances at most one generation. A refused or stale call may still have spent that reservation.
Delegation cannot reach the method, and the wake grant implies no other RPC access. Create receipts retain the
typed service actor separately from the Action origin.
