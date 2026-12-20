# Sandbox Controller

Reconciles each Sandbox, a row of the Environments database, into Pods,
a KubeVirt VirtualMachine, or a Firecracker launcher Pod, and the state PVC. A Sandbox is its state,
running or not; an **incarnation** is one Pod, or one run of the VM. The template UID it pins, a record in the
Environments database, sets exactly one of `pod`, `vm`, or `firecracker`.

## Deployment settings

The controller reads YAML settings from the read-only file named by
`AGENTPLANE_ENVIRONMENTS_CONFIG_FILE`, checked against [`config.proto`](config.proto). Missing required values or
invalid configuration fail startup; unknown keys are logged and ignored, so a pod on the previous release can read a
file written for the next. Metrics and health bind addresses default to `:8080` and `:8081`. Reloader restarts the
Deployment when the cdk8s-authored settings ConfigMap changes.

## EnvironmentService listener

`environment_service` optionally enables EnvironmentService on every replica, independently of
leadership. Reconcilers and the Controller's observe-only Runtime facts remain leader-only. RPCs read and write
Sandboxes as their rows, and every other kind through an uncached Kubernetes client, including watch streams;
they never use the leader's Runtime facts as inventory. A watch re-reads a Sandbox on its row's change notice
and every Sandbox on each LISTEN connection change. Explicit resume and `WakeEnvironment` have no wake-budget
dependency: a configured wake executor reserves its own automatic-wake budget before it calls
`WakeEnvironment`. The [Dispatcher wake manager](../session_dispatcher/dispatcher/wake/manager.go) reserves
that budget and sends the RPC; Environments authorizes the requester and applies the guarded update.

The embedded listener uses `spiffe://agentplane/session-dispatcher`; configured per-method service roles,
workload Identity resolution, typed delegation and handler authorization retain their existing
semantics. Enabling it never grants additional Runtime control authority. Readiness and gRPC health
require the bound local listener, healthy, synchronized policy watches and, when serving rows, a round trip on
the LISTEN connection, without waiting for leadership, reconciler progress or Runtime readiness. Liveness stays independent of those watches.
Listener failure stops the process. Shutdown withdraws readiness, cancels policy watches, ends
EnvironmentService watch streams with `UNAVAILABLE` so their clients reconnect to another replica, and
drains other RPCs for up to five seconds before force-closing them. Leadership loss shuts down the manager and
its RPC listener; clients reconnect and reconcile uncertain mutation outcomes without automatic replay.

EnvironmentService admits workload and exact-role service SVIDs only, without TokenReview. Configure
service SVID allowlists and typed service delegation. `template_writers` lists the service SVIDs that may read and write templates. The staging render grants no TokenReview
(`test_workload_trust.py`) and Sandbox Pods project no Dispatcher or History audience token
(`test_egress.py`), so no projected-token cleanup remains here.

Omitting `environment_service` retains the controller-only process and existing readiness behavior.
Deployment configuration enables the listener only after the accepting image is pinned; caller
configuration changes follow the running receiver. The Sessions binary does not register EnvironmentService;
restoring it for rollback requires its accepting image before callers are retargeted.

## Live Runtime diagnostics

`EnvironmentService.GetRuntimeDiagnostics` is a native gRPC read for the exact App service SVID
(`spiffe://agentplane/app`), which enforces operator authorization at its browser boundary. The App
exposes its generated HTTP mapping through its authenticated facade at
`GET /upstream/environments/v1/environment-uids/{uid}:runtime-diagnostics`.
That facade uses the App's existing EnvironmentService connection; the Controller does not add an
HTTP listener. The route ships with the App's generated gateway; the EnvironmentService RPC is
already served by the backend. Other service roles, workload Identities, bearer credentials and
delegated envelopes grant no backend access. No new settings or manifest grants are needed. The
request names an exact Environment namespace/name/UID. Environments reads the Sandbox uncached
before and after the Runtime call; same-name replacement is `NOT_FOUND`, and a changed workload
incarnation is `ABORTED`.

The response includes that target, the workload Pod UID, completion observation time and the live
`EnvironmentRuntimeStatus` process/lifecycle snapshot, including its boot ID and excluding per-Session
rows even when an older Runtime still supplies them. The replica uses its existing fenced
Runtime connection and requires the snapshot's boot ID to match the authenticated watch. Watch
loss, an offline/unready/suspended Runtime or an absent transport returns `UNAVAILABLE`, never an
empty snapshot implying idle. Replaced observations are refused. The read never wakes, creates or
mutates an environment or Session and does not require controller leadership. Callers provide a
unary deadline; the Runtime read inherits it. This is diagnostic evidence, not the canonical current
Session-status or archival-safety contract. The App uses this RPC for process and lifecycle
diagnostics. Session activity and archival safety come from the Dispatcher.

## Sandbox resource readings

`GetEnvironmentResources` and `BatchGetEnvironmentResourceSummaries` are exact-target,
operator-only reads through the App. They do not wake the Sandbox and return available sources independently of Runtime connectivity. The batch accepts at most 100 targets and uses one metrics query for the namespace.
Only fresh readings generate warnings; unknown quantities are absent, including when a metric
server is down or a driver does not report filesystem statistics.

[Staging](../../cluster/cdk8s/agentplane/staging.py) enables `environment_service.resource_metrics`.
The [Environments deployment](../../cluster/cdk8s/agentplane/sandbox_controller.py) configures
the Mimir gateway and allows egress to it. [Node Alloy](../../cluster/cdk8s/monitoring/node.alloy)
scrapes kubelet and cAdvisor and forwards their samples to Mimir. Environments uses
[instant queries](internal/resourcemetrics/prometheus.go) for current readings.

The staging configuration uses these values.

```yaml
resource_metrics:
  url: http://mimir-gateway.monitoring.svc.cluster.local/prometheus
  request_timeout: 3s
  max_sample_age: 150s
```

The URL is the Prometheus API base, including any deployment-specific path prefix. The
Environments deployment needs a network route to that endpoint. Use a trusted internal endpoint
that permits the query from Environments; neither the browser nor the Sandbox contacts it.
No backend-specific auth settings are required by the query contract. Disabling the setting
returns `NOT_CONFIGURED` and makes no query; remove it before rolling back to an image that
does not recognize it.

Environments uses cAdvisor container working sets and the current Pod spec's container limits,
plus kubelet statistics for Sandbox-owned filesystem PVCs. The cAdvisor cgroup path must contain
the current Pod UID. Kubelet volume series identify claims by name; Environments verifies the
recorded PVC UID against Kubernetes and ignores samples older than the current claim. It does
not present a filesystem claim request as capacity, or show host-side metrics as guest usage.
Guest readings come separately through the Runtime proxy. For KubeVirt and Firecracker it retains
only the latest authenticated guest RAM and writable mount sample for root, state and workspace. Environments
uses current-incarnation samples no older than 30 seconds. A raw image's backing PVC is shown
separately from its guest filesystem; block workspaces only have an in-guest reading.
Follow-ups are tracked in [TODO.md](../TODO.md).

<a id="optional-runtime-proxy-and-executor-receiver"></a>

## Optional Runtime lifecycle and diagnostics receiver

`environment_service.runtime_proxy` enables [Runtime forwarding](runtimeproxy/SPEC.md) on the
same every-replica listener. It is omitted in deployment configuration until
its accepting image is pinned. Each replica owns an independent Sandbox/Pod inventory and Runtime
watch, including standbys; it never consumes the leader's lifecycle facts. The inventory's Sandboxes
are their rows, followed through change notices and re-read on every LISTEN connection change. Readiness additionally
requires a synchronized, healthy routing inventory, but no connected Runtime. Inventory or observer
supervisor failure stops the process. Losing a Runtime watch removes only that replica's callable
connection; calls retain Sandbox UID, Pod UID and boot-ID fencing and no automatic mutation replay.

Controller lifecycle calls use this proxy. App diagnostics use
`EnvironmentService.GetRuntimeDiagnostics`. Sessions delivery and central sampler Executor
use the separate [Runtime Gateway](runtimegateway/SPEC.md).

## State PVC

- A manager can [attach independent Volumes](internal/service/SPEC.md#independent-volumes)
  at creation. These keep their own names and UIDs, survive Sandbox deletion and never
  receive Sandbox ownership labels. The controller checks their recorded layout, claim
  UID and volume mode before startup. A pending PVC can wait for its first consumer.
  Set `environment_service.independent_volume_defaults` after upgrading all replicas
  to allocate retained Volumes for omitted slots on new Environments.
  The default creation and cleanup rules below apply to template-owned storage.
- By default a Sandbox gets one PVC, `<sandbox>-state`, created from its template's claim when
  the Sandbox is created, whether or not it is running.
- `stateVolume.layout` is required and accepts `DirectoryTree` for Pod and VM templates, or
  `RawDiskImage` with `ext4` for Firecracker; both use a `Filesystem` claim.
  It records the layout on the PVC and pins the claim's name, UID and layout in
  `status.volumes.state` before attaching it. An existing PVC without a creation record is rejected, including a controller-owned claim.
  A missing or changed claim, foreign PVC, lost or unsupported record, changed layout, or changed UID blocks workload
  start without replacing the retained PVC.
- The PVC carries the Sandbox's UID label and no owner reference, so the Pod going away or stopping
  never removes it, and no deletion propagation removes it before the seal completes. A Sandbox
  never uses a PVC labelled for another Sandbox, and reports `StateVolumeConflict` instead.
- Deleting the Sandbox deletes its PVCs once its Sessions are sealed and its Pod or VM is gone, and
  its record goes only once they are gone (below). Stopping never does.

## Incarnations

- `status.operatingMode` (`Running` or `Suspended`) is whether the controller runs the Sandbox, and what
  the rest of this section calls running: `spec.running`, unless the controller suspended the Sandbox
  for idleness (`status.suspendedBy: Idle`) and `spec.wakeGeneration` still equals
  `status.suspendedAtWakeGeneration`. A pending `status.firecrackerSuspension` also keeps the mode
  Suspended through admission preparation, checkpoint and thaw, even if a wake arrives. Readers of
  `spec.running` read the mode instead.
- `status.suspendedBy` says why a Sandbox is suspended and is absent while it runs: `Requested` when
  `spec.running` is clear, `Idle` when the controller suspended it for idleness. A requester that
  clears `spec.running` of an idle-suspended Sandbox replaces `Idle` with `Requested`.
  `status.suspendedAtWakeGeneration` is set exactly with `Idle`.
- While `spec.running` is set, a Pod or Firecracker Sandbox has one Pod, named after it and controlled
  by it, with the template's state volume backed by the PVC. A plain Pod that goes away or ends while
  running is replaced by a new incarnation on the same PVC. A Firecracker launcher is held for
  recovery if it disappears or ends, because its retained state may contain a RAM checkpoint.
- Clearing `spec.running` deletes a plain Pod, once its published runner incarnation has sealed every
  Session (`status.quiescedIncarnation` names the sealed Pod). After leadership takeover, absent observation history does not prove that a published
  incarnation has nothing to seal. The Sandbox stays held, with `status.stopStage: Quiescing`, while the quiesce fails or
  the ingress has not acknowledged it. The controller persists the last request time and runner Pod
  UID in `status.quiesceAttempt` together with `status.stopStage: Quiescing` before calling the runner,
  so watch events and controller restarts cannot bypass its one-minute
  retry deadline. One handshake makes at most three attempts on `Unavailable` using fresh Runtime proxy
  connections within its existing 30-second total budget, always requiring the originally requested incarnation Pod UID.
  An incarnation change or authorization refusal is not retried, and an acknowledged unfinished
  seal returns to the persisted deadline. Fresh directly observed Runtime facts can complete the seal sooner. Applies only to a controller configured
  to seal.
- A resumed Sandbox whose Pod is already sealed gets a new incarnation, as a sealed runner takes no
  new Sessions.
- Optional `spec.idleSuspendAfter`, a duration of at least one minute, suspends an idle Sandbox. Unset,
  the controller never suspends it for idleness. Once the runner has been idle that long, timed on
  the controller's clock from when it first saw that idle period, the controller asks the runner to
  quiesce only if it is still idle since then for Pod and VM templates. A Firecracker Sandbox first
  persists a `Preparing` attempt with a monotonically increasing generation and the observed idle
  timestamp. This fences proxy dispatch before `PrepareSuspend` atomically checks Runtime idleness
  and closes new admission without sealing Sessions. A busy Runtime refuses; `ResumeAdmission`
  invalidates the attempt before dispatch reopens. An acknowledged attempt progresses through
  `Checkpointing` and `Resuming`, retaining its identity across lost replies and controller restarts.
  Even a concurrent wake waits for an actual checkpoint before thaw. Only after the launcher reports
  running does `ResumeAdmission` release the Runtime gate and the controller mark the attempt
  `Released`; the generation remains to distinguish delayed calls from the next attempt.
  A runner that is busy again, or idle since another instant, refuses, and the wait
  starts over; a controller restart also restarts it. Terminals and background processes do not
  count as work. Idleness never deletes a Sandbox.
- `status.idleSuspendAt` reports the next suspension attempt time while this controller has seen an
  idle runner and `spec.idleSuspendAfter` is set. It uses the controller's clock, starts when the
  controller first saw the runner's current idle period, and moves to the retry deadline after a
  refused or failed quiesce attempt. It is absent while suspension is off, the runner is busy or
  absent, or the Sandbox is stopping, stopped, deleting or blocked. A controller restart restarts
  the idle timer and reports its recomputed deadline.
- `status.idleSuspendBlockers` reports the current reasons the connected runner is busy: `ActiveTurn`,
  `PendingCommand`, `Setup` or `Activation`, each with its `sessionId`; `Bootstrap` and `Admission` have
  no Session. It is empty when autosuspend is off or no current reason is reported. The controller publishes these only from
  a fresh direct Runtime snapshot for the current incarnation, and clears them when that connection is
  absent, stale or belongs to another incarnation.
- A wake that lands while a Pod or VM idle suspension is being recorded replaces the incarnation:
  that runner is already sealed to new work. A Firecracker wake resumes the same incarnation.
- Each incarnation reads `spec.template` and the template as they are when it starts. Editing
  either never changes a running Pod or VM, its kind included.
- Runtime control uses the Environment Runtime as an mTLS server. The Environments Runtime proxy is its command client;
  the Sandbox Controller has a dedicated SVID authorized only for passive state observation. The
  controller exposes no transport choice on a template and labels workloads only with the
  credential ID each incarnation was started with.
  Its direct `WatchState(observe_only=true)` names the accepted workload Pod UID (the
  virt-launcher Pod UID for a VM). Runtime uses this authenticated observation to bind the
  incarnation for its process lifetime and complete ordinary lifecycle adoption before publishing
  facts. A reconnect for the same UID can restore observation; the Runtime proxy cannot choose or advance
  the binding. Each new Runtime process has a fresh boot ID, even when retained state and workload
  UID are unchanged.
  For its own lifecycle calls in staging, the controller presents its service SVID to
  Environments and verifies the receiving service SVID using the `runner_gateway_tls` settings.
- Before starting a new workload, the controller requests the Sandbox's `WorkloadCredential`, named
  after and controlled by the Sandbox, with the Identity the Sandbox acts as as subject and no
  binding, and waits until the Policy Controller has issued it
  ([workload credentials](../docs/workload_authentication.md#workload-registrations)). The leaf URI SAN
  is `spiffe://agentplane/<namespace>/<Sandbox name>/<credential-id>`, with digital-signature,
  server-authentication and client-authentication usages. Server auth serves Runner control;
  client auth lets the egress sidecar authenticate to the central proxy's forward listener. The
  controller creates no Certificate and reads no Secret: it labels the workload with the issued
  credential ID and mounts the issued Secret by name. Two trust-manager bundles are mounted beside
  it: `cluster-internal-ca-bundle`, the cluster root, and `agentplane-workload-ca-bundle`, the
  workload CA alone, which an Environment Runtime's control listener trusts for the Environments proxy's client SVID and its
  sidecar for the server SVIDs it dials. A Pod template cannot declare or claim the reserved runner
  TLS volume name or mount path in any regular or init container.
- A Pod projects the same per-incarnation Secret and both trust bundles, the workload CA as
  `workload-ca.crt` beside the cluster bundle's `ca.crt`, to the Environment Runtime and,
  when the template includes it, the `egress-sidecar` container. Runtime-only custom templates remain
  valid. The workload and executor containers receive no mount. The sidecar uses those files when
  `proxy.transport` selects TLS with `auth.mode: spiffe`; a handshake or certificate failure ends the
  request. It sends the Kubernetes-audience token as destination context, reviewed against the live
  Sandbox Pod; that token never authenticates an SVID hop.
- The controller binds the record to the Pod it created, or to the VM's first VMI carrying the
  VM's credential label, and publishes the incarnation once the record has accepted that binding
  for the credential ID the incarnation was started with. It names a VMI's virt-launcher Pod in
  the record once KubeVirt creates it. A Pod or VMI whose credential the record no longer issues
  is deleted, or halted, and never accepted. A credential ID lives exactly as long as its accepted
  binding: when the incarnation goes, the controller clears the binding, the record's ID rotates,
  and the next start renders the fresh credential. If KubeVirt replaces a VMI while the VM still
  carries the old credential, the controller halts the replacement and clears the binding, so a
  replacement never inherits a credential issued to its predecessor. A Sandbox with nothing
  running and nothing to run has no record, so no earlier incarnation's certificate verifies.
- `status.runnerCredential` is the incarnation the controller accepted: its kind, the Pod UID and
  the last accepted VMI UID. Only the controller writes it, through the status subresource, so a
  writer of the Sandbox's spec or metadata cannot rebind it.
- Credential decisions are applied to the child before `status.runnerCredential` is published with
  the final reconciliation status. VM annotations retain the active credential and accepted/last
  VMI UIDs; after a status conflict or controller restart, reconciliation recovers the binding from
  those annotations without rotating the credential or accepting a replacement incarnation.
  Firecracker launcher creation additionally persists its Pod UID before requesting incarnation
  credentials. The launcher-lost guards use this early fence to retain the checkpoint and state PVC
  if the launcher disappears before the final status update can publish it.
- An older running Pod or VM without a runner credential follows the normal quiesce and stop path;
  the controller does not halt an active VM just to install credentials.
- Each Pod and VM carries the spec rendered from the template when it started
  (`agentplane.allegedly.works/rendered-spec`), for diffing against what the template renders now.
- A template that does not exist, sets none or multiple kinds, has an incompatible workspace layout, or
  defines the state volume or its workspace volume itself, starts nothing.

## VMs

- When the cluster does not serve KubeVirt's API, a VM Sandbox reports `Running=False` with reason
  `KubeVirtMissing` and creates no VM. Pod Sandboxes remain available.
- A VM Sandbox has one VirtualMachine, named after it and controlled by it. While `spec.running`
  is set its run strategy is `Always`, so KubeVirt replaces a VMI that ends; clearing it sets
  `Halted`. Stopping keeps the VM and its disks.
- Each start of a halted VM sets its spec from the template as it is then; its disks stay.
- The guest gets the state PVC as a virtiofs filesystem named after the template's state volume.
- The runner TLS Secret is a separate virtiofs config volume under a root-only guest directory.
  The runner reads its certificate and private key there; the guest's unprivileged native-agent
  account cannot traverse that directory. The KubeVirt launcher relay receives a projection of this
  same Secret only after its admission policy admits the launcher (see Identity below). The
  egress-sidecar alone mounts that projection; the guest Runtime uses the existing virtiofs mount.
  The kubelet projects the Secret without Kyverno reading its value. A VM that has not recorded the
  VMI as accepted fails admission; KubeVirt retries after it has, without an admitted Pod
  waiting forever on a placeholder Secret. Each trust-manager bundle is its own virtiofs filesystem
  of public trust data: `agentplane-environment-runtime-trust` and
  `runner-workload-trust` (the QEMU tag; its guest mount path remains descriptive).
- The guest's executable erofs disk keeps serial `agentplane-runner` and mounts at
  `/run/agentplane/environment`. Runtime configuration and the launch file arrive as separate
  disks at `/run/agentplane/config` and `/run/agentplane/sandbox`. Their filenames, device serials
  and guest mounts are recorded in [`env/images/vm_guest_contract.json`](../env/images/vm_guest_contract.json);
  the guest image build asserts its evaluated mounts against that contract.
- Each of the template's DataVolume templates is named `<sandbox>-<name>`, and the template's
  volumes naming it follow. Those disks belong to the VM: they outlive stops and go with the VM.
- Optional `workspaceVolume` declares a retained workspace's name, claim and required layout:
  `DirectoryTree`, `RawDiskImage` or `BlockFilesystem`. Directory trees mount in Pods or reach VMs
  through virtiofs; disk layouts attach to VMs or Firecracker launchers and require explicit `ext4`.
  The layout and claim mode must agree. Pod and VM state PVCs remain `DirectoryTree`; Firecracker
  state PVCs use an ext4 `RawDiskImage`.
- The Sandbox owns `<sandbox>-workspace`, which survives suspension and compatible kind changes.
  The PVC's creation record persists its layout and claim declaration, and `status.volumes.workspace`
  pins its name, UID and layout. A restart recovers a recorded claim, never adopts unrecorded contents.
  A changed layout, incompatible attachment, conflicting identity or omission of a retained workspace
  refuses the next start with `VolumeLayoutMismatch`, before replacing a workload. No conversion or
  reformatting occurs. [Storage contract](../docs/sandbox_storage.md).
- A kind change cannot discard a retained VM's DataVolume disks. Custom VM templates without a
  managed workspace declaration continue to use their own DataVolumes across stop/start.
- The VM, its VMI and its virt-launcher Pod carry the Sandbox name and UID labels. The controller does not set
  the launcher's ServiceAccount: KubeVirt sets one only from a volume the guest could read, so the
  namespace's launcher admission sets the default account with token automount disabled.

## Firecracker

- The `firecracker` arm carries a launcher Pod template, immutable boot and runner image references,
  vCPU count, and memory size. It requires an ext4 `RawDiskImage` state PVC and a retained workspace
  using either ext4 `RawDiskImage` on a Filesystem claim or ext4 `BlockFilesystem` on a Block claim.
  An existing PVC with another layout is refused; the controller never reformats or converts it.
- The controller mounts the boot image at `/images/boot`, the runner image at `/images/runner`, and
  the state PVC at `/var/lib/agentplane/state` in only the `environment-runtime` launcher container.
  It mounts a raw workspace at `/var/lib/agentplane/workspace`, or exposes a block workspace at
  `/dev/agentplane-workspace`. The template supplies the other containers and network mounts.
- The Pod annotation `agentplane.allegedly.works/firecracker-running` is projected as
  `/run/agentplane/firecracker-intent/running`. The launcher alone owns guest freeze, checkpoint,
  kill, restore, and resume. The controller changes this intent through the Kubernetes API and
  reads the launcher's `GET :9092/state` through the read-only `pods/proxy` API. A status response
  is accepted only when its `pod_uid` matches the current launcher Pod UID. Unknown, failed, stale,
  or unavailable status never marks a suspend complete or a resume ready.
- Suspension keeps the same Pod, Pod UID, ServiceAccount, and runner credential. It does not quiesce
  the runner or seal Sessions. `status.stopStage` becomes `Stopped` only after the supervisor reports
  `suspended`; resuming waits for `running`. Suspension cancels the Controller's observation before
  checkpoint. Its old idle fact cannot trigger another autosuspend after wake: a fresh stream
  and a full idle timer are required. A missing or ended launcher is held for recovery rather
  than cold booted on top of a possible checkpoint. Final deletion wakes a suspended launcher,
  quiesces the runner normally, and then deletes the Pod and retained claims.
- The new template arm is an API addition. Existing staging templates remain Pod/VM until changed;
  rollback before enabling Firecracker templates leaves them untouched. Once a Firecracker Sandbox
  has checkpointed state, rollback must preserve its launcher and PVC until a controller that
  understands the Firecracker arm can resume or delete it safely.

## Identity

- A Sandbox's acting Identity is an exact name and UID in its policy namespace. Admission lets
  the binding change before the controller's first status report or at `status.stopStage: Stopped`.
- A missing or stale UID is never recovered from the current name, a claim, or a `WorkloadCredential`.
  It blocks new starts, and claim sync drops any claim that is not backed by an exact live pin. An
  operator can explicitly rebind a stopped Sandbox; authoring resolves the selected name to a live UID
  and checks a supplied UID before writing it.
- The controller and Session admission require the bound UID to match the live Identity. Reusing a
  name leaves the earlier binding unavailable until the operator explicitly rebinds it. The controller creates no
  ServiceAccount and no `PolicyBinding` for it; what it may do comes from the Identity's bindings,
  which a launch creates before the Sandbox. The launch passes the Identity's UID to `CreateEnvironment`.
- Its Pods run as the namespace's `default` ServiceAccount with `automountServiceAccountToken: false`,
  whatever the template names. A VM's launcher runs the same way; the launcher admission
  admits it through the VMI's owner chain, the VM's Sandbox labels and the credential the
  controller recorded on the VM as accepted for that VMI.
- Its `WorkloadCredential`'s required subject is the bound Identity, checked against live PolicyService state
  before each start.
- A Sandbox-owned `WorkloadCredential` without an Identity subject is revoked before the next start;
  a running Pod with such a record is replaced, and a running VM is halted. The controller never
  falls back to a ServiceAccount subject, including one with the Sandbox's name.
- An absent or unavailable binding gates starts with `IdentityMissing`. When the controller reports
  `status.stopStage: Stopped`, the operator can clear or rebind the Identity.
- A running incarnation keeps the subject its record names: deleting its Identity does not stop it,
  and the next start is refused with `IdentityMissing`. An incarnation whose record names another
  identity than `spec.identity` now does, which admission lets through only when a status report
  lags a start, is replaced (`RunnerCredentialMismatch`); an unbound record naming another identity
  is revoked first (`IdentityChanged`), so the next start has a fresh credential ID.
- A suspended Firecracker launcher whose identity changed is held with its checkpoint
  (`RunnerCredentialMismatch`), never resumed as the new identity; discarding the checkpoint for a
  cold start is not implemented yet.
- A deleted Sandbox that must run once more to seal waits for a live Identity.
- With `identity_claims.enabled`, a Sandbox claims the Identity incarnation `spec.identity` names
  (claim key `namespace/name/uid`), for as long as it names it, whether or not it runs. PolicyService
  refuses to delete a claimed Identity. `CreateEnvironment` claims right after the Sandbox is created
  (the UID does not exist earlier) and deletes the Sandbox if the claim fails; `SetEnvironmentIdentity`
  claims before the patch, releases it if the patch fails and releases the former claim after it commits.
  The controller repairs claims for the stored incarnation, releases
  when the binding is absent or unavailable, and releases after the Sandbox is gone, i.e. after its
  teardown. A claim that cannot be made (`IdentityClaimUnavailable`) starts nothing and never stops a
  running workload. The leader syncs all claims at startup and every `enabled.sync_interval`. With `disabled`
  no claim call is made. `identity_claims` is required; deployment configuration controls whether claims
  are enabled.

## Runtime lifecycle calls

The controller uses the historically named `runner_gateway_target` to call the stable
`sessions:8080` Service while sealing a Sandbox with `EnvironmentRuntime.Quiesce` or performing suspend
admission. It supplies the environment UID and incarnation UID; the receiving Environments replica
routes the request to its own Runtime connection. No per-Sandbox control Service is created.
Every Environments replica maintains an independent Runtime watch, fenced by Sandbox UID, the
Controller-bound workload UID and Runtime boot ID. This observer is separate from the Environments
proxy's per-replica Runtime observation and callable connection.

## Launch

- Every Sandbox gets a ConfigMap `<sandbox>-launch`, owned by it, holding its namespace, name, UID
  and `spec.bootstrap` as `launch.json`. A Pod mounts it read-only into its `environment-runtime` container; a VM
  gets it as a virtio disk of serial `agentplane-launch`. A template without a `runner` container,
  or that defines the launch volume itself, starts nothing.
- A changed `spec.bootstrap` reaches the Sandbox's next incarnation only.
- A ConfigMap of that name that the Sandbox does not own starts nothing.

## Deletion

- A deleted Sandbox with a state PVC of its own keeps its Pod or VM until its `Quiesced`
  condition is True. It is set once the runner has sealed every Session and the ingress has
  acknowledged each seal, so history holds every Session through its seal before its state goes.
  A stopped Sandbox runs once more to seal only if the runner that last connected is not the one
  recorded in `status.quiescedIncarnation`; one sealed when it was suspended is deleted as it is.
- The current validated incarnation stays published while it seals, including while its credential
  is reissued, so the Runtime proxy can continue reporting quiesce progress. A replacement must have its
  own binding accepted before publication. A restart needed for sealing waits for issuance and
  rotates the credential as an ordinary start does; deletion never reuses the previous workload's key.
- Then the Pod or VM is deleted. Once it, any VMI and every Pod or VM carrying the Sandbox's UID label
  are gone, the PVCs and the launch ConfigMap carrying that label are deleted, and once they are gone
  the controller revokes the Sandbox's WorkloadCredential, whose Certificates and Secrets go with it,
  and removes the Sandbox's row. An object another controller owns, such as a virt-launcher Pod, is waited for,
  not deleted. A PVC with the name of a pinned state or workspace claim but a different UID
  is a replacement, even if it copied the Sandbox UID label. Teardown neither deletes it nor waits for it.
- A Sandbox without a state PVC of its own never had a runner, so nothing is sealed.
- Nothing forces a seal: a Sandbox whose seal cannot complete stays recorded.
- No child has an owner reference, so no deletion propagation removes the Pod or VM before the seal
  completes. Namespace deletion does, and the unsealed tail of a Session's journal is lost.

## Status

`status.incarnation` names the Pod the runner runs in and its UID: the Sandbox's Pod, or its VMI's
virt-launcher Pod once Kubernetes assigns it a node. The `Running` condition is True while the Pod
runs (`PodRunning`) or the VMI runs (`VMRunning`). Otherwise it is False, with reason `Stopped`,
`Starting`, `PullingImage`, `Stopping`, `PodEnded`,
`VMEnded`, `SuspendPending`, `Quiescing`, `Deleting`,
`TemplateNotFound`, `TemplateInvalid`, `StateVolumeConflict`, `VolumeLayoutMismatch`,
`RunnerCredentialMissing`, `RunnerCredentialRequired`,
`RunnerCredentialPending`, `RunnerCredentialMismatch`, a pending WorkloadCredential's reason
(`Requested`, `RecordConflict`, `PredecessorDeleting`, or the Policy Controller's `Ready`
reason such as `CertificatePending`),
`VMIStopping`, `IncarnationUnpublished`,
`IdentityMissing`, `IdentityChanged`, `IdentityClaimUnavailable`,
`FirecrackerPending`, `FirecrackerLauncherLost`, `FirecrackerStatusUnavailable`,
`FirecrackerStatusMismatch`, `FirecrackerFailed`,
`PodConflict` or `VMConflict`
(a Pod or VM of the Sandbox's name that it does not control). Reasons are display only; readers
dispatch on typed status fields.

`status.stopStage` is how far the controller has taken stopping the workload, absent while it runs or
starts: `Quiescing` while it seals the current incarnation's Sessions before stopping or deleting it,
`Deleting` while a deleted Sandbox with nothing left to seal has its workload removed, and `Stopped` once no plain Pod or VM runs, or a Firecracker launcher has checkpointed RAM
while keeping its Pod, and the state volume is kept. Credential pending reasons requeue
while the Policy Controller issues the Sandbox's credential; conflicts
keep the workload from starting until resolved. `SuspendPending` holds a suspend while the runner's bootstrap
or a Session's setup is still running, so the suspend never interrupts it; a delete does not wait.
This hold has `status.operatingMode: Suspended` with no stop stage. When the hold ends, the controller
publishes `Quiescing` with the attempt before its Quiesce RPC. The Runtime proxy admits that RPC from the
controller through an informer snapshot that still shows the held suspend, but denies other Runtime
proxy methods there; incarnation, Pod readiness and caller checks still apply.
While a scheduled Pod is Pending, the reason is
`PullingImage` when its latest Event is an image pull, and the message carries that latest Event;
when no Event can be read the message says only that the Pod is not running yet.

`WorkloadReady` is True while the Sandbox runs and the incarnation Pod is Ready (`PodReady`).
Otherwise it is False with `PodNotReady` when everything runs but the Pod is not Ready, and else
with the reason and message of `Running`.

`EnvironmentRuntimeConnected` is True after an authenticated direct `WatchState` snapshot for the
current Sandbox UID and incarnation Pod UID, until 30 seconds without a heartbeat plus a one-minute
status grace. It is False with `NeverConnected`, `ConnectionLost` or `WorkloadNotReady`. The elected
Controller uses its own narrow SVID and an observe-only stream; it has no Runtime proxy command
authority. This stream establishes the process's immutable incarnation binding before the first
snapshot; stream loss does not clear that binding. Losing the
stream immediately disqualifies facts for idle suspension and quiescence,
then retries after one second. Connectivity loss restarts and replaces nothing.

A new leader discovers published incarnations from the initial cache list and opens new watches.
No observation or idle elapsed time survives takeover. Suspension and deletion conservatively
require sealing published incarnations that have not already been recorded quiesced. Controller
memory cannot prove that a Runtime never admitted work. Suspension can skip sealing a
previously published VM launcher when Kubernetes atomically accepts deletion of its exact
unassigned version. The last unsealed published incarnation remains in status when its Pod
disappears, so deletion can restart a runner against retained journals.
A replacement route is published before calling its incarnation-fenced Quiesce. Persisted quiesce attempts and retry
deadlines survive takeover; only a fresh matching quiesced snapshot or an acknowledged Quiesce RPC
completes the seal. Pod UID and local watch generation fence replaced streams; a new boot ID or
reopened stream restarts the full idle timer.

`Bootstrapped` is True once the Sandbox's bootstrap has run to success, and when the Sandbox has
none (`NoBootstrap`). It is Unknown with `BootstrapNotReported` while the incarnation's runner has
reported nothing, False with `BootstrapRunning` while the script runs, and False with
`BootstrapFailed` when it failed or was interrupted, which is terminal: the controller never
retries it. The persisted failed condition remains terminal for the same incarnation after takeover.

`Ready` is True while `WorkloadReady` and `EnvironmentRuntimeConnected` are True and `Bootstrapped` is True, and otherwise carries the status, reason and message of the first
condition that does not. A missing bootstrap report keeps readiness Unknown. It means the Sandbox can take work; the lifecycle phase is separate.
