# Unified Environment API for callers

**Design direction, 2026-12-28.** The integration app and agents compose the same
RPCs. An agent can call gRPC directly or use one thin Action per RPC. Actions
owns approval, delegation and the Action result. Give `CreateEnvironment` a
typed compute spec, usable without a template. The app can prefill it from a
preset; an agent can copy a working combination from a guide. Show the resolved
settings, acting Identity and requested grants for approval when needed.
Validate backend support at execution and return the accepted spec in
`GetEnvironment`. Start with documented recipes and actionable errors (e.g.
the VM requires a `BlockFilesystem` workspace but the supplied Volume is a
`DirectoryTree`). No requirements discovery RPC is needed initially.

The backend chooses implementation details such as the storage driver. A writable root
can come with compute. It grants neither root privileges nor a retained workspace:

- A [Pod](../../cluster/cdk8s/agentplane/environment_sandbox.py) loses its container
  layer on container replacement. The isolated executor's home and `/tmp` use
  `emptyDir` mounts that last for the Pod.
- The [VM](../env/images/vm.nix) discards root writes at stop. The
  [workspace and harness home](../controlplane/environments/docs/vm_sandboxes.md#guest-and-storage)
  live on separate retained mounts.

**Service RBAC.** Environments authorizes the effective caller on every RPC.
For a direct agent call, use the authenticated Identity. For an Action, verify the
[delegation](../docs/delegated_authorization.md) for that method and check
the same Identity grants at dispatch. Action approval can permit forwarding
a request. It supplies no Environment permissions. Never fall back to the
Action Service's direct launcher role when a delegated request fails.

The following exchanges sketch the proposed service contract. Single letters
stand for IDs.
Responses show selected fields. The new create and Volume rules extend today's
[Environment rules](../docs/adr_environment_rules.md); see
[current restrictions](#implementation-and-open-questions).

## Caller scenarios

An [execution-only Environment](service_and_storage_boundaries.md#could-an-action-box-be-an-execution-only-environment)
can serve commands without hosting a Session. A native agent also needs retained
harness state. Compare [a build](#agent-building-a-checkout) with
[an app launch](#app-launching-a-native-agent), then see the
[implementation sequence](#implementation-sequence).

### Presets, grants and templates

An **app preset** fills editable fields. A **service grant** limits what the
caller can submit successfully. For example, the Build preset might fill in
2 CPUs and a 20 GiB workspace. The operator can select it and change the CPU
limit to 4. A builder with the exact grant below can launch at 2 CPUs without
selecting any preset, but gets a refusal at 4 even if it sends `preset: Build`.
Agent guides can suggest starting sizes for a workload, such as workspace,
temporary disk and RAM for a local or remote Bazel build. These suggestions
carry the same authority as an editable preset: none. Treat the preset name
as optional provenance. The Volume grant separately
checks the pool, purpose, layout and size when the workspace is created.

Today's [EnvironmentTemplate](../controlplane/environments/templatespec/types.go)
also supplies the actual Pod or VM definition. Keep that construction in the
backend. For example, callers need not specify how to mount credentials or
connect a proxy sidecar. Start with one service implementation per supported
case. If operators need several implementations for the same caller options,
decide whether their differences warrant another typed option. Avoid requiring
callers to name a mutable template to get the requested behavior.

### Which agents can launch a build Pod?

An operator gives builders A and B the same role. Each can launch only as
itself, with one workspace it created in pool P. The operator configures P
to use a disposable StorageClass. Here is the proposed
Crossplane PolicySet:

```yaml
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicySet
metadata: { name: build-pods }
spec:
  forProvider:
    rules:
      - type: environment
        operations: [create]
        launches:
          - boundIdentity: { self: true }
            workspace: required
            harnessStore: absent
            wakeOnSend: false
            compute:
              kubernetesPod:
                containers:
                  - name: executor
                    securityContext: { readOnlyRootFilesystem: true }
                    resources:
                      requests: { cpu: 500m, memory: 1Gi, ephemeral-storage: 4Gi }
                      limits: { cpu: "2", memory: 4Gi, ephemeral-storage: 24Gi }
                    volumeMounts:
                      - { name: tmp, mountPath: /tmp }
                volumes:
                  - name: tmp
                    emptyDir: { sizeLimit: 20Gi }
      - type: volume
        operations: [create]
        volumes:
          - pool: { uid: P }
            purpose: Workspace
            layout: DirectoryTree
            maxCapacityBytes: "21474836480"
      - type: volume
        operations: [read, attach, delete]
        volumes:
          - pool: { uid: P }
            purpose: Workspace
            createdBy: { self: true }
```

A policy writer binds the role once per Identity with
[PolicyService](../policy/api/policy_service.proto). The resulting bindings
pin both the subject and the set by UID. The agents cannot issue these grants.

```text
GrantIdentityPolicyBinding {identityName: builder-a, identityUid: A, policySets: [build-pods], idempotencyKey: builds-a}
→ {binding: {spec: {subject: {identity: {uid: A}}, policySetRefs: [{name: build-pods, uid: R}]}}}
GrantIdentityPolicyBinding {identityName: builder-b, identityUid: B, policySets: [build-pods], idempotencyKey: builds-b}
→ {binding: {spec: {subject: {identity: {uid: B}}, policySetRefs: [{name: build-pods, uid: R}]}}}
```

Environments reads the effective PolicySets through its policy watch. A
missing grant denies the launch. If the reader is unhealthy or hasn't synced,
fail closed. Require **one complete launch entry** to match. Compare typed values after
normalizing quantities (2 CPU equals 2000m). Never combine the requests from one
entry with the limits from another. Missing required options fail validation.
Unlisted optional settings must stay at their defined defaults (no extra inbox
tags, for example). The service constructs the Pod, including its security
context, credentials and mounts. This API accepts no raw Pod patches.
Persist the checked spec so changing an app preset cannot change a retry or wake.

**Agentplane supplies images.** Keep image selection out of grants and
launch requests. Follow the [existing template](../../cluster/cdk8s/agentplane/environment_sandbox.py):
Flux image automation updates deployment pins. Environments picks the
executor image and assembles the proxy sidecar, including its image,
credentials and mounts. Record the resolved digests for each Pod incarnation.
Retry the same incarnation with those digests. **Suspend then resume picks
up new images.** Explicit resume, automatic wake and Pod replacement resolve
the latest pins. Test by updating both pins while a Pod runs: the running
Pod keeps its images, then suspend and resume starts a new Pod with both
new digests and the same retained Volume UIDs.

**Bound scratch space.** Accept a typed subset of the Pod spec: one executor,
its resources, `readOnlyRootFilesystem`, and approved
`emptyDir` mounts. Default to a read-only root. Require an explicit grant for
a writable layer. Environments supplies the retained mounts and sets the rest
of the security context. Reject extra containers and arbitrary volume sources.

Require positive `ephemeral-storage` requests and limits for the executor
and service-added containers, even with a read-only root. The scheduler uses
requests. Disk-backed scratch, writable layers and logs share the Pod budget.
Here /tmp can use up to 20 GiB **within** the executor's 24 GiB contribution
to that budget. A memory-backed `emptyDir` counts against memory instead.

[Kubelet eviction](https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/#setting-requests-and-limits-for-local-ephemeral-storage)
can lag writes. Verify that nodes account for local storage and use filesystem
quotas where writes must fail at a hard boundary. Test that the rendered
Pod rejects root writes, allows writes to /tmp and has the approved limits.

**Allocate retained storage explicitly.** Only `CreateVolume` allocates it.
`CreateEnvironment` accepts existing Volume UIDs. An omitted optional slot stays empty;
a missing required UID fails validation. Neither omission nor a template allocates
storage. Defer a portable scratch Volume with automatic deletion. `DeleteEnvironment`
releases attachments after teardown; it never deletes Volumes. An agent can
[separately delete a disposable workspace](#which-volumes-can-an-agent-delete)
with the appropriate grant.

### Agent building a checkout

Builder A chooses a fresh Volume UUID W. With 20 GiB left in P, the first
call consumes the remaining budget. An exact retry after a lost response
returns W. A new 20 GiB allocation by B now gets `RESOURCE_EXHAUSTED`.

```text
CreateVolume {uid: W, poolUid: P, purpose: Workspace, layout: DirectoryTree, capacityBytes: "21474836480"}
→ {volume: {request: {uid: W}, poolUid: P, createdByIdentityUid: A}}
```

A submits this proposed `CreateEnvironment` request, either directly or
through a thin Action. The caller supplies the desired binding. Authentication
supplies the caller UID used to evaluate `self`.

```yaml
name: build-42
actingIdentityUid: A
workspaceVolumeUid: W
wakeOnSend: false
compute:
  kubernetesPod:
    containers:
      - name: executor
        securityContext: { readOnlyRootFilesystem: true }
        resources:
          requests: { cpu: 500m, memory: 1Gi, ephemeral-storage: 4Gi }
          limits: { cpu: "2", memory: 4Gi, ephemeral-storage: 24Gi }
        volumeMounts:
          - { name: tmp, mountPath: /tmp }
    volumes:
      - name: tmp
        emptyDir: { sizeLimit: 20Gi }
```

Consider three attempts before the successful launch:

| Change to the request                                             | Environments decision                                                                        |
| ----------------------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| A asks for `emptyDir.medium: Memory`, even via an approved Action | `PERMISSION_DENIED`: the grant allows disk only.                                             |
| A sets `actingIdentityUid: B`                                     | `PERMISSION_DENIED`: the proposed binding fails `self`.                                      |
| B asks to run as B with W                                         | B passes the launch rule but lacks `attach` on W. Hide W as `NOT_FOUND` if B cannot read it. |

None reserves W or starts a Pod. Environments also rechecks grants when
admitting a queued launch: if A's binding expired before dispatch, deny it.
For the original request, check that W is compatible and available, reserve
it with the Environment and return the new UID. The caller waits for the
Runtime before opening an [Executor](../env/api/executor.proto) stream:

```text
CreateEnvironment (above)
→ {name: build-42, uid: E}
GetEnvironment {environmentUid: E}
→ {environment: {uid: E, identityUid: A, observedState: {readiness: {state: READINESS_STATE_NOT_READY}}}}
GetEnvironment {environmentUid: E}
→ {environment: {uid: E, identityUid: A, observedState: {readiness: {state: READINESS_STATE_READY}}}}
OpenSession {scope: {destination: {target: {name: build-42, uid: E}}}, requestId: open-1}
→ {executionSessionId: X, incarnationUid: K}
```

Keep that stream open. Below, `scope` repeats the same destination with
`expectedIncarnationUid: K`. Environments checks the current binding to A.
X is an execution handle, not a hosted conversation. After preparing the
checkout in W, run a build:

```text
StartProcess {scope, executionSessionId: X, requestId: start-1, processId: J,
  cwd: "file:///state/workspaces/project", argv: ["./build.sh"],
  environmentPolicy: {inherit: all, ignoreDefaultExcludes: true}}
→ {processId: J, status: {outcome: OUTCOME_COMPLETED}}
ReadProcess {scope, executionSessionId: X, requestId: read-1, processId: J, maxBytes: 65536, waitMs: 1000}
→ {chunks: [{seq: "1", stream: stdout, data: "b2sK"}], nextSeq: "2", exited: false}
ReadProcess {scope, executionSessionId: X, requestId: read-2, processId: J, afterSeq: "1", maxBytes: 65536}
→ {exited: true, exitCode: 0}
```

A successful start acknowledges dispatch. Read the exit code separately.
Never replay a command with an unknown outcome. Keep time and output bounds on
[one-shot commands](../action_service/sandbox/README.md#tool-surface).

For this example a policy writer grants A deletion on E after launch.
Whether to issue that grant automatically is [open](#decisions-still-needed).

```yaml
rules:
  - type: environment
    operations: [delete]
    environments:
      - sandbox: { uid: E }
        boundIdentity: { self: true }
```

Close the execution stream and tear down compute. W stays charged until retirement.

```text
DeleteEnvironment {environmentUid: E} → {}
DeleteVolume {uid: W} → FAILED_PRECONDITION (still attached during teardown)
ListVolumes {} → {volumes: [{request: {uid: W}, poolUid: P}]}  # after detach
DeleteVolume {uid: W} → {}
```

To reuse W instead, skip the delete calls for W and pass its UID to the next
launch, even from another Session of A. A shell that needs only the CLI could
omit both Volumes if the Runtime and its grant allow it;
[volume-free startup remains open](#decisions-still-needed).

### App launching a native agent

Default each required storage slot to **Create new** using the preset's pool,
layout and size. Offer **Use existing** independently for each one. One click
on **Launch** runs this exchange for Identity I. Here the app uses its direct
manager role, with durable pool D and two fresh UIDs.
The operator has chosen a read-only root and memory-backed temporary files.

```text
CreateVolume {uid: V, poolUid: D, purpose: Workspace, layout: DirectoryTree, capacityBytes: "21474836480"}
→ {volume: {request: {uid: V}, poolUid: D}}
CreateVolume {uid: H, poolUid: D, purpose: HarnessStore, layout: DirectoryTree, capacityBytes: "8589934592"}
→ DEADLINE_EXCEEDED
CreateVolume {uid: H, poolUid: D, purpose: HarnessStore, layout: DirectoryTree, capacityBytes: "8589934592"}
→ {volume: {request: {uid: H}, poolUid: D}}
CreateEnvironment {name: review-17, actingIdentityUid: I, workspaceVolumeUid: V, harnessStoreUid: H,
  compute: {kubernetesPod: {
    containers: [{name: executor, securityContext: {readOnlyRootFilesystem: true},
      resources: {requests: {cpu: 500m, memory: 2Gi, ephemeral-storage: 1Gi},
                  limits: {cpu: "2", memory: 8Gi, ephemeral-storage: 4Gi}},
      volumeMounts: [{name: tmp, mountPath: /tmp}]}],
    volumes: [{name: tmp, emptyDir: {medium: Memory, sizeLimit: 1Gi}}]}}}
→ {name: review-17, uid: F}
```

Show any partial allocation if launch fails. **Retry** keeps both UIDs and
the original launch intent. Choosing an existing workspace skips its create
call. The app then calls [Dispatcher](../controlplane/session_dispatcher/api/session_dispatcher.proto)
with its separate Session authority:

```text
CreateSession {sessionId: S, identity: {uid: I}, spec: {cwd: /state/workspaces/project,
  placement: {environmentHosted: {environmentUid: F, harness: HARNESS_CODEX}}}}
→ {session: {sessionId: S, identity: {uid: I}}}
SubmitInput {sessionId: S, commandId: C, text: "Review the checkout."}
→ {dispatch: {sessionId: S, commandId: C, environmentUid: F}}
```

For an Identity caller, [Session creation](../docs/adr_environment_rules.md#decisions)
requires both `bind_session` on F and `session_access.create` on I. The
build role grants neither. Suspend and resume F between uses. Moving the
conversation requires [reattaching with H](session_environment_model.md#two-relationships-one-session);
mounting V alone restores only files. A central Session using F solely for
commands needs no local harness store.

## Which fields belong to a backend?

Keep the rules for who can allocate, attach, run and delete in Environments.
Use typed variants for what only a particular backend can configure or observe.
In the build example, the pool UID is the only part of `CreateVolume` that
selects where to allocate the workspace. Here is the proposed split, using
Docker as a possible second backend.

- **StoragePool.** The UID, capacity budget and deletion policy apply across
  backends. Operator configuration selects one target: for example,
  `kubernetes { storageClass }` or `docker { daemonRef, driver }`.
  Keep that target stable for the pool's lifetime. Editing the budget must never
  redirect a retry or cleanup to another cluster or daemon.
  **TODO: explicit Kubernetes clusters.** Use the single configured client
  for now. Before supporting multiple clusters, migrate pools and compute to
  a shared cluster UID. Store the API endpoint, CA and credential reference
  on that record. Verify the expected `kube-system` namespace UID on connection;
  cloned snapshots can share it, so it cannot authenticate the endpoint.
- **Volume.** Record the UID, creator, pool UID, purpose, layout, requested bytes
  and lifecycle independently of the backing object. Keep the exact backing
  reference separate from the latest observation. For Kubernetes, pin the PVC
  namespace, name and UID. A Docker backend must also distinguish the original
  volume from a replacement under the same name. If it cannot safely identify
  the original, refuse to attach or delete by name alone.
- **Environment.** Keep the acting Identity, Volume UIDs, desired running state
  and runtime readiness common. For managed compute, select a target and a
  typed launch spec. Kubernetes Pod requests and limits belong in the Pod spec;
  a Docker container could specify its own CPU and memory limits. Validate the
  combination of compute and storage before launch. A Kubernetes Pod cannot
  mount a Docker daemon's local volume just because both support `DirectoryTree`.
  Commands still target the Environment UID. A running container alone does
  not establish that its authenticated Runtime is ready to execute commands.

**Pool budgets cover requested capacity.** Agentplane checks the sum of
reservations when admitting an allocation. The storage backend decides whether
and how to limit writes. Agentplane neither measures filesystem usage for this
check nor requires proof of a driver limit, even for unattended allocations.
For example, five active 20 GiB Volumes exhaust a 100 GiB pool whether they
are empty or the driver lets them store more than 100 GiB in total.

**Migration.** Today's [Volume API](../controlplane/environments/api/environment_service.proto)
exposes the StorageClass and PVC fields directly. Replace the class in
`CreateVolume` with a required pool UID. Show the resolved class in the
Kubernetes backing and current pool assignment on the Volume.
Remove the database requirement for a StorageClass before accepting
another backend. Test the common allocation, retry and retirement rules with
a backend fixture that has no PVCs or StorageClasses.

## Implementation and open questions

| Need                 | Today                                                                                                                 | Would become                                                                                                                                                                                                  |
| -------------------- | --------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Run commands         | `sandbox/exec`: one bounded Bash script over `pods/exec`                                                              | Actions over [`Executor`](../env/api/executor.proto): `OpenSession`, `StartProcess`, `ReadProcess`, `WriteProcess`, `SignalProcess`, `TerminateProcess`, `GetFileMetadata`, `OpenFile`/`ReadFile`/`CloseFile` |
| Create               | `sandbox/create`; `orchestration_v1/launch_sandbox` approves, then calls `CreateEnvironment` with Identity and grants | a creation workflow over [EnvironmentService](../controlplane/environments/api/environment_service.proto) `CreateEnvironment`                                                                                 |
| Inspect              | `sandbox/{list,get,get_template}`; `environments/{list,get}`                                                          | `ListEnvironments`, `GetEnvironment`, `ListEnvironmentTemplates`, `GetEnvironmentTemplate`                                                                                                                    |
| Dispose and the rest | `sandbox/dispose`; `environments/resume`                                                                              | `DeleteEnvironment`, plus `Suspend`/`Resume`/`WakeEnvironment` and `SetEnvironmentIdentity` where they apply                                                                                                  |

**Today.** EnvironmentService admits the app as manager by service SVID.
Actions is a [launcher](../action_service/orchestration_v1/README.md#the-contract).
Identity grants cover `read`, `resume` and `bind_session`.
[Volume RPCs](../controlplane/environments/internal/service/SPEC.md#independent-volumes)
are manager-only. `CreateEnvironment` requires a template. Staging allocates a
retained Volume for each omitted template slot. Migrating callers must replace that
implicit allocation with explicit requests.

The operator decided the split on 2026-12-26: "let's split it. we can do it incompatibly ... cause
we wanted the harness stuff to be movable between environments". Each staging template has two
retained volumes ([template schema](../controlplane/environments/templatespec/types.go),
[durable state](../env/runtime/SPEC.md#durable-state-and-recovery)):

- **State volume:** `session-resources.db` (Session admission records, History ingress
  acknowledgements and the Environment seal, under `environments/<environment>/` when scoped);
  `sessions/<session>/journal.sqlite` and `sessions/<session>/claude/` (`CLAUDE_CONFIG_DIR`);
  `codex/` (`CODEX_HOME`); in a VM, the harness `HOME` at `/state/home`. A HarnessStore Volume
  fills this slot and can move to another Environment.
- **Workspace volume:** working files under `/state/workspaces`. The isolated Pod executor
  mounts only this claim ([Pod template](../../cluster/cdk8s/agentplane/environment_sandbox.py)).

Runtime hashes the paths `execution/` and `commands/` under the state directory into systemd
scope names. Neither path holds stored data.

## Implementation sequence

**First milestone:** one builder allocates a workspace, launches an allowed
Pod as itself, runs a build, deletes the Environment and reuses the checkout
on a second Pod. No hosted Session or HarnessStore is needed. Verify that a
second builder with the same role cannot access the first builder's workspace.

**Independent work that can start now:**

- **Runtime without a HarnessStore.** Separate Executor startup from opening
  the native Session database. Start a workspace-only Pod, run a command,
  replace the Pod and read the result from the workspace. Assert that no
  harness PVC was allocated. Refuse native Session placement on this target
  and test that the hosted path still recovers its Session after replacement.
- **Executor authorization.** Start on an existing Environment. Extend the
  [Runtime proxy](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization)
  to admit direct and delegated Identity calls to Executor methods only.
  Check the [live binding](service_and_storage_boundaries.md#who-can-run-commands-in-an-environment) and
  incarnation. Test an allowed command, a queued command after a rebind
  and a stale handle after Runtime replacement.
- **Storage pools.** [Manager and provider implementation](https://github.com/agentydragon/ducktape/pull/28577).
  Configure pools and verify new allocations before retiring any existing
  Volumes. Keep unpooled Volumes usable during the transition.

**After the pool API is available, two changes can proceed independently:**

- **App.** Keep one-click Launch. The [form](../frontend/sandboxes/list.tsx)
  already passes selected UIDs and keeps a manual create UID for retries.
  Today “Template default” sends empty UIDs. Give presets pool, layout and
  size defaults. For each fresh slot, retain the original request and call
  `CreateVolume` before launching. Read the resolved StorageClass from
  the Kubernetes backing. Retry the original pool-only request.
  Simulate a lost Volume reply followed by a failed launch. Retry must yield
  exactly one workspace and one HarnessStore. Also test one reused slot.
- **Agent Volume grants.** Record the effective creator UID. Authorize create
  against the pool, filter inventory and check attach and delete separately.
  Exercise the same grants over gRPC and delegation. Verify that a second
  Session of A can reuse W, while B cannot read, attach or delete it.

**Combine the paths:**

1. Settle the caller-controlled Pod fields and matching rules below. Implement
   the typed launch request and Environments evaluator together. Require
   explicit Volume UIDs for required slots on this path. Run the
   [build exchange](#agent-building-a-checkout) directly, including the
   three refusals. Use an explicit per-Environment delete grant for this test.
2. Add thin Actions over the authorized RPCs. Resolve execution stream
   lifetime and output bounds before replacing `sandbox/exec`. Repeat the
   build through Actions, including a grant expiring before dispatch.
3. Migrate [the old launcher](../action_service/orchestration_v1/launch.go)
   and remaining template callers. Verify no caller relies on omission
   before removing implicit allocation. Require a pool on every new managed
   Volume once callers supply it. Defer compute pools and a Docker backend.

**Stop and delete authority.** For now, if A launches an Environment for B,
only the operator or an approved Action using an Action Service execution
profile may stop or delete it. Require direct service authority for that
operation and the exact Environment UID. Neither A's launch nor B's binding
confers this right. Test both callers directly and through delegated Actions.
An approval for a delegated call never switches it to service authority.
Stopping preserves attachments; deletion releases them after teardown.
Neither deletes the Volumes.

### Decisions still needed

- **Pod options.** Keep
  [one exact combination](#which-agents-can-launch-a-build-pod) per rule
  or also support ranges for CPU, memory and temporary storage?
- **Self-service lifecycle.** For a launch by A as A, should creation issue
  [a delete grant on the exact UID](environment_rules.md#remaining-operations),
  or should a standing rule match both creator and current binding? Decide
  which stop and resume operations to expose on execution-only Environments.
- **Execution through Actions.** An [execution session](../env/runtime/execution/SPEC.md#sessions-and-effects)
  lives on a held `OpenSession` stream. Who keeps it open between unary
  calls and cleans up after the caller disappears? Where should the timeout
  and output bounds of today's `sandbox/exec` live?
- **Zero retained Volumes.** Can a CLI-only Environment also omit its workspace?
  The first milestone requires only that execution can omit the HarnessStore.
- **Sharing.** How should operators grant another Identity access to a Volume?
  What must happen to attachments when the Environment changes Identity?

## How much can agents allocate without approval?

If each allocation needs operator approval, quotas could wait. Before allowing
unattended creation, consider the aggregate: a 20 GiB per-request limit still lets
one agent reserve 200 GiB across ten requests. A per-Identity quota bounds one
agent. A shared pool can bound a group even as workers acquire new Identities.

**Storage pool proposal.** Configure pools through Crossplane. Bind each pool to
one backend instance. For Kubernetes, start with one cluster and one StorageClass
per storage pool. For Docker, a pool could select a daemon and volume driver.
The caller chooses the pool; the pool determines placement and reclaim behavior.
Pools can share physical storage. Environments tracks reservations.

For example, give agents permission to allocate from a `builds` pool with a 100 GiB
ceiling. An operator can choose `builds` or `general` even when creating a workspace
for the same agent.

- `CreateVolume(poolUid, …)` names the pool to charge. Environments checks the
  caller's grant on that pool and reserves the requested capacity atomically with
  accepting the create. Concurrent requests compete for the remaining capacity;
  an exact retry consumes it only once. Apply this to direct RPCs and Actions alike.
- Keep the pool UID on the Volume. Count the requested capacity of all active
  claims, including detached Volumes and pending deletions. Release the charge when
  Environments [retires the Volume](../controlplane/environments/internal/service/SPEC.md#independent-volumes)
  after confirming the claim is gone. Permission to allocate grants no access to
  other Volumes in the pool.
- At Environment creation, check that the compute backend can attach the requested
  Volumes. Even within one cluster, [node affinity](../controlplane/environments/docs/sandbox_storage.md)
  can pin a workspace to a node the compute pool excludes.

**Independent storage rollout.** Start with manager calls on one cluster. Test
two concurrent 20 GiB allocations with only 20 GiB left: exactly one succeeds,
retrying the winner after a lost reply costs nothing extra, and retiring its
claim restores 20 GiB. This needs neither compute pools nor agent permissions.

Switch the app and explicit creates to pool UIDs together. Allocation may be
unavailable until the images reconcile and operators create pools. Verify that
a new pooled workspace survives Pod replacement and that retirement releases
its charge.

Keep existing Volumes unpooled. Migrate template defaults so no new unpooled
Volumes appear. Inventory the remaining active unpooled Volumes and their
attachments. After the operator confirms the data is no longer needed, detach
and retire those Volumes through the normal deletion path. Once no active
Volume lacks a pool, require one on every active row. Keep retired UIDs
reserved even when the original Volume never belonged to a pool.

**Possible later extension: compute pools.** Give each pool one CPU and memory
budget. An idle machine still counts, and a single machine can run multiple builds.
The backend computes each Environment's charge from its resource limits.

For Kubernetes, validate requests and limits in the Pod spec at creation. The
scheduler uses requests. The pool charges limits, including those of sidecars.
For example, four [build containers](../../cluster/cdk8s/agentplane/command_sandbox.py)
with the [build role](#which-agents-can-launch-a-build-pod) request 2 CPU cores and 4 GiB together but charge 8 cores
and 16 GiB before sidecars. Show the caller the full charge.

Suspended Environments count against storage pools only. Keep the compute pool
UID and release the CPU and RAM reservation once compute stops. Both explicit
resume and automatic wake must reserve capacity again. If another Identity
wakes the Environment, does wake authority suffice or must that Identity also
have permission to allocate from the pool?

## Which Volumes can an agent reuse?

Start with a standing `attach` grant for Volumes the caller created. On
`CreateEnvironment`, check each supplied Volume against the effective caller's
Identity UID and the proposed Environment binding. All three UIDs (creator,
caller and acting Identity) must match for self-service. This lets another Session
of the same Identity reuse the checkout. An operator-created checkout or one with
unknown provenance does not match. Check compatibility and exclusive reservation
as usual. Attachment and deletion require separate grants.

## Which Volumes can an agent delete?

Give agents a standing [PolicySet](../docs/adr_environment_rules.md) rule for
disposable build workspaces. Keep durable workspaces and HarnessStores under
operator control. Example proposed syntax:

```yaml
rules:
  - type: volume
    operations: [delete]
    volumes:
      - pool: { uid: <builds-pool-uid> }
        purpose: Workspace
        createdBy: { self: true }
```

Environments records the effective caller's Identity UID at creation, including
through Actions. On `DeleteVolume(W)`, check the current grant against the stored
pool UID, purpose and creator together. Two Sessions acting as the same Identity
can clean up each other's builds. This rule excludes a workspace an operator
created for them. Require an explicit `createdBy: { any: true }` for pool-wide
cleanup. Reject an omitted creator selector. Block deletion while the Volume is
reserved (including during suspension) or held for inspection.

Pool usage measures active claims. Environments does not track physical
reclamation after PVC deletion. With Kubernetes `Retain`, the data can still
occupy disk after the charge ends. For disposable builds, prefer a class with
the `Delete` reclaim policy (e.g. [`piraeus-ssd-local-delete`](../../cluster/cdk8s/piraeus_storage.py)).
Keep execution and deletion records outside the writable workspace.

## Environment lifetime and current Action boxes

**Working preference.** When the last compute and storage resources are gone, avoid
keeping an empty Environment just to hold a name and configuration. Revisit this if
something needs to address the same target across replacement of all those resources.

Today `sandbox/create` starts a plain Pod from an offered template for the requesting Identity.
`sandbox/exec` runs a bounded script through Kubernetes `pods/exec`. Actions checks its box labels
and the caller's Identity UID. A hosted Environment has a separate inventory and creation path.
Its Executor proxy admits configured service peers. The runtime-model plan already proposes shared
provisioning where the contracts match, and the freezer records eventual convergence.
[Action box contract](../action_service/sandbox/README.md) · [Executor proxy authorization](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization) · [Convergence proposal](task_freezer.md#sandbox_box_convergence--sandboxes-and-action-boxes-as-one-object-type)
