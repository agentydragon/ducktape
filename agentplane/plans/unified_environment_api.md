# Unified Environment API for callers

**Goal:** let an operator or agent allocate storage, launch compute with explicit
Volume UIDs and run commands through the same service APIs. A builder should be
able to keep a checkout across Pods without hosting a Session. A native agent
needs its original HarnessStore to resume, even if its workspace changes.

## Implementation sequence

### First milestone: run a command from MCP in agentplane-staging

**Next goal (operator, 2026-12-28).** An agent connected through MCP starts a Pod from a
[typed spec](#typed-launch), runs a command in it and removes it, all automatically approved
by policy. Caller A launches as A, so no new Identity or native Session is needed. Code in the
Pod has A's authority. An operator configures the role once.

It replaces the `sandbox/*` Actions ([Action boxes](../action_service/sandbox/README.md)), which the
`claude-ai` caller uses to run commands on the cluster. **Keep those working for `claude-ai` until it
has moved.**

[Splitting up templates](#split-up-templates) comes first and needs none of the steps below. After it,
these arrive in order: launch with scratch storage and run commands with manual approval, then
automatic approval within limits for the caller's own Environments. Every PR must do something usable
once deployed (operator, 2026-12-28).

```text
CreateEnvironment {name: build-1, actingIdentityUid: A, spec: {
  workspace: {scratch: {sizeLimit: 20Gi}},
  kubernetesPod: {resources: {
    requests: {cpu: "1", memory: 4Gi, ephemeralStorage: 24Gi},
    limits: {cpu: "2", memory: 4Gi, ephemeralStorage: 24Gi}}}}} → {uid: E}
```

Field names are illustrative. This adds scratch storage to the Pod spec from the template work.
Image choice and placement come later as new fields.

1. **Choose workspace storage for agents.** Undecided. Proposal: scratch first, then retained Volumes,
   which operators can already attach. The spec's workspace is a choice between them. Omitting it is
   an error.
   - **Scratch:** a disk-backed `emptyDir`. It belongs to one Pod, so attaching it needs no Volume
     permission. Suspending loses the files: consider allowing only deletion, with idle suspend
     and wake refused. Require ephemeral storage requests and limits. Test node accounting for
     logs, writable layers and scratch. Eviction can lag writes.
   - **Retained Volume:** record the creator's Identity UID and let a caller attach and delete
     Volumes it created ([Volume grants](#agent-volume-grants)). This also keeps a checkout
     between Pods. It needs cleanup and a storage cap.
2. **Start without a HarnessStore.** Draft [#28579](https://github.com/agentydragon/ducktape/pull/28579)
   removes the native Session store but still requires a workspace Volume. Verify startup without
   either.
3. **Authorize the caller.** `CreateEnvironment` [accepts only services](../controlplane/environments/internal/service/management.go)
   today. Accept the delegated caller, require its UID to match the acting Identity and check the
   spec against its grant. An Action argument schema cannot check that UID relationship. Cap
   Environments and their lifetime per Identity, because nobody reviews these launches. Scope
   readiness, execution and deletion to the authorized target.
4. **Add process Actions and prove them in staging.** Wrap the [executor's process RPCs](../env/api/executor.proto),
   or something close to them (operator, 2026-12-28), rather than one run-a-command call. Proposed: a
   small unary service on Environments, which already forwards Executor calls and checks the
   [Identity binding](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization)
   on each one. Generate its Actions from annotations.
   - **Operations:** start, read, write, signal and terminate a process. File RPCs can come later.
   - **Session:** Actions cannot hold the `OpenSession` stream. Add a unary way to create an execution
     session. The native backend keeps a [detached session](../env/runtime/execution/SPEC.md#sessions-and-effects)
     for one hour and looks up process calls by session ID, attached or not. Each use must extend that
     hour. Test calls after the stream closes and from another Environments replica.
   - **One call for short commands:** let start wait briefly and return output and the exit code. A
     longer command returns its process ID for later reads. Bound the wait and the output.
   - **Messages:** callers give the Environment, session, command and directory, and get text back.
     Say when output is not valid UTF-8. Return the incarnation at session creation and require it
     afterwards. Leave out attribution and native frames.
   - **Approval:** start and write need the same grant, because input to a shell can run anything.
     Reading one's own process can be automatic from the start. Never retry an uncertain start or write.
   - From MCP, print distinct markers to stdout and stderr and exit 7. Check both and the exit
     code. Read a long command's output in parts, send it input, then interrupt it. Delete the
     Environment and verify that capacity returns, including after a timeout. Inspect Action receipts
     for automatic approval throughout.
   - Give B the same role. B must fail to launch as A, or to execute on or delete A's Pod. If
     Volumes are included, B must fail to attach A's. Reject an over-budget request before
     reserving resources.
5. **Move `claude-ai`, then remove the `sandbox` group.** Cover what it uses today: `create`, `exec`,
   `get`, `list` and `dispose`. Meet the box
   [recovery](task_dag.md#action_build_box_lifecycle--recover-and-clean-up-command-boxes) and
   [storage](task_dag.md#action_build_box_storage--size-storage-for-build-boxes) needs on
   Environments. Watch a `claude-ai` conversation do its work on the new path. Then delete the group,
   its executor and the Action Service's own Pod and `pods/exec` permissions.
6. **Later: launch workers with their own Identity.** `launch_sandbox` was deleted without a
   replacement for this (operator, 2026-12-28). Until then, use manually approved `environments/create`
   with an existing Identity. [`AGENT_IDENTITY_PROVISIONING`](task_dag.md#agent_identity_provisioning--let-agents-request-new-identities-and-permissions) covers the rest.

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
   required slot. Nothing launches that way now. Remove the template claim lifecycle that applies with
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
   separate until the [process Actions](#first-milestone-run-a-command-from-mcp-in-agentplane-staging)
   replace them. Recheck the current grant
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
pod = {resources: {limits: {cpu: "2", memory: 4Gi, ephemeralStorage: 24Gi}, requests: …},
  tmp: {sizeLimit: 20Gi}}
CreateEnvironment {name: build-1, actingIdentityUid: A,
  spec: {workspace: {volumeUid: W}, kubernetesPod: pod}} → {uid: E}
# Wait for readiness, build in W and close the execution stream.
DeleteEnvironment {environmentUid: E} → {}
# Wait for W to detach. W stays charged to P until retirement.
CreateEnvironment {name: build-2, actingIdentityUid: A,
  spec: {workspace: {volumeUid: W}, kubernetesPod: pod}} → {uid: F}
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

**Decided (operator, 2026-12-28).**

- Callers pass a full spec. The service validates it and checks it against what the caller may do.
  A template is a convenience for filling in a spec, never a requirement.
- The spec is Agentplane's own typed message with a flat `oneof`: `kubernetes_pod`, later
  `kubernetes_vm`. The Kubernetes variants expose Kubernetes-shaped details. Another backend, such as
  Docker, would be another variant.
- Agentplane manages the images it ships, such as the Environment Runtime and executor, and keeps
  them current. They are not caller fields. Flux image automation could write their versions to a
  ConfigMap. Today it pins them [inside each template](../../cluster/k8s/agentplane-staging/image-pins/kustomization.yaml).
- A running Environment picks up new images on suspend and resume, as today.
- The workspace and HarnessStore sit beside the backend `oneof`, not inside it: they name Agentplane
  Volumes. The service checks that the chosen backend can attach each Volume's pool and layout.

**Proposed.** Give each field a caller can set an
explicit message field instead of embedding a [Pod or VM spec](../controlplane/environments/templatespec/types.go).

App presets and guide recipes supply editable starting values. Show resolved settings,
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

### Split up templates

An [`EnvironmentTemplate`](../controlplane/environments/templatespec/types.go) mixes the caller's
choices, Agentplane's own Pod setup and a name for both. `CreateEnvironment` requires one, and the
controller [rereads it at each start](../controlplane/environments/SPEC.md). Split it
(operator approved, 2026-12-28):

| Part                                                 | Stored in                      | Used by                        |
| ---------------------------------------------------- | ------------------------------ | ------------------------------ |
| Choices: resources, workspace                        | Each Environment's record      | EnvironmentService, controller |
| Agentplane's setup: images, sidecar, trust, security | Environments deployment config | Controller, at each start      |
| Named launch configurations that fill in the choices | App launch presets             | App                            |

**Named configurations live in the app (operator, 2026-12-28).** Whether agents can also read them is
[undecided](task_dag.md#environment_template_catalogue_design--whether-agents-can-read-named-launch-configurations).
Either way, `CreateEnvironment`, the controller, Session Dispatcher and policy see only the full spec,
never a configuration's name.

This can finish on its own, before any [execution work](#first-milestone-run-a-command-from-mcp-in-agentplane-staging)
(operator, 2026-12-28). It covers only what the app launches today: Pods and VMs with a HarnessStore
and retained workspace. Scratch storage and Pods without a HarnessStore come later.

1. **Accept a typed Pod spec** as an alternative to a template name and store it on the Environment.
   Include Kubernetes-style resource requests and limits, and today's Volume UIDs. The controller builds the Pod from the spec and one
   ConfigMap holding Agentplane's setup. Generate the ConfigMap and the templates from the same code.
   Leave templates and Environments launched from them unchanged.
   - **Images:** the ConfigMap has one key per image. Flux keeps committing tags to
     [`image-pins`](../../cluster/k8s/agentplane-staging/image-pins/kustomization.yaml), and Kustomize
     fills them in there. The controller reads it through the Kubernetes API at each start. Do not mount
     it: Reloader would restart `sessions` on every new image and reset idle timers.
   - **Updates:** a running Environment keeps its images until it stops. Check that a new image arrives
     on suspend and resume. Later, the app could show that a restart would apply newer ones.
   - **BuildBuddy API key:** templates and the setup no longer mount it (operator, 2026-12-28).
     [Agents get it another way](task_dag.md#buildbuddy_key_from_secret--give-agents-the-buildbuddy-key-through-kubernetes).
   - **Check:** launch through the manually approved `environments/create` Action. The Pod must match a
     template launch except for the choices made.
2. **Switch the app's Pod launches.** Presets hold specs and the form sends one. A preset has one
   name, such as `public-coder`, and no separate title (operator, 2026-12-28). Existing Environments
   store that name, so keep the current ones. Replace the
   [runtime catalog](../controlplane/environments/runtimeconfig/catalog.proto)'s lookup by template name.
3. **Add VMs** to the spec, with the VM's setup in a ConfigMap too, and switch their launches.
4. **Convert remaining Environments.** Copy their template's choices into their records.
5. **Delete templates:** the request field, RPCs, table, writer role, Crossplane kind and provider
   controller. Count Environments that still use one first.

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

- **Command filesystem.** The operator wants Agentplane to manage the executor binary and users to
  choose the filesystem their commands see, and leans toward running a mounted Agentplane binary
  in the user's image if that works (2026-12-28). Pods already start the
  [executor from a separate image volume](../../cluster/cdk8s/agentplane/environment_pod.py).
  Trial Debian, Alpine and a minimal image before deciding. Check the shell, non-root home, CA
  certificates and whether the binary needs system libraries. Claude runs its commands in its own
  container, so it also needs its harness mounted there
  ([delivery decision](task_dag.md#runner_harness_delivery_design--choose-how-runners-obtain-harness-binaries)).
  A VM root image needs a kernel and boot setup, so an ordinary container image cannot serve.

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
- **Execution.** When a caller disappears, should its processes keep running until the execution
  session expires? What limits replace the timeout and output bounds of
  [sandbox/exec](../action_service/sandbox/README.md#tool-surface)?
