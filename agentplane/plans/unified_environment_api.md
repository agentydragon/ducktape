# Unified Environment API for callers

**Goal:** let an operator or agent allocate storage, launch compute with explicit
Volume UIDs and run commands through the same service APIs. A builder should be
able to keep a checkout across Pods without hosting a Session. A native agent
needs its original HarnessStore to resume, even if its workspace changes.

## Implementation sequence

### First milestone: run a command from MCP in agentplane-staging

Keep `orchestration_v1/launch_sandbox` until the following works through the
staging MCP endpoint. It omits Volume UIDs, so it [cannot create new Environments](../controlplane/environments/internal/service/SPEC.md#volume-creation-and-recovery)
while staging sets `independent_volume_defaults`. An operator configures the role once. Caller A starts
an approved Pod as A, runs a command and removes the Environment without
any request waiting for user approval. No new Identity or native Session is
needed. A's code in the Pod has A's authority.

1. **Choose storage for the demo.** Compare these options before committing
   to either. Keep the template, caller and command the same.
   - **Disposable disk:** try an Executor-only template with disk-backed
     `emptyDir`, no PVCs and no Volume RPCs. Verify startup without either
     attachment, including the HarnessStore. Bound Pod count and lifetime,
     set ephemeral storage requests and limits, and test node accounting
     for logs, writable layers and scratch. Eviction can lag writes.
     The caller must tolerate losing files on Pod replacement.
   - **Retained storage:** use `environments/create_volume` twice in a capped,
     approved pool. Pass the workspace and HarnessStore UIDs to
     `environments/create`. Require [Volume grants](#agent-volume-grants)
     for allocation, attachment and cleanup. Reuse UIDs on retry.
2. **Authorize the caller.** Run thin Actions under the delegated caller
   Identity. At creation, Environments must match the acting UID to the
   authenticated caller and enforce the template and resource bounds. An
   Action argument schema alone cannot check that UID relationship. Scope
   readiness, execution, suspension and deletion to the authorized target.
3. **Run a bounded command.** Wait for authenticated readiness. Have the
   Action executor hold [OpenSession](../env/api/executor.proto) for one
   command, pin the incarnation, and bound time and output. Recheck the
   [Identity binding](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization)
   at dispatch. Report an uncertain start without retrying it.
4. **Prove it in staging.** From MCP, print distinct markers to stdout and
   stderr and exit 7. Check both markers and the exit code, then suspend,
   delete and verify capacity returns, including after a timeout. Inspect
   Action receipts for automatic approval throughout. Give B the same role:
   B must fail to launch as A, execute on or delete A's Pod, or attach A's
   Volumes. Reject an over-budget request before reserving resources.

### Finish operator storage rollout

1. **Check the launch form in a browser.** Start from a [staging preset](../../cluster/cdk8s/agentplane/staging.py).
   Launch with fresh Volumes, then reuse an existing workspace. Simulate a
   lost reply and check that the form retries with the original UIDs and
   incurs no second charge. The [service smoke check](../../cluster/providers/agentplane/README.md#staging-rollout-and-operator-smoke-check)
   exercises storage and reattachment but does not cover the form.
2. **Retire unpooled Volumes.** New ones already require a pool. Follow the
   [inventory and retirement procedure](../controlplane/environments/internal/service/SPEC.md#roll-out-storage-pools)
   before requiring pools on historical records that are still active. Preserve
   their retries, reattachment and cleanup until then.
3. **Retire implicit allocation.** Staging already refuses a launch that omits a
   required slot. Move or retire [orchestration launches](../action_service/orchestration_v1/README.md#the-contract),
   then remove the template claim lifecycle that applies with
   `independent_volume_defaults` off. Leave omitted optional slots empty.

### Enable the builder workflow

**Proposed acceptance test.** Give builders A and B the same limited role.
A creates workspace W in a capped pool, launches a Pod as A, runs a build,
deletes the Environment and reuses W on a second Pod from another Session of A.
B cannot discover, attach or delete W. This needs new service grants.

1. **Start without a HarnessStore** ([#28579](https://github.com/agentydragon/ducktape/pull/28579)).
   Start Executor without opening the native Session database. Verify no harness
   PVC, refuse native Session placement, and test hosted Session recovery
   separately. A central Session can use this target solely for commands.
2. **Authorize storage.** Record the effective creator UID and implement
   [separate grants for allocation, read, attachment and deletion](#agent-volume-grants).
   Exercise them directly and via [delegation](../docs/delegated_authorization.md).
3. **Authorize launch.** Extend [Environment rules](../docs/adr_environment_rules.md)
   and `CreateEnvironment` together for [typed Pod requests](#typed-launch).
   Refuse A launching as B, A changing disk scratch to memory without a grant,
   and B launching with W. None may reserve W or start compute.
4. **Run the build.** Enable [Identity Executor](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization).
   Wait for authenticated Runtime readiness, hold the [execution stream](../env/api/executor.proto)
   and pin the incarnation. Check process exit separately from dispatch;
   never replay a command with an unknown outcome. Use an explicit delete
   grant on this Environment UID for the test.
5. **Repeat through Actions.** Keep [Action boxes](../action_service/sandbox/README.md)
   separate until stream lifetime and command limits are settled. Add thin
   Actions for the required Executor methods only. Recheck the current grant
   and binding at dispatch, including expiration or rebind while queued.

## Example exchanges

IDs are abbreviated. Requests and replies show selected fields.

**Proposed: builder A reuses a checkout.** The typed Pod request and the
builder's Volume grants are proposals. Here `pod` names the same spec in
both calls. The 20 GiB disk scratch limit fits inside the executor's 24 GiB
ephemeral storage budget.

```text
CreateVolume {uid: W, poolUid: P, purpose: VOLUME_PURPOSE_WORKSPACE,
  layout: VOLUME_LAYOUT_DIRECTORY_TREE, capacityBytes: "21474836480"} → {volume: {uid: W}}
pod = {containers: [{name: executor, securityContext: {readOnlyRootFilesystem: true},
  resources: {requests: {cpu: 500m, memory: 1Gi, ephemeral-storage: 4Gi},
              limits: {cpu: "2", memory: 4Gi, ephemeral-storage: 24Gi}},
  volumeMounts: [{name: tmp, mountPath: /tmp}]}],
  volumes: [{name: tmp, emptyDir: {sizeLimit: 20Gi}}]}
CreateEnvironment {name: build-1, actingIdentityUid: A, workspaceVolumeUid: W,
  compute: {kubernetesPod: pod}} → {uid: E}
# Wait for readiness, build in W and close the execution stream.
DeleteEnvironment {environmentUid: E} → {}
# Wait for W to detach. W stays charged to P until retirement.
CreateEnvironment {name: build-2, actingIdentityUid: A, workspaceVolumeUid: W,
  compute: {kubernetesPod: pod}} → {uid: F}
```

**Current: operator app launches a native Session.** The staging presets
request a 50 GiB workspace and a 5 GiB HarnessStore in the template’s pool.
For an existing workspace, skip the first call.

```text
CreateVolume {uid: V, poolUid: D, purpose: VOLUME_PURPOSE_WORKSPACE,
  layout: VOLUME_LAYOUT_DIRECTORY_TREE, capacityBytes: "53687091200"} → {volume: {uid: V}}
CreateVolume {uid: H, poolUid: D, purpose: VOLUME_PURPOSE_HARNESS_STORE,
  layout: VOLUME_LAYOUT_DIRECTORY_TREE, capacityBytes: "5368709120"} → {volume: {uid: H}}
CreateEnvironment {name: review-1, template: environment-tools, actingIdentityUid: I,
  workspaceVolumeUid: V, harnessStoreUid: H} → {uid: G}
CreateSession {sessionId: S, identity: {uid: I}, spec: {cwd: /state/workspaces/project,
  placement: {environmentHosted: {environmentUid: G, harness: HARNESS_CODEX}}}} → {session: {sessionId: S}}
```

## Proposed service contracts

### Agent Volume grants

- **Allocate.** Use separate capped pools with disposable storage. Match the
  pool UID, purpose, layout and size before reserving capacity. A 20 GiB
  per-request limit still permits ten requests for 200 GiB; a 100 GiB ceiling
  bounds all builders' reservations together. Keep uncapped operator pools
  out of unattended grants.
- **Read and attach.** Filter inventory and require an explicit attach grant
  for each Volume. For a builder's own workspace, match the stored creator,
  effective caller and proposed acting Identity by UID. Unknown provenance
  and operator-created Volumes fail that test. Check compatibility, including
  [node affinity](../controlplane/environments/docs/environment_storage.md), and
  exclusive reservation before launch.
- **Delete.** Allow cleanup of disposable workspaces only with a current rule
  matching pool, purpose and creator. Require an explicit creator selector:
  `self` lets Sessions of one Identity clean up each other's builds; `any`
  allows pool-wide cleanup. Refuse deletion during reservation, suspension
  or inspection. Keep durable workspaces and HarnessStores under operator
  control. Prefer a [Delete reclaim policy](../../cluster/cdk8s/piraeus_storage.py)
  for disposable builds and keep audit records outside the workspace.

### Typed launch

Let callers specify compute without naming a mutable
[template](../controlplane/environments/templatespec/types.go). App presets
and guide recipes supply editable starting values. Show resolved settings,
acting Identity and requested grants for review. Persist the checked spec
for retries and wake, return it in `GetEnvironment` and explain unsupported
combinations. Start with actionable errors rather than a discovery RPC.

Require one complete grant entry to match the normalized request. For example,
a builder can launch only as itself with one workspace, no HarnessStore,
`wakeOnSend: false` and a specific Pod configuration. Treat 2 CPU and 2000m
as equal. Never mix requests and limits from different entries. Require
defaults for unlisted optional fields. Deny on missing or stale policy.

- Accept one executor, its resources, approved `emptyDir` mounts and a
  read-only root by default. A writable layer needs an explicit grant.
  Reject arbitrary Pod patches, extra containers and volume sources.
- Require positive ephemeral storage requests and limits for every container.
  Disk scratch, logs and writable layers share that budget. Memory-backed
  scratch counts against RAM. Test root and scratch writes and node accounting;
  [eviction](https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/#setting-requests-and-limits-for-local-ephemeral-storage)
  can lag writes. Use quotas where limits must be hard.
- The service supplies security settings, credentials, retained mounts and
  [executor and proxy images](../../cluster/cdk8s/agentplane/environment_pod.py).
  Pin digests for retries of one incarnation. Verify that replacement,
  resume and automatic wake pick up new pins with the same Volume UIDs.

If A launches for B, reserve stop and deletion for the operator or an approved
Action with direct service authority on that exact UID. Neither launching nor
being bound grants those rights. Test both callers directly and via Actions.
Stopping preserves attachments; deletion releases them after teardown.

### Additional backends

Keep authorization, reservations and lifecycle common. Put backend options
and observations in typed variants. Before adding a non-Kubernetes backend,
move the required StorageClass into Kubernetes-specific storage. Test
allocation, retry and retirement without PVCs. A matching layout alone cannot
make a Docker volume mountable by a Pod. Refuse to attach or delete by name
when a backend cannot distinguish a replacement.

Keep a pool's backend target immutable. Before supporting multiple clusters,
share a cluster UID between pools and compute. Store endpoint, CA and credential
reference on that record. Verify the expected `kube-system` namespace UID as
a cross-check; cloned snapshots can share it.

## Decisions still needed

- **Launch and quotas.** Allow ranges for CPU, memory and scratch, or require
  exact combinations? Does each builder need an individual quota? If compute
  pools charge limits including sidecars, release capacity after stop and
  reserve it again on resume or wake. Does a different Identity waking a
  machine need separate pool authority?
- **Lifecycle.** For a self-launch, issue a [delete grant on the exact UID](environment_rules.md#remaining-operations)
  or match creator and current binding? Which stop and resume operations
  should an execution-only target support? Can a CLI-only target omit both
  Volumes? Prefer retiring the Environment when all resources are gone unless
  a caller needs the same address across complete replacement.
- **Sharing.** How can operators grant another Identity access to a Volume?
  What happens to attachments on rebind?
- **Execution.** Who holds the [OpenSession stream](../env/runtime/execution/SPEC.md#sessions-and-effects)
  across unary Actions and closes it when the caller disappears? Where should
  the timeout and output bounds of [sandbox/exec](../action_service/sandbox/README.md#tool-surface)
  live?
