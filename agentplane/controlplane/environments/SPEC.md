# Environment Controller

Reconciles each Environment, a row of the Environments database, into a Pod or KubeVirt VirtualMachine, and its state and optional workspace PVCs. An Environment is its state,
running or not; an **incarnation** is one Pod, or one run of the VM. An Environment is created from either:

- a template: the template UID it pins, a record in the Environments database, sets exactly one of `pod` or `vm`;
- a [typed spec](internal/service/SPEC.md#typed-specs), stored in its own record and immutable.
  The controller combines it with Agentplane's images, certificates, configuration and security settings, from the
  ConfigMap named by `pod_setup_config_map` for `kubernetes_pod` or `vm_setup_config_map` for `kubernetes_vm`. It reads that through the Kubernetes API at each
  start, so a running Environment keeps its images and picks up newer ones after suspend and resume. A missing or
  invalid setup holds a start at `SetupInvalid`, rechecked every minute, and does not disturb a running Environment.

## Deployment settings

The controller reads YAML settings from the read-only file named by
`AGENTPLANE_ENVIRONMENTS_CONFIG_FILE`, checked against [`config.proto`](config.proto). Missing required values or
invalid configuration fail startup; unknown keys are logged and ignored, so a pod on the previous release can read a
file written for the next. Metrics and health bind addresses default to `:8080` and `:8081`. Reloader restarts the
Deployment when the cdk8s-authored settings ConfigMap changes.

## EnvironmentService listener

`environment_service` configures EnvironmentService on every replica, independently of
Environment ownership. Each Environment has one reconciler. Inventory comes from records, independently of Runtime observations. A watch rereads the Environment on a row change and all Environments on LISTEN reconnect.

Explicit resume and the public `WakeEnvironment` RPC have no budget dependency. Standalone wake executors reserve by generation. Embedded [Dispatcher wake](../session_dispatcher/dispatcher/wake/manager.go) commits the debit with the guarded generation change after policy checks. A missing or deleting target costs no budget. A version conflict rolls back the debit.

The [shared listener](../README.md) authenticates workload and exact-role service SVIDs without TokenReview. Configure per-method roles and typed delegation. `template_writers` lists the service SVIDs allowed to read and write templates. API access grants no additional Runtime control authority.

Readiness depends on the bound listener, synchronized policy watches and a LISTEN round trip. It is independent of Environment ownership, reconciliation and Runtime readiness. Liveness stays independent of those watches. Listener failure stops the process. Shutdown withdraws health and allows [five seconds for RPCs to drain](../../grpc/graceful/stop.go). Reconnect interrupted watches and reconcile uncertain mutations before retrying.

## Live Runtime diagnostics

`EnvironmentService.GetRuntimeDiagnostics` is a native gRPC read for the exact App service SVID
(`spiffe://agentplane/app`), which enforces operator authorization at its browser boundary. The App
serves this procedure over Connect and forwards it on its existing EnvironmentService connection.
The Controller needs no HTTP listener. Other service roles, workload Identities, bearer credentials and
delegated envelopes grant no backend access. No new settings or manifest grants are needed. The
request names an exact Environment UID. Environments reads the Environment uncached
before and after the Runtime call; same-name replacement is `NOT_FOUND`, and a changed workload
incarnation is `ABORTED`.

The response includes that target, the workload Pod UID, completion observation time and the live
`GetStatusResponse` process/lifecycle snapshot, including its boot ID and excluding per-Session
rows even when an older Runtime still supplies them. The replica uses its existing fenced
Runtime connection and requires the snapshot's boot ID to match the authenticated watch. Watch
loss, an offline/unready/suspended Runtime or an absent transport returns `UNAVAILABLE`, never an
empty snapshot implying idle. Replaced observations are refused. The read never wakes, creates or
mutates an environment or Session and does not require Environment ownership. Callers provide a
unary deadline; the Runtime read inherits it. This is diagnostic evidence, not the canonical current
Session-status or archival-safety contract. The App uses this RPC for process and lifecycle
diagnostics. Session activity and archival safety come from the Dispatcher.

## Environment resource readings

`WatchEnvironmentResources` and `WatchEnvironmentResourceSummaries` are exact-target,
operator-only reads through the App. They do not wake the Environment and return available sources independently of Runtime connectivity. The batch accepts at most 100 targets and uses one metrics query for the namespace.
Only fresh readings generate warnings; unknown quantities are absent, including when a metric
server is down or a driver does not report filesystem statistics.

[Staging](../../../cluster/cdk8s/agentplane/staging.py) enables `environment_service.resource_metrics`.
The [Environments deployment](../../../cluster/cdk8s/agentplane/environment_controller.py) configures
the Mimir gateway and allows egress to it. [Node Alloy](../../../cluster/cdk8s/monitoring/node.alloy)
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
that permits the query from Environments; neither the browser nor the Environment contacts it.
No backend-specific auth settings are required by the query contract. Disabling the setting
returns `NOT_CONFIGURED` and makes no query; remove it before rolling back to an image that
does not recognize it.

Environments uses cAdvisor container working sets and the current Pod spec's container limits,
plus kubelet statistics for Sandbox-owned filesystem PVCs. The cAdvisor cgroup path must contain
the current Pod UID. Kubelet volume series identify claims by name; Environments verifies the
recorded PVC UID against Kubernetes and ignores samples older than the current claim. It does
not present a filesystem claim request as capacity, or show host-side metrics as guest usage.
Guest readings come separately through the Runtime proxy. For KubeVirt it retains
only the latest authenticated guest RAM and writable mount sample for root, state and workspace. Environments
uses current-incarnation samples no older than 30 seconds. A raw image's backing PVC is shown
separately from its guest filesystem; block workspaces only have an in-guest reading.
Follow-ups are tracked in [TODO.md](../../TODO.md).

<a id="optional-runtime-proxy-and-executor-receiver"></a>

## Optional Runtime lifecycle, diagnostics and Executor receiver

`environment_service.runtime_proxy` enables [Runtime forwarding](runtimeproxy/SPEC.md) on the
same every-replica listener. It is omitted in deployment configuration until
its accepting image is pinned. Each replica owns an independent Sandbox/Pod inventory and Runtime
watch, including standbys; it never consumes the owner's lifecycle facts. The inventory's Environments
are their rows, followed through change notices and re-read on every LISTEN connection change. Readiness additionally
requires a synchronized, healthy routing inventory, but no connected Runtime. Inventory or observer
supervisor failure stops the process. Losing a Runtime watch removes only that replica's callable
connection; calls retain Environment UID, Pod UID and boot-ID fencing and no automatic mutation replay.

Controller lifecycle calls use this proxy. App diagnostics use
`EnvironmentService.GetRuntimeDiagnostics`. Sessions delivery and central sampler Executor
use the separate [Runtime Gateway](../../runtime_gateway/SPEC.md). Direct and delegated Identity
execution requires the [identity_executor opt-in](runtimeproxy/SPEC.md#environment-runtime-proxy-authorization).

## State PVC

- A manager can [attach independent Volumes](internal/service/SPEC.md#independent-volumes)
  at creation. These keep their own names and UIDs, survive Environment deletion and never
  receive Environment ownership labels. The controller checks their recorded layout, claim
  UID and volume mode before startup. A pending PVC can wait for its first consumer.
  With `environment_service.independent_volume_defaults`, supply a HarnessStore UID
  and a workspace UID if the template declares a workspace. Allocate new
  Volumes in a pool before launching.
  The default creation and cleanup rules below apply to template-owned storage.
- By default an Environment gets `<sandbox>-state`, created from its template's `stateVolume` claim when
  the Environment is created, whether or not it is running. A HarnessStore Volume can fill this slot
  instead.
- The state volume requires a layout and a `Filesystem` claim. Pods and KubeVirt
  use `DirectoryTree`.
  The controller records the layout on each PVC and pins the claim's name, UID and layout in
  `status.volumes.state` before attaching it. An existing PVC without a creation record is rejected, including a controller-owned claim.
  A missing or changed claim, foreign PVC, lost or unsupported record, changed layout, or changed UID blocks workload
  start without replacing the retained PVC.
- The PVC carries the Environment's UID label and no owner reference, so the Pod going away or stopping
  never removes it, and no deletion propagation removes it before the seal completes. An Environment
  never uses a PVC labelled for another Environment, and reports `StateVolumeConflict` or
  `RuntimeVolumeConflict` instead.
- Deleting the Environment deletes its PVCs once its Sessions are sealed and its Pod or VM is gone, and
  its record goes only once they are gone (below). Stopping never does.

## Incarnations

- `status.operatingMode` (`Running` or `Suspended`) is whether the controller runs the Environment, and what
  the rest of this section calls running: `spec.running`, unless the controller suspended the Environment
  for idleness (`status.suspendedBy: Idle`) and `spec.wakeGeneration` still equals
  `status.suspendedAtWakeGeneration`. Readers of
  `spec.running` read the mode instead.
- `status.suspendedBy` says why an Environment is suspended and is absent while it runs: `Requested` when
  `spec.running` is clear, `Idle` when the controller suspended it for idleness. A requester that
  clears `spec.running` of an idle-suspended Environment replaces `Idle` with `Requested`.
  `status.suspendedAtWakeGeneration` is set exactly with `Idle`.
- While `spec.running` is set, a Pod Environment has one Pod, named after it and controlled
  by it, with the template's declared volumes backed by their PVCs. A plain Pod that goes away or ends while
  running is replaced by a new incarnation on the same PVC.
- Clearing `spec.running` deletes a plain Pod, once its published runner incarnation has sealed every
  Session (`status.quiescedIncarnation` names the sealed Pod). After ownership takeover, absent observation history does not prove that a published
  incarnation has nothing to seal. The Environment stays held, with `status.stopStage: Quiescing`, while the quiesce fails or
  the ingress has not acknowledged it. The controller persists the last request time and runner Pod
  UID in `status.quiesceAttempt` together with `status.stopStage: Quiescing` before calling the runner,
  so watch events and controller restarts cannot bypass its one-minute
  retry deadline. One handshake makes at most three attempts on `Unavailable` using fresh Runtime proxy
  connections within its existing 30-second total budget, always requiring the originally requested incarnation Pod UID.
  An incarnation change or authorization refusal is not retried, and an acknowledged unfinished
  seal returns to the persisted deadline. Fresh directly observed Runtime facts can complete the seal sooner. Applies only to a controller configured
  to seal.
- A resumed Environment whose Pod is already sealed gets a new incarnation, as a sealed runner takes no
  new Sessions.
- Optional `spec.idleSuspendAfter`, a duration of at least `environment_service.minimum_idle_suspend_after`
  (one minute on staging), suspends an idle Environment. Unset,
  the controller never suspends it for idleness. Once the runner has been idle that long, timed on
  the controller's clock from when it first saw that idle period, the controller asks the runner to
  quiesce only if it is still idle since then for Pod and VM templates.
  A runner that is busy again, or idle since another instant, refuses, and the wait
  starts over; a controller restart also restarts it. Terminals and background processes do not
  count as work. Idleness never deletes an Environment.
- `status.idleSuspendAt` reports the next suspension attempt time while this controller has seen an
  idle runner and `spec.idleSuspendAfter` is set. It uses the controller's clock, starts when the
  controller first saw the runner's current idle period, and moves to the retry deadline after a
  refused or failed quiesce attempt. It is absent while suspension is off, the runner is busy or
  absent, or the Environment is stopping, stopped, deleting or blocked. A controller restart restarts
  the idle timer and reports its recomputed deadline.
- `status.idleSuspendBlockers` reports the current reasons the connected runner is busy: `ActiveTurn`,
  `PendingCommand`, `Setup` or `Activation`, each with its `sessionId`; `ExecutorRelay` and `Admission` have
  no Session. It is empty when autosuspend is off or no current reason is reported. The controller publishes these only from
  a fresh direct Runtime snapshot for the current incarnation, and clears them when that connection is
  absent, stale or belongs to another incarnation.
- A wake that lands while a Pod or VM idle suspension is being recorded replaces the incarnation:
  that runner is already sealed to new work.
- Each incarnation reads its setup as it is when it starts: Agentplane's ConfigMap for an Environment with a
  spec, otherwise its template. Editing either never changes a running Pod or VM, its kind included.
- Runtime control uses the Environment Runtime as an mTLS server. The Environments Runtime proxy is its command client;
  the Environment Controller has a dedicated SVID authorized only for passive state observation. The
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
- Before starting a new workload, the controller requests the Environment's `WorkloadCredential`, named
  after and controlled by the Environment, with the Identity the Environment acts as as subject and no
  binding, and waits until the Policy Controller has issued it
  ([workload credentials](../../docs/workload_authentication.md#workload-registrations)). The leaf URI SAN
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
  Environment Pod; that token never authenticates an SVID hop.
- The controller binds the record to the Pod it created, or to the VM's first VMI carrying the
  VM's credential label, and publishes the incarnation once the record has accepted that binding
  for the credential ID the incarnation was started with. It names a VMI's virt-launcher Pod in
  the record once KubeVirt creates it. A Pod or VMI whose credential the record no longer issues
  is deleted, or halted, and never accepted. A credential ID lives exactly as long as its accepted
  binding: when the incarnation goes, the controller clears the binding, the record's ID rotates,
  and the next start renders the fresh credential. If KubeVirt replaces a VMI while the VM still
  carries the old credential, the controller halts the replacement and clears the binding, so a
  replacement never inherits a credential issued to its predecessor. An Environment with nothing
  running and nothing to run has no record, so no earlier incarnation's certificate verifies.
- `status.runnerCredential` is the incarnation the controller accepted: its kind, the Pod UID and
  the last accepted VMI UID. Only the controller writes it, through the status subresource, so a
  writer of the Environment's spec or metadata cannot rebind it.
- Credential decisions are applied to the child before `status.runnerCredential` is published with
  the final reconciliation status. VM annotations retain the active credential and accepted/last
  VMI UIDs; after a status conflict or controller restart, reconciliation recovers the binding from
  those annotations without rotating the credential or accepting a replacement incarnation.
- An older running Pod or VM without a runner credential follows the normal quiesce and stop path;
  the controller does not halt an active VM just to install credentials.
- Each Pod and VM carries the spec rendered from the template when it started
  (`agentplane.allegedly.works/rendered-spec`), for diffing against what the template renders now.
- A template that does not exist, sets none or multiple kinds, has an incompatible workspace layout, or
  defines its state or workspace volume itself, starts nothing.

## VMs

- When the cluster does not serve KubeVirt's API, a VM Environment reports `Running=False` with reason
  `KubeVirtMissing` and creates no VM. Pod Environments remain available.
- A VM Environment has one VirtualMachine, named after it and controlled by it. While `spec.running`
  is set its run strategy is `Always`, so KubeVirt replaces a VMI that ends; clearing it sets
  `Halted`. Stopping keeps the VM and its disks.
- Each start of a halted VM sets its spec from the template as it is then; its disks stay.
- The guest gets the state PVC via virtiofs under the template's state volume name.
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
  and guest mounts are recorded in [`env/images/vm_guest_contract.json`](../../env/images/vm_guest_contract.json);
  the guest image build asserts its evaluated mounts against that contract.
- Each of the template's DataVolume templates is named `<sandbox>-<name>`, and the template's
  volumes naming it follow. Those disks belong to the VM: they outlive stops and go with the VM.
- Optional `workspaceVolume` declares a retained workspace's name, claim and required layout:
  `DirectoryTree`, `RawDiskImage` or `BlockFilesystem`. Directory trees mount in Pods or reach VMs
  through virtiofs; disk layouts attach to VMs and require explicit `ext4`.
  The layout and claim mode must agree. Pod and VM state PVCs remain `DirectoryTree`.
- The Environment owns `<sandbox>-workspace`, which survives suspension and compatible kind changes.
  The PVC's creation record persists its layout and claim declaration, and `status.volumes.workspace`
  pins its name, UID and layout. A restart recovers a recorded claim, never adopts unrecorded contents.
  A changed layout, incompatible attachment, conflicting identity or omission of a retained workspace
  refuses the next start with `VolumeLayoutMismatch`, before replacing a workload. No conversion or
  reformatting occurs. [Storage contract](docs/environment_storage.md).
- A kind change cannot discard a retained VM's DataVolume disks. Custom VM templates without a
  managed workspace declaration continue to use their own DataVolumes across stop/start.
- The VM, its VMI and its virt-launcher Pod carry the Environment name and UID labels. The controller does not set
  the launcher's ServiceAccount: KubeVirt sets one only from a volume the guest could read, so the
  namespace's launcher admission sets the default account with token automount disabled.

## Identity

- An Environment's acting Identity is an exact name and UID in its policy namespace. Admission lets
  the binding change before the controller's first status report or at `status.stopStage: Stopped`.
- A missing or stale UID is never recovered from the current name, a claim, or a `WorkloadCredential`.
  It blocks new starts, and claim sync drops any claim that is not backed by an exact live pin. An
  operator can explicitly rebind a stopped Environment; authoring resolves the selected name to a live UID
  and checks a supplied UID before writing it.
- The controller and Session admission require the bound UID to match the live Identity. Reusing a
  name leaves the earlier binding unavailable until the operator explicitly rebinds it. The controller creates no
  ServiceAccount and no `PolicyBinding` for it; what it may do comes from the Identity's bindings,
  which a launch creates before the Environment. The launch passes the Identity's UID to `CreateEnvironment`.
- Its Pods run as the namespace's `default` ServiceAccount with `automountServiceAccountToken: false`,
  whatever the template names. A VM's launcher runs the same way; the launcher admission
  admits it through the VMI's owner chain, the VM's Environment labels and the credential the
  controller recorded on the VM as accepted for that VMI.
- Its `WorkloadCredential`'s required subject is the bound Identity, checked against live PolicyService state
  before each start.
- A Sandbox-owned `WorkloadCredential` without an Identity subject is revoked before the next start;
  a running Pod with such a record is replaced, and a running VM is halted. The controller never
  falls back to a ServiceAccount subject, including one with the Environment's name.
- An absent or unavailable binding gates starts with `IdentityMissing`. When the controller reports
  `status.stopStage: Stopped`, the operator can clear or rebind the Identity.
- A running incarnation keeps the subject its record names: deleting its Identity does not stop it,
  and the next start is refused with `IdentityMissing`. An incarnation whose record names another
  identity than `spec.identity` now does, which admission lets through only when a status report
  lags a start, is replaced (`RunnerCredentialMismatch`); an unbound record naming another identity
  is revoked first (`IdentityChanged`), so the next start has a fresh credential ID.
- A deleted Environment that must run once more to seal waits for a live Identity.
- With `identity_claims.enabled`, an Environment claims the Identity incarnation `spec.identity` names
  (claim key `namespace/name/uid`), for as long as it names it, whether or not it runs. PolicyService
  refuses to delete a claimed Identity. `CreateEnvironment` claims right after the Environment is created
  (the UID does not exist earlier) and deletes the Environment if the claim fails; `SetEnvironmentIdentity`
  claims before the patch and releases the former claim after it commits. If the patch fails,
  the next sync removes any unused claim. A competing request may have committed the same claim.
  The controller repairs claims for the stored incarnation, releases
  when the binding is absent or unavailable, and releases after the Environment is gone, i.e. after its
  teardown. A claim that cannot be made (`IdentityClaimUnavailable`) starts nothing and never stops a
  running workload. Replicas serialize a namespace-wide sync of all claims at startup and every `enabled.sync_interval`. With `disabled`
  no claim call is made. `identity_claims` is required; deployment configuration controls whether claims
  are enabled.

## Runtime lifecycle calls

The controller uses `lifecycle_gateway_target` for Runtime observation and quiescence. The Runtime Gateway checks lifecycle requests against the Environment owner, revision,
assignment generation, incarnation and boot ID. The controller does not replay a lost reply on
another transport. No per-Sandbox control Service is created.

## Launch

- After issuance the controller writes the owned ConfigMap `<sandbox>-launch` before starting
  compute, including a recovery start to seal Sessions. Its binary `launch.pb` carries the exact
  Environment name and UID, the issued control URI, Session storage scope and optional HarnessStore
  Volume UID. Pending issuance leaves the previous file intact. A Pod mounts it read-only
  in the `environment-runtime` container. A KubeVirt VM
  gets a virtio disk with serial `agentplane-launch`. A Pod template missing that container or
  defining the launch volume itself cannot start.
- A ConfigMap of that name that the Environment does not own starts nothing.

### Rolling upgrade of Environment addresses

The [Runtime launch reader](../../env/runtime/docs/config.md) requires the issued control URI.
The URI pins a credential. Kubernetes coordinates remain a backend concern.
Check these gates before deploying a runner disk that requires it. Image pins in Git alone cannot
establish which binaries and launch files a restart will use.

1. Confirm the controller in every active and restartable Sessions replica writes URI-only launches
   ([#28424](https://github.com/agentydragon/ducktape/pull/28424)). Before that writer runs,
   Pod and KubeVirt runner disks must already read URIs
   ([#28311](https://github.com/agentydragon/ducktape/pull/28311)). Include saved templates,
   running workloads, recovery and rollback candidates. Updating a template leaves running
   workloads on their original disks.
2. Decode `binaryData["launch.pb"]` in each owned launch ConfigMap as `agentplane.env.Launch`.
   Check the Environment name and UID, the exact issued `environment.control_uri` including credential
   ID and the absence of retired Environment tag 1. Check the actual mounted file too. A Pod projection
   can lag, and restarting the service in a VM can reuse its boot-time launch disk. Wait for
   projection or boot a fresh VMI under the URI writer as needed.
3. For suspended, deleting and recovering Environments, verify the controller will regenerate
   the file after issuance and before compute starts, including a restart to seal. Pending issuance
   can leave the old file intact. Keep a dual reader wherever an old or unverified input can
   still reach Runtime, including a checkpoint restore. Never patch an immutable input in place.
4. To roll back, restore dual-reader runner disks first. Verify the mounted pin and authenticated
   Runtime startup after reconciliation. Keep the URI writer until no URI-required Runtime can
   start or restart. Recheck inputs after any writer rollback. A namespace-only reader cannot
   start with URI-only files.

Executor addresses roll out independently. Upgrade Runtime, History ingress and the sampler's
retained configuration reader before enabling a sampler writer that omits the namespace and
owner. Include recovery images and retained checkpoints when checking support for exact name
and UID. The gateway checks the live assignment before returning a replacement incarnation.
Runtime checks the destination and incarnation. Old destinations must carry both the namespace
and a matching owner. Runtime derives the expected namespace from the launch URI. Neither
field selects an Identity. Roll back only to samplers that can start without
`environment_namespace` (#28424 or later).
Python `EnvironmentControlClient` callers must supply resolved proxy endpoints. Resolve any
`{namespace}` template from deployment settings before constructing the client. Destinations
never select the endpoint.

Roll back the sampler writer before its readers. Keep the readers until affected Sessions and
journals retire or undergo the [coordinated sampler migration](../../sampler/README.md#running).
Only that migration changes retained executor addresses and their local protection bindings
together. Leave History journals and immutable checkpoint inputs intact.

## Deletion

- A deleted Environment with a state PVC of its own keeps its Pod or VM until its `Quiesced`
  condition is True. It is set once the runner has sealed every Session and the ingress has
  acknowledged each seal, so history holds every Session through its seal before its state goes.
  A stopped Environment runs once more to seal only if the runner that last connected is not the one
  recorded in `status.quiescedIncarnation`; one sealed when it was suspended is deleted as it is.
- The current validated incarnation stays published while it seals, including while its credential
  is reissued, so the Runtime proxy can continue reporting quiesce progress. A replacement must have its
  own binding accepted before publication. A restart needed for sealing waits for issuance and
  rotates the credential as an ordinary start does; deletion never reuses the previous workload's key.
- Then the Pod or VM is deleted. Once it, any VMI and every Pod or VM carrying the Environment's UID label
  are gone, the PVCs and the launch ConfigMap carrying that label are deleted, and once they are gone
  the controller revokes the Environment's WorkloadCredential, whose Certificates and Secrets go with it,
  and removes the Environment's row. An object another controller owns, such as a virt-launcher Pod, is waited for,
  not deleted. A PVC with the name of a pinned claim (including a retired Runtime claim) but a different UID
  is a replacement, even if it copied the Environment UID label. Teardown neither deletes it nor waits for it.
- An Environment without a state PVC of its own never had a runner, so nothing is sealed.
- Nothing forces a seal: an Environment whose seal cannot complete stays recorded.
- No child has an owner reference, so no deletion propagation removes the Pod or VM before the seal
  completes. Namespace deletion does, and the unsealed tail of a Session's journal is lost.

## Status

`status.incarnation` names the Pod the runner runs in and its UID: the Environment's Pod, or its VMI's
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
`PodConflict` or `VMConflict`
(a Pod or VM of the Environment's name that it does not control). Reasons are display only; readers
dispatch on typed status fields.

`status.stopStage` is how far the controller has taken stopping the workload, absent while it runs or
starts: `Quiescing` while it seals the current incarnation's Sessions before stopping or deleting it,
`Deleting` while a deleted Environment with nothing left to seal has its workload removed, and `Stopped` once no plain Pod or VM runs, and the state volume is kept. Credential pending reasons requeue
while the Policy Controller issues the Environment's credential; conflicts
keep the workload from starting until resolved. `SuspendPending` holds a suspend while a Session's setup is still running, so the suspend never interrupts it; a delete does not wait.
This hold has `status.operatingMode: Suspended` with no stop stage. When the hold ends, the controller
publishes `Quiescing` with the attempt before its Quiesce RPC. The Runtime proxy admits that RPC from the
controller through an informer snapshot that still shows the held suspend, but denies other Runtime
proxy methods there; incarnation, Pod readiness and caller checks still apply.
While a scheduled Pod is Pending, the reason is
`PullingImage` when its latest Event is an image pull, and the message carries that latest Event;
when no Event can be read the message says only that the Pod is not running yet.

`WorkloadReady` is True while the Environment runs and the incarnation Pod is Ready (`PodReady`).
Otherwise it is False with `PodNotReady` when everything runs but the Pod is not Ready, and else
with the reason and message of `Running`.

`EnvironmentRuntimeConnected` is True after a matching authenticated gateway snapshot for the
current Environment UID and incarnation Pod UID, until 30 seconds without a heartbeat plus a one-minute
status grace. It is False with `NeverConnected`, `ConnectionLost` or `WorkloadNotReady`. The [Environment owner](README.md#reconciliation-and-handoff) binds the boot with its narrow observe-only SVID and consumes [fresh gateway observations](../../runtime_gateway/SPEC.md#controller-lifecycle). It has no Runtime proxy command authority. Stream loss preserves the binding but immediately disqualifies facts for idle suspension and quiescence. The observer retries after one second. Connectivity loss restarts and replaces nothing.

A new owner discovers published incarnations from the initial cache list and opens new watches.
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

`Ready` is True when both `WorkloadReady` and `EnvironmentRuntimeConnected` are True.
Otherwise it carries the status, reason and message of the first unmet condition.
A ready Environment can take work. Its lifecycle phase is reported separately.
