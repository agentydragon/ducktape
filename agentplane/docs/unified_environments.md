# One Environment API for Sessions and commands

**Proposal for review.** Extend the existing [EnvironmentService](../controlplane/environments/api/environment_service.proto).
Give an agent that needs a shell and a human launching a coding agent the same create request,
inventory, Runtime, command API and stop protocol. A caller may spend the entire lifetime of an
Environment running commands without opening a Session. Another may run a build,
start a coding Session and rerun the build on the same Environment. To keep that
option, attach a HarnessStore at creation.

**Every new Environment requires a Workspace Volume UID.** Create or select the
Workspace before requesting a Pod or KubeVirt VM, even for a single command.
Native Sessions also need a HarnessStore. Both Volumes outlive the Environment.

This develops the [Action box replacement direction](../action_service/docs/adr_action_sandboxes.md#replacement-direction)
and [command authority decision](../plans/service_and_storage_boundaries.md#who-can-run-commands-in-an-environment).
The [wire contract](#proposed-wire-contract), grants and [migration](#migration-and-acceptance)
below are recommendations. For the caller's view, follow [a coding Session](#an-agent-starts-a-coding-session),
[a shell command](#an-agent-needs-a-shell), [a build and a fix on the same checkout](#a-build-fails-and-the-agent-starts-a-session-on-the-same-checkout)
or [a browser launch](#a-human-uses-the-app).

## Where the two paths meet

Today [sandbox Actions](../action_service/sandbox/README.md) create a plain Pod from an offered
PodTemplate. They find it by caller and box name and run [bounded Bash via Kubernetes exec](../action_service/sandbox/exec.go).
[Orchestration](../action_service/orchestration_v1/launch.go) already calls EnvironmentService,
as does the [App client](../frontend/sandboxes/client.ts). These Environments use a PostgreSQL
record, controller, workload registration and Pod or KubeVirt VM. The [Runtime Gateway](../runtime_gateway/SPEC.md)
already routes typed Executor calls for the central sampler.

Keep one owner for each decision.

| Caller wants to                          | Public entry point                                                                    | Owner and evidence                                                                   |
| ---------------------------------------- | ------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| Choose who acts and grant permissions    | [PolicyService](../policy/api/policy_service.proto)                                   | Identity, claims, PolicySets and bindings                                            |
| Allocate, discover or retire storage     | EnvironmentService Volume methods                                                     | Volume, provisioning evidence and exclusive reservation                              |
| Create, inspect, stop or delete compute  | EnvironmentService                                                                    | Environment UID, accepted spec, lifecycle and observed workload                      |
| Start, inspect or interrupt a process    | EnvironmentService command methods below                                              | Environments records dispatch evidence. Runtime owns the process and bounded output. |
| Start a conversation or send a turn      | [Session Dispatcher](../controlplane/session_dispatcher/api/session_dispatcher.proto) | Session, placement, command receipt and delivery                                     |
| Request an Action or recover its outcome | [Action Service](../action_service/api/action_service.proto)                          | Request, Decision, execution and result                                              |

The Action Service becomes a client of the same gRPC methods an authorized workload can call directly.
The browser uses [binary Connect through the App](service_boundaries.md#http-and-grpc-boundaries).
The App can disappear after any step. No backend needs a browser login, a preset lookup in the
App, or an Action worker to keep an accepted Environment running.

## Proposed wire contract

Use a separate v2 service. Its CreateEnvironment **always requires a fully resolved request**.
The handler has no template client, template field, defaults path or Volume provisioning path.
The legacy v1 service remains separate until its clients drain. Never retry a v2 call against v1.
An old server returns UNIMPLEMENTED. The following compilable subset keeps shared field numbers
for readability. Validate presence even for false flags, require a Workspace UID and
exactly one native storage choice, and reject empty UIDs. Require explicit compute budgets, backend, digest, idle
duration (zero disables idle suspend) and at least one capability. An empty inbox tag list means no tags.
Reject unspecified or unknown enum values.

```proto
syntax = "proto3";
package agentplane.environments.v2;

service EnvironmentService {
  rpc CreateVolume(CreateVolumeRequest) returns (CreateVolumeResponse);
  rpc GetVolume(GetVolumeRequest) returns (GetVolumeResponse);
  rpc DeleteVolume(DeleteVolumeRequest) returns (DeleteVolumeResponse);
  rpc CreateEnvironment(CreateEnvironmentRequest) returns (CreateEnvironmentResponse);
  rpc GetEnvironment(GetEnvironmentRequest) returns (GetEnvironmentResponse);
  rpc WatchEnvironment(WatchEnvironmentRequest) returns (stream WatchEnvironmentResponse);
  rpc SuspendEnvironment(SuspendEnvironmentRequest) returns (SuspendEnvironmentResponse);
  rpc ResumeEnvironment(ResumeEnvironmentRequest) returns (ResumeEnvironmentResponse);
  rpc DeleteEnvironment(DeleteEnvironmentRequest) returns (DeleteEnvironmentResponse);
  rpc StartCommand(StartCommandRequest) returns (StartCommandResponse);
  rpc ReadCommand(ReadCommandRequest) returns (ReadCommandResponse);
  rpc TerminateCommand(TerminateCommandRequest) returns (TerminateCommandResponse);
}

message CreateVolumeRequest {
  string request_id = 1;             // caller retry key, not a Volume UID
  VolumeSpec spec = 2;
}
message VolumeSpec {
  string purpose = 2;                // Workspace or HarnessStore
  string layout = 3;                 // e.g. DirectoryTree
  string storage_class = 4;
  int64 capacity_bytes = 5;
  string data_identity_uid = 6;      // proposed attachment restriction
}
message Volume {
  string uid = 1;                    // server assigned
  VolumeSpec spec = 2;
  string backing_state = 5;
  string environment_uid = 6;        // set while reserved, even when stopped
  bool deleting = 8;
}
message CreateVolumeResponse { Volume volume = 1; }
message GetVolumeRequest { string uid = 1; }
message GetVolumeResponse { Volume volume = 1; }
message DeleteVolumeRequest { string uid = 1; }
message DeleteVolumeResponse {}

message Compute {
  enum Backend { BACKEND_UNSPECIFIED = 0; BACKEND_POD = 1; BACKEND_KUBEVIRT = 2; }
  Backend backend = 1;
  string image = 2;                  // repository@sha256:digest
  uint32 cpu_millis = 3;
  uint64 memory_bytes = 4;
  optional bool executor = 7;
}
message CreateEnvironmentRequest {
  reserved 7;
  reserved "bootstrap";
  optional bool wake_on_send = 10;
  repeated string inbox_tags = 12;
  string acting_identity_uid = 17;
  message NoHarnessStore {}
  string workspace_volume_uid = 18;
  oneof native_storage {
    string harness_store_uid = 19;
    NoHarnessStore no_harness_store = 24;
  }
  optional uint64 idle_suspend_after_seconds = 25;
  Compute compute = 20;
  string request_id = 21;            // caller UUID for this intent
  optional string display_name = 22;
  repeated string require_operations = 26;  // minimum support at admission
}
message CreateEnvironmentResponse { string name = 2; string uid = 3; }
message GetEnvironmentRequest { string environment_uid = 3; }
message GetEnvironmentResponse { EnvironmentDescriptor environment = 1; }
message EnvironmentDescriptor {
  optional string identity_uid = 33;
  string uid = 34;
  string name = 35;                  // legacy discovery
  Compute compute = 36;
  string workspace_volume_uid = 37;
  oneof native_storage {
    string harness_store_uid = 42;
    CreateEnvironmentRequest.NoHarnessStore no_harness_store = 43;
  }
  optional string display_name = 44;
  repeated string supported_operations = 45;
  optional string resume_token = 46;
  string control_token = 38;
  string execution_revision = 39;
  repeated string ready_operations = 40;
}
message WatchEnvironmentRequest { string environment_uid = 3; }
message WatchEnvironmentResponse { EnvironmentDescriptor environment = 1; }
message SuspendEnvironmentRequest { string environment_uid = 3; string control_token = 4; }
message SuspendEnvironmentResponse {}
message ResumeEnvironmentRequest { string resume_token = 2; string environment_uid = 4; }
message ResumeEnvironmentResponse { string environment_uid = 6; }
message DeleteEnvironmentRequest { string environment_uid = 3; string control_token = 4; }
message DeleteEnvironmentResponse {}

message CommandRef { string environment_uid = 1; string command_id = 2; }
message StartCommandRequest {
  CommandRef target = 1;             // caller UUID for one process
  string expected_execution_revision = 2;
  repeated string argv = 3;
  string cwd = 4;                    // absolute file URI
  uint32 timeout_seconds = 5;
  uint32 max_bytes_per_stream = 6;
}
message StartCommandResponse { CommandRef command = 1; }
message ReadCommandRequest { CommandRef target = 1; uint64 after_seq = 2; uint32 max_bytes = 3; }
message CommandChunk { uint64 seq = 1; bool stderr = 2; bytes data = 3; }
message ReadCommandResponse {
  enum State {
    STATE_UNSPECIFIED = 0;
    STATE_DISPATCHING = 1;
    STATE_RUNNING = 2;
    STATE_EXITED = 3;
    STATE_TIMED_OUT = 4;
    STATE_SIGNALED = 5;
    STATE_NOT_DISPATCHED = 6;
    STATE_UNKNOWN = 7;
  }
  State state = 1;
  repeated CommandChunk chunks = 2;
  optional int32 exit_code = 3;
  optional int32 signal = 4;
  bool stdout_truncated = 5;
  bool stderr_truncated = 6;
  bool more = 7;
}
message TerminateCommandRequest { CommandRef target = 1; }
message TerminateCommandResponse {}
```

Keep `ListEnvironments`, `WatchEnvironments`, `ListVolumes` and `WatchVolumes` as the only
inventories. Filter before paging. A watch opens with upserts and `caught_up`, then replaces or
removes entries by UID. Rebuild the set on reconnect. A single-resource watch can coalesce changes.
A removal may mean loss of access. It cannot establish that storage is free.

Return the accepted compute, optional display label, Workspace UID, native storage
choice, idle policy, desired running state, observed phase and readiness reason.
Use the same vocabulary for `require_operations`, `supported_operations` and
`ready_operations`: `exec`, `host_codex`, `host_claude` and `central_executor`.

- Derive support from the backend, approved image, Runtime configuration, attached
  storage and policy. A HarnessStore alone does not imply support for any harness.
- At creation, reject unknown requirements and any operation the configuration
  cannot support before reserving Volumes. An empty list adds no constraints.
  Requiring `host_codex` still permits `host_claude` if supported. Requirements
  do not enable operations or grant access.
- Watch for live readiness. A starting VM can support Codex before it is ready
  to accept a Session. Recheck readiness and caller authorization at use.
  Each `CreateSession` selects its own harness through placement.

## Identity of the Environment and its workload

Use the **opaque Environment UID** for routing, policy targets and storage reservations.
The server assigns it once. No caller needs to choose a unique name or a namespace. Two
independent launches labelled “build” should work. Search can return both. Make the user
select one UID before mutation. Keep `GetEnvironmentByName` for legacy names while clients
still use it. Generate a unique legacy alias for new UIDs during that overlap and return it
in `name`. Persist and return the optional display name separately.

The provisioner generates collision-resistant infrastructure names and keeps the namespace,
names, Kubernetes UIDs and ownership checks for its children. Keep legacy Volume claim
coordinates and Kubernetes diagnostics out of Identity-facing responses. Expose those facts
separately to operators. An Environment UID survives restarts. A workload UID, a Runtime
boot ID and an Executor process handle each have shorter lifetimes.

### What can leave Runtime launch

[Launch](../env/config.proto) already carries the Environment name and UID and
pins the Runtime's exact workload SVID in `control_uri`. The namespace field is
reserved. [ValidateControlURI](../env/configuration/resolved.go) compares the
complete URI, including the credential ID. The current
[workload URI](../identity/credentials/workloadid/workloadid.go)
still encodes the credential record's namespace and name. These are coordinates
of a credential, not the public address of an Environment. Keep the exact pin
even if the issuer changes the URI format.

A separate issuer migration could use the existing
[registration UID](../identity/credentials/registration/registration.go)
for lookup and the credential ID for rotation. For example, issue
`spiffe://agentplane/workload/<registration-uuid>/credential/<credential-id>`.
This has a distinct path shape from current service and workload URIs. Key the Environment
holder by UID. Keep the subject pinned to its live Identity UID. Only backend adapters need the
Secret's Kubernetes coordinates. The registration lookup, credential, Environment and launch
can all omit the namespace. Other holders can migrate independently.

Preserve [verified peer resolution](workload_authentication.md#how-a-verifier-resolves-a-peer).
Validate the chain, trust domain, usage and exact URI against the current issued registration,
including generation and revocation. Runtime checks its local SVID against the controller's
expected URI at startup and refresh. Renewal under that URI works. A different credential
ID needs a new binding. After creation the controller binds the registration to the actual
Pod or VMI and checks the launcher Pod where applicable. Only then may it publish a serving
assignment. Gateway checks the expected peer, exact incarnation, assignment generation and
accepted boot. Launch bytes alone prove none of these.

Use the [placement UID](../proto/session.proto) directly. Decode older name and UID pairs only
when reading historical data. Reject conflicting [executor bindings](../proto/identity.proto).
Keep the credential format migration independent of the public Environment API.
Preserve old Session receipts with their original placement data.

### One resolved snapshot per start

Today the [two startup files](../env/runtime/docs/config.md#ownership-and-composition) let an
operator update template policy independently of the controller. They also make Runtime
combine separately delivered revisions. Prefer one immutable, versioned binary launch snapshot.
Keep two sources of authority behind it.

- Deployment owners publish validated settings for endpoint trust, providers, resource limits,
  isolation, executor placement, environment inheritance and supported capabilities.
- Environments pins the reviewed settings revision and accepted compute. After credential
  issuance it composes that configuration with the Environment UID, expected workload URI,
  storage scope and optional HarnessStore UID. Include a unique start ID. Store the exact
  nonsecret snapshot for retries of that start. Validate the combination before publishing
  it and again before Runtime opens state. The later workload binding and boot handshake
  supply facts that cannot be known before scheduling.

Reuse the [launch delivery mechanisms](../controlplane/environments/internal/controller/launch.go).
Mount a per-start read-only ConfigMap for the Pod Runtime. Deliver the same file on the VM
guest's config disk identified by serial. A command-only Pod uses the Pod path with an explicit
configuration that needs neither Session storage nor providers. Keep volatile supervisor state
private to the Runtime. Project private keys and rotating secrets separately. Allowlist inherited variables
and credential placeholders. A launch record in environment variables would leak into children
and lose typed presence checks. Session choices still arrive at Session creation.

The controller now needs access to a typed settings publisher and must check snapshot size against
delivery limits. Reject oversize snapshots before scheduling. A settings change takes a
new start. This costs more than leaving static config in the guest, but a reader can prove
which exact settings and binding went together. Keep the existing pair during reader rollout.
Never fall back to it after a new snapshot fails validation.

## From request to running compute

### Templates become editable examples

Today [EnvironmentTemplateSpec](../controlplane/environments/templatespec/types.go) supplies a
Pod or VM spec, a required state claim and an optional workspace claim. The separate
[command templates](../../cluster/cdk8s/agentplane/command_sandbox.py) select whole Pods.
Split their jobs.

- Optionally fetch editable examples from a separate read-only catalog before opening the
  form. Copy concrete compute settings, Volume specs and Session suggestions into local
  state. Show every value, allow edits and support starting from an empty form offline.
  Create each requested Volume independently, collect its returned UID, then submit the
  complete Environment request. Send no template ID, revision or overrides. Deleting the
  catalog between steps has no effect on admission, retries or restart.
- Authorize the concrete request against the authenticated principal. If X may request two
  CPUs and asks for four, reject it even if the suggestion came from a published example.
  Never clamp a value or infer authority from where the client obtained it.
- Keep a server-owned renderer for each backend. It supplies trusted Runtime and sidecar
  images, security contexts, control endpoints, credential mounts, network isolation and
  guest device wiring. Accept no arbitrary Pod spec, VM spec, Secret name, host mount,
  ServiceAccount, init hook or caller-selected privilege. Keep template writer CRUD private
  during migration. A readable recipe must be safe to disclose in full.
- Validate the expanded request at admission and before provisioning. Check backend and guest
  compatibility, resource ranges and aggregate quota, required operations, executor, inbox
  tags and wake policy. Require a useful capability. Store the accepted values and pinned
  artifacts. Recheck current prohibitions on restart. If an image is revoked, block with a
  reason and offer a reviewed replacement. Editing a recipe cannot silently change a restart.

For images, start with a server inventory of approved OCI repository and digest pairs per
backend. Parse canonical registry, port and exact repository path. Reject tags alone, ambiguous
short names and registry or path prefix lookalikes. A repository rule can admit new digests
only under a reviewed publication or signature policy. Restrict image pulls independently of
workload egress. A Pod workload image can run under the isolated Executor when it meets the
companion contract. A VM disk contains trusted guest code and needs separate approval.
A repository grant for building tools cannot replace Runtime, a sidecar or the VM supervisor.

### Volume provisioning and attachment

Build on [independent Volumes](../controlplane/environments/internal/service/SPEC.md#independent-volumes).
The v2 handler never consults the legacy defaults flag.

1. For each new Volume, submit `CreateVolume` with a fresh retry key, purpose, layout, class,
   byte count and intended data Identity. Persist the key before sending. The server assigns the Volume UID. Admission charges
   pending and retained bytes against quota. Record provisioning intent before creating the
   PVC. Return the durable Volume UID without waiting for the PVC UID.
   On a lost response, retry the exact request. Only the recorded provisioning ID can
   recover an unpinned claim. A missing or replaced pinned claim blocks use.
2. Call `CreateEnvironment` as soon as the Volume UIDs are available. The caller
   need not watch Volumes or wait for Kubernetes. Accept provisioning Volumes, reject
   failed or deleting ones and check the
   [attachment matrix](../controlplane/environments/docs/sandbox_storage.md#roles-layouts-and-attachments).
   Require a Workspace UID even for standalone commands. A Pod mounts a directory
   tree. The current KubeVirt guest expects a disk layout. Reject incompatible layouts
   before launch. Both expose the Workspace at `/state/workspaces`. A HarnessStore,
   when requested, uses a directory tree at `/state`.
3. In one Environments transaction insert the create receipt and record, charge compute
   quota and [reserve](../controlplane/environments/internal/recordstore/volumes.go) the
   requested Volume UIDs exclusively. Unlike v1, v2 reserves the Volume records even
   when the PVC UIDs are still unknown. Lock in UID order. Check purpose, distinctness,
   data Identity, data access and deletion state. Racing creates get one winner. A conflict on
   the second slot releases the first reservation. Return the Environment UID on acceptance.
   Database and Kubernetes writes cannot commit together. Preserve the
   [Identity claim protocol](adr_identities.md#the-record-and-its-declaration). Register a
   claim before committing the binding and reconcile any claim left by an interrupted create.
4. Report storage progress and failures on `WatchEnvironment`. The controller waits
   for each PVC UID to be pinned, rechecks its identity and topology before use and
   blocks startup on any mismatch. A pinned Pending claim can be used for scheduling:
   waiting for Bound before creating the first consumer can deadlock delayed binding.
5. The controller creates the workload, verifies its credential and publishes a serving
   assignment only for a ready matching Runtime. A failed pull, unschedulable combination
   or unavailable issuer leaves the same UID and reservations visible with a reason.
   Repair the dependency or explicitly stop and delete the Environment. Report unused
   Volumes after partial creation. Never compensate by automatically deleting their data.

The Workspace Volume spec sets its capacity and storage class. Files under
`/state/workspaces` survive suspension and deletion of compute. Other writable
paths such as `/tmp` depend on the backend and image. The API promises no portable
capacity or persistence for those paths and never substitutes them for a Workspace.

A command-only Pod can request `no_harness_store = {}`. Require a HarnessStore
for native harnesses and for the [current KubeVirt guest](../env/images/vm.nix):
even a command-only VM needs the virtiofs mount at `/state` as well as its Workspace
disk. Reject `no_harness_store` for this guest. Keep attachments immutable for the
first release.
There is no Runtime PVC, Firecracker backend or [run-once launch script](adr_environment_bootstrap.md).

### Authority and approval

Authenticate workload SVIDs and explicitly admitted service peers. For Actions apply
[typed delegation](delegated_authorization.md) with the actor, effective Identity and durable
request and execution provenance. An external MCP Connection must resolve to its live Identity.
Tool arguments cannot manufacture a caller. The requested acting Identity is a target.
The App admits the human through its existing browser boundary and uses its separately
configured management authority. Audit the operator and service path. Do not treat every App
request as delegated agent work or grant a delegated Action the broker's management role.

| Operation          | Recommended admission rule                                                                                                                                                                                     |
| ------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Create             | Grant a caller specific backends, images, resource ceilings and allowed acting Identity targets. Clients prefill self. A different Identity requires explicit authority over that UID.                         |
| Allocate or attach | Check separate create and use rights, quota, purpose and the acting Identity's access to the data. Fail closed on legacy Volumes with unknown data ownership until reviewed.                                   |
| Inspect or resume  | Retain [self-read, scoped read and explicit resume](adr_environment_rules.md#decisions), including operator-stop protection. Keep operator diagnostics separate.                                               |
| Execute            | The effective Identity UID must equal the current acting Identity UID. Same-Identity commands are auto-approved regardless of script text. Inventory or launch authority cannot substitute for that equality.  |
| Place a Session    | Dispatcher checks the live target, execution Identity, placement capability, `bind_session` and `session_access.create` for an Identity caller. Check turn control independently.                              |
| Stop or dispose    | Add explicit suspend and delete rights. Pin deletion to an exact Environment UID and bound Identity UID. Offer a reviewed launcher grant on the returned UID. Keep Volume destruction operator-only initially. |
| Rebind             | Require stopped and fenced compute, authority over both Identities and explicit review of every retained data transfer. Block incompatible store ownership. Existing Sessions keep their execution Identity.   |

Current [method admission](../controlplane/environments/internal/service/methods.go) limits
workload Identities to inventory and resume. Expand it alongside resource checks. The new grants
extend the [manager and launcher rules](../controlplane/environments/internal/service/SPEC.md#caller-and-object-authorization).
For an Action, evaluate auto-approval on the exact normalized operation and targets. Only an
undecided request needs a human Decision. Respect explicit refusal and `decided_only`.
If an Identity lacks a required backend grant, approval by itself cannot confer that right.
An operator can separately issue the narrow grant. A direct call needs backend permission
without any Action workflow. Keep operations requiring review behind explicit broker grants
or withhold direct authority. Otherwise a direct RPC would bypass the intended review.
Keep caller proofs in authenticated metadata. Retire the privileged `launch_origin` input
when old launcher clients drain. Keep grant creation a separate PolicyService operation.

Recheck the current binding when dispatching queued work and on every process or file access.
Bind approvals to the concrete image digest, resource limits, storage, Identity UIDs and any
grant changes. Never re-expand a preset after approval. Reject stale or unsynchronized grant
reads. Keep current egress and Kubernetes grants independent of launch. A command runs with
the Environment's OS access, including mounted user data. Do not mount a Kubernetes token or
the Runtime's private key into a command container.

## Receipts, commands and failures

For both creates persist a caller-generated retry UUID across disconnects. Scope the receipt to the authenticated
principal and method, and compare the immutable typed intent including the target and storage.
Use the original caller for delegated retries. A new Action execution attempt cannot choose a new
create key. Return the same UID after reply loss, even if provisioning is still pending. Conflicting
reuse returns `ALREADY_EXISTS`. Retain a tombstone after deletion so an old request cannot
recreate compute. Allow receipt recovery without disclosing a replacement or granting current
access. Reusing a retired Volume UUID cannot recreate its claim either. Keep the Action
submission's `idempotency_key` distinct from downstream keys. A multi-step client records a
stable key per step before submission and reports each completed UID on partial failure.

Use `INVALID_ARGUMENT` for malformed input, `RESOURCE_EXHAUSTED` for quota, `FAILED_PRECONDITION`
for incompatible state, and `ABORTED` for a stale conditional write. Hide unreadable targets with
`NOT_FOUND` and refuse a forbidden operation on a visible target with `PERMISSION_DENIED`.
A deadline or `UNAVAILABLE` can follow a commit. Look up the exact receipt, or retry a keyed
create unchanged with bounded backoff. A new key expresses new intent.

### Standalone execution

The [existing Executor](../env/api/executor.proto) has a sampler Session ID in `ExecutionScope`.
Its [held OpenSession stream](../env/runtime/execution/SPEC.md#sessions-and-effects) owns file
handles. Process handles survive a bounded disconnect, but backend restart loses them.
An Executor request ID only correlates evidence. A unary deadline stops waiting and can leave
the process running. Granting Actions raw Gateway access would solve none of these issues.

1. Authenticate the gRPC caller with the usual SPIFFE peer credentials and enforce
   authorization on every call. Copy the opaque `execution_revision` from the ready
   descriptor into `StartCommand.expected_execution_revision`. This is a precondition
   with no authority. If the host restarted after inspection, reject the stale start
   instead of running it on the new boot. The revision covers the Environment UID,
   acting Identity, binding generation, assignment, incarnation and boot.
   Under current access, check for an existing receipt before checking freshness for
   a new dispatch. Compare the complete intent on retries. Return the original command
   reference even if the boot changed. For a new command, check the serving assignment
   and revision and persist the dispatch keyed by caller, Environment and command UUID
   before attempting the effect. Exactly one transaction may claim the send.
2. Admit only the Environments service on a new standalone Gateway path. Extend the internal
   scope with an explicit standalone attribution alternative carrying the admitted Identity
   and command key. Preserve sampler attribution and refuse ambiguous scopes. Fence the
   route again at Runtime. Never synthesize a Dispatcher Session ID. Serialize admission
   against stop and rebind on the Environment row. A stop drains already claimed sends.
   Runtime closes its local admission gate before reporting a fence, so a stale Gateway
   cannot start a delayed command after that fence.
3. Runtime owns the execution connection and enforces elapsed time, descendant cleanup
   and per-stream retention limits even if the caller disconnects. Use the typed
   `OpenSession`, `StartProcess`, `ReadProcess` and `TerminateProcess` machinery. The new
   supervisor must enforce the bounds locally before advertising this capability.
   Close files and fence the process tree on termination. Keep draining discarded bytes
   after the cap. Report truncation, exit code, signal and timeout distinctly.
4. Number public chunks from one. Read with an exclusive cursor, initially zero. Persist the last consumed
   sequence and resume there after a disconnect. Allow repeat reads of retained chunks.
   Persist the exact execution-session and process handles, owner generation and terminal
   evidence in Environments. While the owner is live, any replica can resume observation by
   command key. Keep bounded output at Runtime for an advertised retention interval.
   Return `OUT_OF_RANGE` with the earliest available sequence on a gap. A known exit
   remains known even after output expires.
5. A crash after claiming the send can precede or follow process creation. Reconcile with
   the exact owner by command key. Without proof return `UNKNOWN` and never send again.
   Only positive pre-dispatch evidence warrants `NOT_DISPATCHED`. An unknown outcome can
   gain evidence later. Inspect the effects before choosing to send a new command.
   Termination is a request on the existing handle. Observe its result before assuming exit.

This deliberately trades a possible missed start for protection against duplicate effects.
Keep a compact used-key record for the Environment lifetime. Bound command counts, retained
bytes and reader waits. Restrict command details to the submitting principal under the current
binding. Keep scripts and output out of logs. At completion, Actions stores the bounded
[public JSON result](../plans/task_dag.md#action-result-storage), including any wrapper.
An authorized retry reads that snapshot even after the Runtime evicts its output or the
RPC schema changes. It cannot recover bytes omitted from the snapshot.
On Action worker handoff recover the original command by key. Preserve `execution_unknown` if
the effect cannot be established. A nonzero exit is a completed command result.

Expose these operations as thin Actions. A convenient bounded Bash Action can translate to
`["bash", "-lc", script]`, start once, and read to completion under its existing execution
lease. A client that stopped waiting reads the original Action via `GetActionRequest`.
For interactive work, add write and signal operations using the same command reference and
unknown-effect rule. File reads need a bounded open/read/close on one connection or a
separately owned connection lease. The existing Executor has no file-write RPC.

## Stop, wake and deletion

Use the [existing phases](../controlplane/environments/api/environment_service.proto).
Treat successful mutations as acceptance. Watch the exact UID for convergence. Issue a control
token tied to UID, binding and desired-state generation. Compare it inside the lifecycle write.
Unrelated status refreshes should leave it valid. A stale stop must never stop a resumed
successor. After a lost reply read the target and reconcile the observed intent before
requesting another change.

1. **Creating → running.** Keep a pending start observable even before there is a Pod.
   Running alone does not admit work. Require fresh matching Runtime evidence. If startup
   failed before publication, allow an explicit stop to cancel provisioning and fence any
   in-flight create. Prove there is no remaining workload before reporting suspended.
2. **Suspending.** Stop new placements and command starts. Drain accepted work through
   the Gateway, then fence processes and withdraw the route. For idle suspension count
   standalone processes, held Executor links and active Sessions as blockers. Recheck
   idleness at Runtime to close the race with the next start. An explicit stop can interrupt
   work. Report the interruption or uncertain effect.
3. **Quiescence depends on durable work.** For a host that could admit native Sessions,
   preserve [journal closure and seal acknowledgements](../env/runtime/SPEC.md) and
   [controller takeover checks](../controlplane/environments/SPEC.md#deletion).
   Loss of observation cannot prove an empty host. Keep the store reserved and show the
   blocker while History or the runner is unavailable. A Runtime that provably never
   supported durable Sessions needs only the process fence. It can stop with History down.
4. **Suspended.** Release compute and revoke the old credential. Keep the Volume reservations,
   settings and UID. Processes and handles are gone. Resume uses the existing
   `resume_token` and wake generation. On `STATE_CHANGED`, refresh and decide again.
   Explicit resume and Dispatcher-only `WakeEnvironment` remain separate. A shell call
   never wakes a stopped target.
5. **Deleting.** Require reported suspension as [today](../controlplane/environments/internal/service/SPEC.md#caller-and-object-authorization).
   A dispose workflow requests stop, waits and sends `DeleteEnvironment` with a fresh token.
   Serialize against resume and placement, reject new admissions and finish any outstanding
   seal before teardown. Confirm exact children gone and registration revoked, then remove
   the record and release reservations. Retain deletion evidence for authorized retries.
   Retry cleanup by UID. Never adopt or remove a same-name replacement.

Show all impacted Sessions before disposal. Preserve their addresses, History, inboxes,
unattempted eligible inputs and original execution Identity. A retained native Session needs
[explicit attachment](../controlplane/session_dispatcher/README.md#reattaching-a-native-session)
with its generation, original Identity, same HarnessStore, compatible workspace and closure
proof. Moving a Volume alone cannot restore or redirect any Session. Keep the current
central sampler's fixed executor constraint. A separate `DeleteVolume` checks reservation
and continued Session references, fences new attachments, deletes by pinned PVC UID and
retires the UUID after confirmed absence. A terminating claim is still pending.

## Life of an Environment

The letters below abbreviate actual UIDs or request UUIDs. All callers send the same
fields for the same choices. Only authentication and the need for an Action Decision vary.

### An agent starts a coding Session

1. Agent X selects an authorized acting Identity X. It asks for a Pod with a reviewed
   digest, 2 CPUs, 8 GiB memory and Executor enabled. It records launch
   key K and calls `CreateVolume` for a 20 GiB directory Workspace W and a 4 GiB directory
   HarnessStore H, each with an explicit supported class. If H is refused, report W and
   retry only the missing step after correction.
2. Send `CreateEnvironment(request_id=K, acting_identity_uid=X, compute=…,
workspace_volume_uid=W, harness_store_uid=H, require_operations=["host_codex"])`
   as soon as W and H have UIDs.
   Recover UID E with K if the reply is lost. Watch E. If a requested launcher grant failed after creation, show E
   and repair the grant against that UID. Do not repeat the launch.
3. Wait for `host_codex` in `ready_operations` and call `CreateSession` with fresh Session UUID S,
   `identity.uid=X`, [SessionSpec](../proto/session.proto) placement
   `environment_hosted.environment_uid=E`, harness Codex, an
   offered model and cwd under `/state/workspaces`. Supply optional Session setup here.
   Dispatcher reserves S. A lost reply uses S and the identical spec. Follow materialization
   and launch separately. A failed setup leaves E, W and H inspectable.
4. Send `SubmitInput(command_id=T, session_id=S, text=…)`. Follow that dispatch and
   retained History. On idle suspend keep W and H. After resume a new turn addresses S.
   No Environment creation or prior turn is repeated.

### An agent needs a shell

1. An external MCP agent acting as X selects a Workspace W containing a checkout.
   For a new checkout, first call `CreateVolume` with an explicit class, layout,
   capacity and data Identity, then populate the Workspace after launch.
2. Submit an Action for `CreateEnvironment` with a fresh key, acting Identity X,
   Pod compute, a reviewed tool image, resource limits, Executor enabled,
   `require_operations=["exec"]`, `workspace_volume_uid = W` and `no_harness_store = {}`. Auto-approval
   or an operator Decision releases the exact request. Save E and wait for `exec`.
3. Start C on E with the observed execution revision, `argv=["bash","-lc","make test"]`,
   cwd `file:///state/workspaces/project`, 120 seconds and 64 KiB per stream.
   If the MCP wait expires, look up the original Action request. Its completed start
   result gives you C. Read C to exit, resuming from the output cursor after a disconnect.
   Never repeat the build to recover its output.
4. Suspend and delete E to release W. The checkout and build outputs on W remain
   available. To start a native coding Session later, create a compatible Environment
   with W and a HarnessStore. No Session or History connection was needed for the build.

### A build fails and the agent starts a Session on the same checkout

1. Create E once with Workspace W, HarnessStore H, Executor enabled and
   `require_operations=["exec", "host_codex"]`. The agent can use Actions for
   this request. An authorized App user sees the same E in `ListEnvironments`.
2. As soon as `exec` is ready, run the build on E as above. Read it to exit.
   No Session exists yet. Keep E running after the build fails.
3. When `host_codex` is ready, call `CreateSession` on E as in the coding example.
   Ask the Session to fix the failing test in the same working directory on W.
   Wait for the turn to finish before running another build.
4. Wait for `exec` readiness, read E’s current execution revision and start a new
   command with a fresh command ID. Verify the build sees the edit on W.
   The first command's ID still refers to the failed attempt. No second
   Environment, Volume attachment or file copy is needed.

Each operation checks its own grants. Requiring both operations at creation checks
support; it gives the caller neither command authority nor Session placement rights.

### A human uses the App

1. The browser expands a recipe and previews concrete compute, acting Identity, grants,
   retention and costs. The operator can supply the same values manually. For a new
   Identity call `CreateIdentity` and `GrantIdentityPolicyBinding` through PolicyService.
   Record the individual receipts. The operator may instead select an existing Identity.
2. Select an existing W from `WatchVolumes`, create H explicitly and send the same resolved request
   through Connect. Persist the step keys before sending. After a
   browser reload, replay identical keyed creates to recover missing UIDs and refresh live
   status from backend inventories. A conflict on W leaves H available for review.
   Never undo an uncertain create by deleting the Identity or its storage.
3. The UI can show a ready Environment without a Session. “Start Session” calls Dispatcher
   with the chosen placement and model. “Delete” previews affected Sessions, the retained
   Workspace and any HarnessStore, then follows stop and deletion. Volume deletion has a
   separate confirmation and authorization check.

TODO: Review verbose RPC names across Agentplane. For example, consider
`PolicyService.GrantBinding` for `GrantIdentityPolicyBinding`. Check for ambiguous
operations and migrate clients and authorization rules before retiring old method paths.

## Migration and acceptance

The first end-to-end test should create a Workspace-only Pod through Actions,
run a command by Environment UID without a Session, and find that UID in the App.
Then exercise the [mixed workflow](#a-build-fails-and-the-agent-starts-a-session-on-the-same-checkout)
and verify the Session and both commands used the same Environment and checkout.

Each phase can ship independently behind disabled admission for unsupported requests.
Inventory real readers, stored data and in-flight work before each removal. Preserve
[staging data](staging_data_preservation.md) and rehearse restore.

1. **Expand readers first.** Add typed columns and receipts with new Goose migrations.
   Preserve all existing UIDs, name mappings and claim ownership. Deploy policy readers,
   method admission and renderers before granting new operations. Test cross-language
   round trips, exact retries, concurrent attachment versus deletion and quota races.
   An old replica must reject new shapes safely. In particular, existing methods may
   silently ignore new token or ownership fields. Gate clients and grants until every
   serving and restartable writer enforces them.
2. **Roll out launch readers before writers.** Keep the current URI pin while
   deploying readers for the resolved snapshot. If changing the SPIFFE URI format,
   first teach issuers, resolvers, proxies, Runtime and observers to accept both shapes.
   Test substituted leaves, stale credentials, wrong UID, boot, launcher and mixed
   snapshot revisions on real Pods and VMs. Switch issuance and
   delivery per supported image only after readers agree. Keep support for still-live
   credentials in the new verifiers. Never reinterpret existing certificates.
3. **Enable explicit compute and storage.** Test two-Volume hosts, Workspace-only
   Pod builds and rejection of absent Workspace UIDs on both backends. Only enable
   Workspace-only VMs for a guest tested to boot and resume without a HarnessStore.
   Relax the [Runtime configuration](../env/config.proto)
   dependency on Codex and state for standalone execution. Split
   [Session store initialization](../env/runtime/internal/coordinator/runtime.go) from
   process supervision. Exercise delayed binding, stolen claim names, suspend under load,
   blocked seals, restart and a subsequent turn with History caught up. Rehearse the
   examples, including agent launches with the App down.
4. **Cut over Actions.** Deploy the standalone Gateway and Runtime support before routing
   commands. Test lost replies on both sides of dispatch, reconnect through another
   replica, child cleanup after timeout, binary output caps and queued work across rebind.
   Verify an auto-approved call and a reviewed create produce the same backend checks.
   Publish UID-based tools, switch clients and disable new legacy box creation.
5. **Drain and contract.** Inventory old Pods, registrations, pending Decisions and unknown
   outcomes. Let admitted work finish on its original path. Offer explicit file export
   and disposal. Never adopt a box by name or replay its approvals against a new UID.
   After the last dependency is gone remove legacy tools, PodTemplates, ActionBox
   registration support, direct Pod permissions and namespace-wide `pods/exec`.
   Verify denial through Kubernetes RBAC. Retire old create defaults, launch readers
   and name lookups only after checking saved templates, restartable images and clients.
   Preserve legacy owned PVC semantics until each record has a verified storage mapping.

During rollout track oldest pending provision, unclaimed storage bytes, failed credential
checks, unknown command outcomes and time spent draining. Stop new admissions on regressions.
Roll back routing to compatible readers while the new controller drains accepted work.
After writing new records or issuing new URIs the rollback floor is a version that understands
them. Never recreate storage or replay a command to simulate rollback.

## Alternatives and open decisions

- **Share only a Pod builder.** This leaves two inventories, two authorization paths and
  broad Kubernetes exec power. One Environment has a higher minimum Runtime cost but
  also supports one set of fences and lets a command user grow into Session work.
- **Require a named template or accept arbitrary manifests.** The former makes every
  resource variation a catalog edit. The latter hands callers security-sensitive backend
  choices. The typed request trades that flexibility for enforceable limits.
- **Create storage inside launch or attach live.** Either saves calls. Explicit creation
  makes orphaned storage recoverable by UID. Immutable reservations avoid a live writer
  handoff. Revisit offline attachment if retaining the same address through an upgrade
  becomes important.
- **Workspace lifetime.** Independent v2 Workspaces survive Environment deletion.
  Only `DeleteVolume` destroys them. Legacy Environment-owned PVCs retain their
  existing deletion behavior.
  TODO: Consider whether any use case warrants tying a Workspace's lifetime to
  its Environment. No such option is planned.
- **Open for review.** Decide initial image publication rules, numeric quotas and output
  retention and which interactive Executor
  operations merit first-class Actions. Compare explicit per-UID disposal grants with
  broader self-bound disposal after measuring how often agents leave compute behind.
  Keep automatic deletion of user storage out of either choice.
