# Environments

Environments serves EnvironmentService on every replica at `sessions:8080`, using the
Session Dispatcher server SVID; each Environment has one owner for reconciliation and Runtime observation.
[Serving contract](SPEC.md#environmentservice-listener). App and Actions use service SVIDs. Actions preserves effective-Identity delegation for list/get/resume and the separate launcher grant for reviewed orchestration. Managed Environment CLIs use the dedicated local route. Dispatcher uses the local API for inventory and automatic wake. `wake_executors` grants `WakeEnvironment` to exact service SVIDs. `wake_service_callers` names the service requesters it accepts.

`environment_service.runtime_proxy` enables lifecycle and diagnostic forwarding on the
EnvironmentService listener ([receiver contract](SPEC.md#optional-runtime-lifecycle-and-diagnostics-receiver)).
The App uses `EnvironmentService.GetRuntimeDiagnostics`. Sessions starts no direct Runtime watches.

The standalone [Runtime Gateway](../../runtime_gateway/SPEC.md) serves HarnessHost and Executor. It watches Runtime assignments through EnvironmentService and authenticates Runtime connections locally. Its image is `agentplane-runtime-gateway`.

[`client/`](client/) holds the packages other components import: `reference` (the names and metadata that refer to an
Environment), `access` (environment lifecycle rules) and `observedstate` (the descriptor's suspension values).

The controller reconciles each Environment record into state and optional workspace
PVCs. While the Environment runs, its template selects a Pod or KubeVirt VM running as the Identity named in the spec.
Contract: [`SPEC.md`](SPEC.md). Requesters write Environment desired state through EnvironmentService; this
controller reconciles each Environment and owns its status. Each runner serves mTLS on its workload network, and the Environments proxy connects to the
current incarnation using its per-incarnation certificate. The Environment owner binds the workload and boot directly with a narrow SVID, then uses [matching gateway observations](../../runtime_gateway/SPEC.md#controller-lifecycle). Proxy watches cannot replace the binding. History and telemetry
use the egress sidecar's platform routes. The Environment's identity reaches its runner
through the Environment's launch ConfigMap (a Pod mounts it, a VM gets it as a disk). Session launch
defaults live in the app's preset catalog and are resolved before an opening reaches the Dispatcher.
Deletion first has the runner seal every
Session: the controller calls `GatewayLifecycleService.Quiesce` through the Runtime Gateway and sets the
`Quiesced` condition. Suspension seals the same way before the Pod stops, recorded as
`status.quiescedIncarnation`. The controller uses `lifecycle_gateway_target` with the client certificate
from `runner_gateway_tls`. The controller's `runtime_watch_heartbeat_timeout` bounds both the initial
Runtime binding and silence between gateway observations. `quiesce_timeout` bounds each Quiesce RPC
within the remaining Environment writer deadline. Both are positive durations and default independently
to 30s when omitted. Wait for all controller replicas to upgrade before relying on overrides.
`identity_claims` is a required setting (`disabled: {}`, or `enabled` with `request_timeout` and `sync_interval`) for the Environments' claims on their Identities; see [SPEC](SPEC.md#identity).
Storage layouts, compatible attachments and retained identities: [Environment storage](docs/environment_storage.md).

Each incarnation runs with the Environment's `WorkloadCredential`, which the controller requests
through [`identity/credentials/requester`](../../identity/credentials/README.md) and the Policy Controller
issues; the controller creates no Certificate. It starts a runner only once the record is issued,
binds the record to the Pod or VMI it started, and publishes that incarnation once the record
accepted it. See [authentication and cutover](../../docs/runner_control.md#authentication-and-incarnation-binding).
The issued Secret permits both server auth for Runner control and client auth for the egress
sidecar's separately selected mTLS proxy hop. Pod projections go to Runtime and, when present,
egress-sidecar; runtime-only custom templates remain supported. Workload containers do not mount
it. For a KubeVirt launcher relay, admission checks the record's accepted binding against the
current VMI before mounting that Secret into the sidecar; it does not mount it into a workload
container.

Because that condition is set only once the History Service's ingress has
acknowledged every seal, deleting an Environment waits while the History Service is down or rolling;
everything else the controller does is unaffected.

A [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime) controller:

- [`environmentapi`](environmentapi/types.go) contains the Environment record and scheme, with Bazel
  visibility limited to Environments. Crossplane compiles the [template schema](templatespec/types.go)
  against its own Kubernetes dependencies. Bazel runs the pinned `controller-gen` and Go SDK to
  generate deep-copy methods from declared inputs.
- [`controller.go`](internal/controller/controller.go): one reconcile per `Sandbox`. Its VM, VMI, ConfigMap,
  Pods and state and workspace PVCs (by the Environment label) map back to it; a template's record store notice
  ([`templates.go`](internal/controller/templates.go)) retries the Environments naming it, and an Identity change
  retries every Environment. A start waiting for its credential retries until PolicyService reports it issued.
  Every object the controller makes for an Environment also carries the Environment's UID label (`agentplane.allegedly.works/sandbox-uid`), which names its
  Environment without an owner reference or the name.
- [`teardown.go`](internal/controller/teardown.go): a deleted Environment's Pod and VM, then its PVCs and launch
  ConfigMap, found by the UID label, deleted before the Environment's record goes.
- [`records.go`](internal/controller/records.go): the controller reads Environments from their rows and every other kind
  from the API server, and requeues each Environment whose row changes.
- [`vm.go`](internal/controller/vm.go): a VM Environment's VirtualMachine (types from `kubevirt.io/api`), its run strategy,
  and the VMI and virt-launcher Pod its status comes from.
- [`internal/runtimecredentials`](internal/runtimecredentials): credential decisions, Identity subject fences
  and WorkloadCredential requests. It receives object snapshots and holds no Kubernetes client.
  The controller reads those objects and applies its closed outcomes, with VM writes in `vm.go`,
  Pod replacement through the existing delete path and credential binding in the final status write.
- [`environment_runtime_credential.go`](internal/controller/environment_runtime_credential.go): credential mounts.
- [`state_volume.go`](internal/controller/state_volume.go): the state layout contract, PVC creation record and identity binding.
- [`workspace.go`](internal/controller/workspace.go): workspace layout validation, its PVC creation record and persisted claim binding.
- [`identity.go`](internal/controller/identity.go): the live `Identity` gate and object reads for credential subject decisions.
  A retained legacy credential without an Identity is revoked before
  the next start; a running incarnation with one is replaced.
- [`controlplane/cmd/main.go`](../cmd/main.go): the manager, its cache limited to one namespace.
- [`cache.go`](internal/controller/cache.go): the cache holds only objects carrying the Environment label (ConfigMaps,
  and the other kinds it creates or watches), every Identity in the namespace and Pod Events.
  Runtime facts come only from direct in-memory observation. The Controller does not read
  per-Sandbox connection Leases or create per-Sandbox routing Services or EndpointSlices. It needs no Kubernetes Lease permissions.
  RBAC cannot select by label, so the Role
  still grants `list`/`watch` on those kinds.

Ordinary child resources use narrow server-side apply updates after an uncached ownership
check. Creation is exclusive, so a same-name collision cannot adopt a foreign resource. PVCs
retain their creation records and are never reapplied from a changed template.

## Upgrading Environments with legacy launch scripts

See [why we retired run-once bootstrap](../../docs/adr_environment_bootstrap.md).

Remove bootstrap from presets and creation requests first. Allow any running script to finish.
Roll out Environments before replacing Runtime images. An old controller with a configured script
waits for a result that a new Runtime never sends. During the rollout, an exact retry can still
recover the original creation receipt. New requests carrying the retired field fail validation.

[Goose 36](migrations/00036_default_retired_bootstrap.sql) gives `environment_spec.bootstrap_utf8`
an empty default. New writers omit the column. Older writers still name it when replacing
the spec, even on a status write. Both work with this schema. Only the historical
[object backfill](internal/recordstore/legacy/object.sql) needs to supply the old value
before the default exists. Keep the immutable creation receipt for exact retries.

Deploy the release containing only the writer change first. Before deploying
[Goose 37](migrations/00037_drop_retired_bootstrap.sql), verify all three gates.

1. Every Sessions replica and any standalone Environments writer has rolled to the
   Goose 36 writer or later and all previous processes have exited. Verify image revisions
   even when the database already reports 36. The migration lock serializes startup
   migrations, but serving replicas can keep writing.
2. No live or restartable Runtime can send the retired `Bootstrap` blocker. Check the
   runner disk in active Pods, VM instances and saved templates against
   [the retirement change](https://github.com/agentydragon/ducktape/pull/28254).
   A new template alone does not replace an existing runner. Let any active script
   finish before replacement. The new controller rejects snapshots with that blocker.
3. The previous controller has reconciled all records, including stopped Environments.
   Verify [the stored inventory](../../plans/migration_census.md#retired-environment-bootstrap)
   again. Investigate previously failed scripts before relying on workspace contents.

Goose 37 refuses to drop a nonempty script under the table lock. After the drop, roll
back only to a writer that omits the column, such as the Goose 36 release. Check
`Ready`, Session startup and a status write after reconciliation. Reverting binaries
cannot restore scripts already cleared from Environment records.

## Environment records

[Environment records](environmentapi/types.go) live in the Environments database.
The [record store](internal/recordstore/store.go) reads by namespace and name or exact UID,
and lists pages in name order. The UID identifies one incarnation of a reusable name.
The revision fences writes and ownership changes. The generation tracks desired state.
The optional launch preset maps directly to the database column. Only the legacy JSON
decoder reads it from a label. Kubernetes clients and schemes handle the actual workload objects.
The database retains the existing metadata encoding for labels and annotations, and
[migrations](internal/recordstore/environment_migration.go) decode older JSON records.
The Environment Controller reconciles desired state and owns status. EnvironmentService reads
[exact Environment incarnations and Identity bindings](internal/environmentreader/reader.go)
and serves the canonical `EnvironmentDescriptor` through get, list and watch.
[Management RPCs](internal/service/management.go) provide template listing,
idempotent creation and [guarded updates](internal/service/management/access.go)
for suspension, deletion and policy changes.

The Dispatcher reserves budget for automatic wake on send. Environments handles both automatic
wake and explicit resume. See the [lifecycle guide](lifecycle/README.md) for the
write path and [authority rules](lifecycle/SPEC.md#authority) for the distinct
Identity, broker and operator grants. Despite its name, `spec.resumePolicy.allowOwnServiceAccount`
opts the Environment's exact live Identity into automatic wake from idle suspension only.

`status.operatingMode` is the controller's effective-mode report. It is absent until the controller
first reconciles a new Environment, so descriptors expose an unspecified mode and phase instead of
deriving actual state from `spec.running`. Deletion requires an explicitly reported `Suspended` mode;
send-triggered wake work stays queued without a wake deadline until a mode is reported.

`status.idleSuspendBlockers` carries the live runner reasons that prevent autosuspension. Inventory
readers project it as `EnvironmentDescriptor.observed_state.autosuspend_blockers`, preserving reasons and
nullable Session IDs.

`spec.inboxTags` are plain strings with no backing object; a `session_inbox_access` rule targeting
one covers every Environment holding it ([messages](../../subscriptions/docs/agents/messages.md)).

Kubebuilder markers on [`EnvironmentTemplateSpec`](templatespec/types.go) shape
`spec.forProvider` in Crossplane's `EnvironmentTemplate` CRD. The
[admission test](templatespec/test_template_admission.py) exercises the generated CEL
rules on a real API server. Bound every list a rule iterates or sits under with `MaxItems` to stay
within the server's cost budget.

For integration tests, [`EnvironmentCluster`](testing/environmentcluster/kubernetes.py) seeds a running Environment in the
Environments database and its Pod on an envtest API server.
[Namespace helpers](testing/environmentcluster/environment_namespace.py) provide shared Kubernetes fixture operations.

## Rolling out EnvironmentTemplate fields

During the `runtimeVolume` rollout, a CEL rule read a missing field and blocked status
updates on existing declarations. Once the manifests supplied the field, older Sessions
replicas rejected it as unknown. All four templates still showed `Ready=True` while
`Synced=False`. A new start uses the saved spec for the pinned UID, so a failed update
can leave it on an older image or mount layout.

For a field that changes how an Environment starts, split the rollout at these checks:

1. **Deploy readers first.** Teach [EnvironmentService](internal/service/templates.go)
   and the record store to accept the new field and keep the current declarations usable.
   Leave writers on the existing shape. Test both shapes through the template RPC and
   readback. Wait for every Sessions replica to run the new reader.
2. **Expand admission.** Ship the provider and generated CRD with the field optional.
   Guard CEL access with `has()` and validate supplied values. In the
   [admission test](templatespec/test_template_admission.py), install the previous
   declaration before upgrading the CRD. Check a status update on that object, a valid
   new spec and rejection of an invalid value. Verify the installed CRD and provider.
3. **Update writers.** Publish any required guest images and launcher first. Change
   the rendered declarations in place. For each UID, check `Synced=True` and
   `Ready=True` after the change and compare the saved fields and image references
   with the desired spec. For storage changes, check the effective mounts and a restart
   on the retained volumes before requiring the field or retiring the old reader.

If a check fails, stop advancing. While both forms work, revert declarations and paired
image pins together and verify saved specs before rolling readers back. If the field is
already required, restore compatible admission first. Recreating a template under the
same name breaks existing Environment UID bindings.

## Running

The cdk8s construct in `cluster/cdk8s/agentplane/environment_controller.py` owns the Environments
Deployment and RBAC. The templates' specs are rendered in `environment_pod.py`, and staging declares them as
EnvironmentTemplate records (`staging.py`). CI publishes the serving
image as `agentplane-environments`. The process reads YAML settings from the path in
`AGENTPLANE_ENVIRONMENTS_CONFIG_FILE`, checked against [`config.proto`](config.proto); `environment_controller.py` renders
them.

```bash
AGENTPLANE_ENVIRONMENTS_CONFIG_FILE=<settings.yaml> \
  bb run //agentplane/controlplane/environments/cmd:sandbox-controller
```

At startup the controller discovers whether the cluster serves KubeVirt's API and only then watches
VirtualMachines and VMIs. Without that API, VM Environments report `Running=False` with reason
`KubeVirtMissing`, and Pod Environments are unaffected. It uses the
in-cluster config or `KUBECONFIG`, serves metrics on `:8080` and `/healthz`/`/readyz`
on `:8081`, and claims Environment rows for reconciliation.

In staging, [Sessions](../session_dispatcher/README.md#deployment) runs the controller.
Environments keeps its records in the Sessions database: startup
checks publication and opens `environment_records`. Standalone fixtures can use a separate
database. Each replica applies Environment migrations before the manager starts.
Each `sandbox_record` row holds the Environment UID, namespace, name, pins and revision.
[Typed child records](internal/sqlcdb/store.sql) supply the rest of the snapshot.
EnvironmentService enforces admission, including requiring a stop before an Identity change.
Writers check name availability or the observed revision. Each change notifies
`sandbox_record_changes` with `namespace/name` in the same transaction. The controller updates
status, removes records after teardown and relists on LISTEN reconnect.

### Typed Environment fields

Get and List read spec, lifecycle, binary details and Runtime assignment together. Incomplete
or corrupt snapshots fail the read. [Writers](internal/recordstore/writes.go) lock the parent
before replacing fields. [Dispatcher admission](../session_dispatcher/internal/store/store.go)
reads the deletion flag in a fresh statement after taking the parent lock. Keep UIDs stable
across upgrades, including assignment and volume references.

Check [coverage](../../plans/migration_census.md#environments-and-dispatcher-session_dispatcher)
and active versions before crossing each boundary. An upgrade from an older deployment
may need intermediate binaries.

- **Create retries.** Keep `environment_create_receipt` keyed by Environment UID.
  [Goose 22 and 23](internal/recordstore/environment_migration.go) require old object-only
  and annotation writers to have stopped, respectively. Goose 22 catches up retryable receipts.
  Goose 23 removes a legacy annotation only after checking caller SPIFFE ID, initial Identity UID
  and decoded request against a receipt under lock. Missing or conflicting evidence stops cleanup.
  Never infer retry authority from a count or an unrecognized annotation.
- **Environment records.** [Goose 25 and 26](internal/recordstore/details.go) backfill and verify
  the reconstructed inventory against the original objects under lock. Repair gaps under those
  locks in a new migration. Before [typed-only writes](migrations/00027_typed_writes.sql),
  require compatible readers. Before [Goose 28](migrations/00028_drop_environment_object.sql),
  require every reader and writer to work without `sandbox_record.object`, including rollback images.
- **Templates.** Require readers of `template_fields` before [Goose 30](migrations/00030_template_writes.sql).
  Require typed writers before [Goose 31](migrations/00031_drop_template_spec.sql)
  drops `environment_template.spec` and the import trigger.

Check Runtime observations separately. An old condition cannot establish current readiness.

### Runtime assignment storage

Migration 16 makes `runtime_assignment` the only stored copy. Updates still take the
Environment row lock, advance its resource version and notify watchers in the same
transaction. A withdrawal retains its generation even after the endpoint is gone.

**Deployment gate:** Roll the intermediate release to every replica before
starting the contract. Its running readers and writers detect the validated
`runtime_assignment_only_in_columns` constraint in their transaction and switch
formats as migration 16 commits. The original expand binary interprets absent
JSON as withdrawal and must be retired before this step.

The migration locks both tables against writes and compares each assignment before
removing the JSON copy. On disagreement it rolls back. Reconcile the reported UID
on the intermediate release and retry. After commit, roll back only to the
intermediate release or newer. Older binaries require restoring the JSON copy.

### Acting Identity UIDs

An Environment binds an exact Identity name and UID. Authoring may resolve an explicitly selected name
to its live UID when writing a new binding; requests that include a UID must still match that live
Identity. Reads, controller reconciliation and claim sync never recover a missing or stale pin from the
current name, an Identity claim or a `WorkloadCredential`.

Explicit rebinds append a fresh binding ID to the Environment claim key. An
earlier release can only remove its own binding, even when the Identity
changes back. The write transaction takes a shared lock against controller
claim sync before registration and holds it until commit. During upgrades
and rollbacks, pause rebinds until all writers and claim sync agree
on the binding ID format, then verify claim sync.

A missing or stale pin blocks new starts. The controller keeps an already-running incarnation and its
issued subject, while claim sync removes claims that no longer correspond to an exact live pin. To
resume under a live Identity, stop the Environment and explicitly rebind it. Keep UID checks in rollback
images as well.

EnvironmentService answers Get, List and Watch from the rows: a watch re-reads an Environment when its row's notice arrives, and every row it shows or
the table holds when the LISTEN connection drops or returns. The Runtime proxy reads Environments from
the rows too, with no Environment informer: it reconciles an Environment's Runtime observer when its row's
notice arrives, and every recorded Environment when the LISTEN connection drops or returns. Its Pods and
KubeVirt objects stay informer reads. A replica is not ready while that connection is down.

The record store also holds the templates Environments name, as `environment_template` rows written through
EnvironmentService's template RPCs by the services in `environment_service.template_writers`
([service README](internal/service/README.md)): in staging the Crossplane provider, in the system tests the
fixture's stand-in for it. A new Environment resolves its template name once in the same transaction that writes its
row, and stores that UID in `sandbox_record.template_uid`. If the name is absent, the row stays unresolved. Once
created, the template name and UID are immutable together: retries and spec, status, or deletion writes do not
resolve the name again. An unresolved reference stays unresolved if a template later takes the name.

At each start the controller reads the live spec by the recorded UID. In-place template edits take effect at the
next start. A deleted template makes the next start report `TemplateNotFound`, even if its name is reused. An
existing workload keeps its rendered spec. The controller uses the display name to route
`environment_template_changes` notifications. After a LISTEN gap it queues every Environment in one namespace scan, including
those whose template disappeared during the gap.
`ListEnvironmentTemplates` lists the live template names.

A legacy backfill could only resolve names present at migration time. A pin from that backfill
cannot prove historical template identity. An unresolved or deleted UID yields `TemplateNotFound`.

## Reconciliation and handoff

Each [controller](internal/controller/ownership.go) claims Environments individually in [PostgreSQL](internal/recordstore/ownership.go). Successful passes schedule renewal within one third of `sandbox_ownership_duration`. A clean drain expires the process's claims and wakes peers. After a crash a peer can take over at expiry, advancing the Environment version. Adding replicas leaves live claims in place. Check owner, Environment UID, Runtime incarnation, create, suspend and wake on handoff. [Mixed-version checks](../README.md#rollout-with-active-sessions).

Each replica uses half the record
pool limit (at least one worker) and a separate pool of that size plus one for
transaction-scoped advisory locks. The extra slot is for Identity claim sync.
The locks serialize ordinary handoff per name. PostgreSQL releases a lock when
its transaction or connection ends. An external call can still finish afterward.
The controller rechecks the Environment revision after registration inspection.
Credential changes then require the observed registration UID and revision,
or absence for a new record. Upgrade PolicyService before the controller;
older servers ignore the revision preconditions. Roll back in reverse order.

Each Sandbox-owned Kubernetes create first reserves a unique attempt in
`sandbox_child_create`. Recovery checks the live child's Environment UID and attempt.
The reservation prevents finalization until confirmed. A throttle rejection can retry;
an uncertain create reports `ChildCreateUnconfirmed` when no matching object
is found, incrementing `agentplane_sandbox_unconfirmed_create_total`. Independent volumes use
their existing provisioning attempts. Deletes target exact UIDs. Quiescence
requests retain their own persisted attempts and Runtime fences.

For a blocked create, inspect `environment_records.sandbox_child_create` by Environment UID, name, attempt and `started_at`. Match the live object's Environment UID and create-attempt annotation. If the object is absent, investigate the API server outcome. Only remove that exact UID and attempt after stopping writers and proving the POST cannot still land. Preserve uncertain storage for inspection.

Each replica repairs missed events by requeuing all rows at the Identity sync
interval (one minute with claims disabled), plus up to 20% jitter. It also reports
UID-labelled children without parents, without deleting them. On the controller metrics listener:

- Compare `agentplane_sandbox_last_success_timestamp_seconds` with `agentplane_sandbox_ownership{state="local"}`.
  Only successful passes on owned rows count. An idle replica can own no rows.
- Use the maximum across replicas for `agentplane_sandbox_ownership` states `expired` and `unclaimed`
  and for `agentplane_sandbox_oldest_expired_seconds`. These sample the same namespace; a growing
  delay indicates pending takeovers. Check `agentplane_sandbox_ownership_audit_timestamp_seconds` for freshness.
- `agentplane_sandbox_claim_total` counts acquired, renewed, skipped and error outcomes.
  Skips are normal on peers. Inspect errors alongside `agentplane_sandbox_orphan_children`.

## Design notes

- **A deleted Environment's record stays until its teardown ends**, unlike the Policy Controller's: the
  seal, the Pod or VM and the PVCs must be gone first. A deleted row stays until the controller removes it.
- **The controller deletes the PVCs, not garbage collection**, and only once no Pod, VM or VMI of
  the Environment is left, so a PVC never goes while a container can still write to it. It finds them
  by the UID label; no child has an owner reference, so teardown needs no Environment custom resource.
- **The runner seals, the controller asks.** The seal is a unary `EnvironmentRuntime.Quiesce` through the Environments
  proxy. The controller records the last request time for that runner incarnation before calling,
  and makes at most three attempts on transient `Unavailable` replies within one 30-second handshake, opening a new connection through the stable
  Environments Service on each try and fencing every call to that same incarnation Pod UID. A changed
  incarnation or refused caller ends the handshake. A failed or unfinished handshake then waits
  up to one minute before another attempt. Runner stage changes
  enqueue it sooner; `quiesced` completes without another call. The recorded deadline survives
  watch events and controller restarts. A published incarnation is conservatively sealed even after ownership takeover has lost its
  observation history; empty memory cannot establish that it admitted no work. Its unsealed
  published UID stays in status if the Pod disappears, so deletion still recovers retained journals.
- **The idle timer is controller memory, started at its first sight of each `idle-since` value.**
  The runner's clock never counts, so skew cannot suspend early; a restart starts every timer
  over and suspends up to one `idleSuspendAfter` later. `status.idleSuspendAt` reports the next
  attempt as an absolute time; it stays stable during the countdown, advances after a retry, and
  clears when no attempt is scheduled. The controller sends the runner's `idle-since` value as
  `Quiesce(if_idle_since)`: work that arrived after the decision makes the runner refuse with
  `ABORTED` and the timer starts over. Another failure retries at the quiesce deadline.
- **A wake during the idle `Quiesce` is not lost.** The accepted request is recorded by the status
  write that follows, at the wake generation read before the call, so a wake in between fails that
  write on the stale resource version. The next reconcile finds a runner in lameduck with no
  recorded cause; the Environment is to run, so the stop path seals it and replaces the incarnation.
  A restart between the call and the write ends the same way, at the cost of one incarnation.
- **The Environment owner watches Runtime directly.** `WatchState(observe_only=true)` uses the
  Controller's own SVID and grants no Runtime command authority. This
  authenticated request binds the current workload UID for that Runtime process before facts are
  published; reconnects may retry only that UID. `runtime_states.go` keeps snapshots in memory by
  Environment UID and Pod UID, with boot ID and a local stream generation. A replacement fences late
  callbacks. New owners discover current incarnations through the initial cache list and reopen
  watches; they wait for an authenticated snapshot before reporting connectivity or idle
  eligibility. Lost streams retry after one second. A 30-second heartbeat timeout makes idle facts
  ineligible immediately; connectivity keeps a one-minute grace. Reopening a stream restarts its
  full idle timer, including when `idle-since` is unchanged. Quiesce retry deadlines remain durable;
  only fresh observed quiescence or an acknowledged quiesce RPC completes a seal. Every Environments proxy replica independently observes the
  Controller-bound Runtime UID and may call using the current Environment UID,
  workload UID and Runtime boot ID.
- **Gotcha:** a deleted Environment whose runner cannot seal stays in `Quiescing`. To give up on the seal,
  delete its row by hand, then its Pod or VM, PVCs and launch ConfigMap by the UID label: no child has
  an owner, so nothing else deletes them.
- **No Pod waits on its Identity's bindings' readers.** Every reader fails closed, so a grant applied
  after the Pod starts only refuses its first requests, as for a running Pod whose
  Identity's grants change; a gate would make every Environment depend on every reader, optional ones included.
- Unit tests drive `Reconcile` against controller-runtime's fake client. The child-resource
  integration test runs the manager against an `envtest` API server to cover filtered-cache
  collisions, SSA ownership and drift correction. KubeVirt behavior is not simulated: unit
  tests create VMIs and launcher Pods by hand.
- **Gotcha:** the fake client's default managed-fields tracker panics on KubeVirt's `uint64`
  fields, so the tests build it on a plain object tracker.

EnvironmentService handlers, management and views live in [internal/service](internal/service/README.md).

The browser reads runtime process and lifecycle evidence via
`EnvironmentService.GetRuntimeDiagnostics` over Connect. App forwards the request over its
existing gRPC connection with the App service SVID. The Controller needs no HTTP listener.
See the [diagnostic contract](SPEC.md#live-runtime-diagnostics).

## Retiring the experimental backend

Before upgrading, stop submissions for Firecracker templates. Use the previous
controller to retire their Environments, wait for launcher and storage teardown,
then remove the templates. Verify there are no remaining templates with
`backend = 'firecracker'` in `environment_template` before switching controllers.
There is no cold-start conversion of a checkpoint to a Pod or VM. See the
[archived design](../../x/firecracker/README.md) for the storage constraints.
