# Runner delivery boundaries and harness identity

The operator selected Session UUIDs as the public command address on 2026-11-03.
The Dispatcher resolves placement and records the exact Environment UID for native execution.
The [Session address inventory](../plans/session_environment_model.md#session-address-inventory)
tracks remaining caller migrations. The [Runtime lifecycle](#runtime-lifecycle) and
[API transport](#api-transports-and-agent-workflows) decisions are approved. [Native handoff](../controlplane/session_dispatcher/README.md#reattaching-a-native-session)
uses a HarnessStore Volume UID. Private store allocation and recovery of a lost native
creation result remain [open](#coherent-harness-ownership-alternatives).

## Current delivery and inventory facts

- **Dispatcher** serves Sessions at `controlplane:8080`. It owns logical Session reservation, the
  PostgreSQL command queue, guarded wake, and [per-Session delivery leases](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-delivery-lease).
  A durable queue receipt proves Dispatcher acceptance. Hosted commands reach HarnessHost through
  Runtime Gateway; central commands reach the sampler. See the [Dispatcher README](../controlplane/session_dispatcher/README.md).
- **Runtime Gateway** serves HarnessHost and Executor at `runtime-gateway:8082`. An exact Sessions service SVID
  authorizes hosted Session mutations. Each replica watches Runtime assignments and
  forwards with the exact Environment UID, workload Pod UID and Runtime boot ID. The Runtime fences
  admission and journals commands. See the [Gateway contract](../runtime_gateway/SPEC.md).
  Environments still handles lifecycle and diagnostics at `controlplane:8080`.
- **History** receives journals from the Runtime and the sampler. Runtime quiescence waits for
  History's acknowledgement of each sealed cursor. Ordinary command delivery does not require a History read.
  [Reattachment](../controlplane/session_dispatcher/dispatcher/attach.go)
  requires sealed History transfer for legacy records. A scoped store can prove
  closure locally. History checks the new placement at export.
  [Mailbox notices](../controlplane/session_dispatcher/internal/store/mailbox_notice.go)
  track Dispatcher command state separately from History.

Dispatcher Session records own membership and placement, including after Environment deletion.
App metadata owns titles; Dispatcher owns archive state. History summaries supply retained display state and
can lag the live owner. Dispatcher publishes activity from the Runtime and sampler watches, with
unknown states when observations go stale. The UI checks that activity before archive; the Environment
diagnostics describe the current Runtime. See [Session activity](../controlplane/session_dispatcher/dispatcher/SPEC.md#harnesshost-activity-observation)
and the [App contract](../app/README.md).

## Destination checks and authority

[Dispatcher admission](../controlplane/session_dispatcher/dispatcher/SPEC.md#method-scope) checks direct and
delegated callers against the authoritative Session. Runtime mutation uses the Sessions actor and
the stored placement fence under the [proxy contract](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization).
[Wake policy](../controlplane/environments/lifecycle/SPEC.md#authority) separately governs automatic wake and
explicit resume. Notification subscription checks the recorded Session Identity and authorization
for the subscribed source. Incoming inbox messages and Session commands have their own permissions.

Keep wake and execution fenced to the recorded placement. Check the
[delegated caller](../controlplane/session_dispatcher/dispatcher/SPEC.md#caller-proof)
independently of the service actor.

Compare three ways to authorize new send paths.

1. Sender preflight followed by full policy checks at execution boundaries. This gives early
   errors and preserves source-specific knowledge. It duplicates reads and needs the same exact
   target across admission and execution to close races.
2. One admission authority for placement, Session membership and send policy, leaving
   subscription and source authorization with the source service. This needs trustworthy caller
   proof and a consistent decision when an Environment is unavailable.
3. Advisory preflight for user feedback and authoritative checks at admission and execution.
   A successful preflight does not authorize a later command.

The [Session command authority plan](../plans/session_send_authority.md) tracks sender grants,
revocation of queued work, authority after placement changes, and inbox permissions when the
original Environment disappears. Any new placement locator or generation must preserve the
exact execution fence across suspension and same-name replacement. A placement fence does not
grant permission. Resume or retry of an uncertain command uses its original ID and payload under
the [receipt contract](../controlplane/session_dispatcher/dispatcher/SPEC.md#possible-command-forwarding-and-deletion-outcomes).

## Delivery service and persistence alternatives

The operator selected mandatory queue-backed admission and Dispatcher PostgreSQL on 2026-11-02.
The database-free and queue-off alternatives are closed. The open question is whether the
queue-backed API should offer an explicit
[immediate-or-fail send](../plans/task_dag.md#dispatcher_persistence_model_design--decide-on-an-immediate-or-fail-send).

The selected queue persists the Session, exact placement, command ID and payload before queued
acceptance or automatic wake, and survives sender and Dispatcher restart. For an immediate-or-fail
contract, decide the return point, ordering and cancellation, and how a lost response preserves
unknown admission and same-ID reconciliation. Keep Runtime journal acceptance distinct from
harness execution. Loss of Runtime storage ends that Runtime's native state. Retained History
has a separate lifetime.

The [service database inventory](system_overview.md#database-inventory) and
[K3s test-tier proposal](#cnpg-free-k3s-integration-tier) cover independent database dependencies.

## API transports and agent workflows

The browser uses binary Connect for unary calls and server streams. The app calls backend
services over native gRPC. The CLI calls those services directly with generated clients.
No service serves a direct HTTP/JSON API.
See [service boundaries](service_boundaries.md#http-and-grpc-boundaries) for the current contract.

Resume cursors, reconnection and retention remain application responsibilities. Preserve
authorization, error status, wait deadlines and cancellation across transports.

Each service declares [browser access](grpc_services.md#browser-facades) in
its protobuf contract. The app registers the selected methods.
gRPC-Web through Envoy would add a translation hop. Envoy's
`grpc_json_transcoder` would put each service's contract in cluster edge
configuration. A custom gateway SSE marshaler would split stream formats
between agents and browsers.

Agent tooling should support both concise commands and composable JSON for listing Action groups and
Actions, inspecting an Action schema, reading the authenticated caller's own Action status/results,
waiting for completion, and subscribing to or cancelling GitHub PR notifications. The
[`agentplane` CLI](../cli/SPEC.md) uses generated gRPC clients.

## Harness process, store and Session identity

Keep three identities distinct.

- **Process.** [Claude](../env/runtime/internal/harnesses/claude/adapter.go)
  uses a process per root Session. [Codex](../env/runtime/codexappserver/host.go)
  shares one app-server per Runtime (operator, 2026-10-24).
  [`HarnessStarted`](../proto/event.proto) records a reusable PID and resume flag.
  A spawn ID could help diagnostics. Keep process selection internal.
- **Persisted data.** The [Runtime](../env/runtime/docs/session_protocol.md#sessions)
  gives Claude each Session's own `CLAUDE_CONFIG_DIR`. Codex shares
  `<state_dir>/codex`. The operator approved leaving pre-consolidation Codex
  homes behind on 2026-10-24. Those old threads cannot resume from the shared home.
  This exception confers no authority to discard other stores.
- **Conversation.** Preserve the public Session UUID across process and
  [host changes](../plans/session_environment_model.md#native-continuation).
  Scope a Claude session ID or Codex thread ID to its store. Native children
  have separate IDs.

The shared [router](../env/runtime/internal/harnesses/codex/router.go)
assigns replies by request and notifications by thread or subagent root.
Thread creation is serialized so early frames can reach the creator.
Unscoped evidence such as stderr reaches every hosted Session.

The app-server has one cgroup and memory budget, so one crash or OOM ends the active turn of every
hosted Codex Session (`PROCESS_LOST`); each resumes its thread when it next needs a harness. That is
the cost of sharing. Measured with the pinned Codex 0.157.0 against a model endpoint that never
answers (2026-10-24), eight Sessions take 131 MiB idle and 159 MiB with every turn waiting on the
model in one app-server, against 258 and 299 MiB proportional set size (969 and 1101 MiB summed
RSS) in eight.

### Coherent harness-ownership alternatives

[Decision for review](../plans/task_dag.md#harness_identity_design--decide-private-session-to-store-and-native-mapping).
Keep the [Session UUID](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation)
as the command address and retain exact Environment UID and generation fences.
[SessionSpec](../proto/session.proto) selects a native harness or the separate
central sampler placement. Keep allocation internal (operator, 2026-11-02).
No caller selects a process. A default store per harness kind is one option.

- One harness kind and one store per Runner simplify routing but preclude
  mixed Claude and Codex use. Review isolation, resource limits and
  concurrent access for each [pinned harness](#harness-capability-boundary).
- Multiple processes and stores preserve mixed use. A same-kind restriction
  would save little once routing exists. Switching one process among
  per-Session stores keeps the routing cost while coupling availability.

**Store lifetime.** Decide whether the [HarnessStore Volume UID](../controlplane/session_dispatcher/api/session_dispatcher.proto)
and existing continuation suffice or a separate private store ID is needed.
Keep durable IDs unique through retirement, never derived from a path or PID.
Separate process-wide settings, store state and Session options. Preserve
continuations through process loss, suspension and retirement. Define when to
stop accepting new Sessions, and how to resume existing ones. Deleting authored
data requires explicit authorization. Serialize or exclude concurrent writes
until proven safe. A host change requires exclusive access and a fresh authorized
binding. Review [group moves](../plans/session_environment_model.md#moving-a-shared-harnessstore)
separately.

**Opening and retry.** Reserve the client-chosen UUID and private binding
durably before native creation. Preserve the immutable request on retry and
reject conflicting reuse. Queue acceptance and logical opening cannot prove
native creation. Persist the native ID before claiming it.

- [Runtime preparation](../env/runtime/session/native.go) persists the ID
  after the handshake. Claude chooses one before launch and could persist it
  earlier. [Codex](../env/runtime/internal/harnesses/codex/adapter.go) can create
  a thread before the Runtime commits the returned ID.
- After that crash, require durable native evidence or proven native
  idempotency before completing the mapping. If neither suffices, report
  unresolved creation, preserve orphaned data and stop automatic retries.
  Retained History cannot reconstruct a lost native store. After a committed
  mapping, resolve lost replies by the public UUID.
- An offline queue receipt cannot prove membership. A reachable Runtime
  missing the Session returns a terminal missing-target result. Never
  search another store or follow a replacement by name.

**[Child projection](../plans/task_freezer.md#native_subagent_threads--as-linked-agentplane-threads)
remains deferred.** Before exposing one, register the harness-chosen ID with
its store, parent and a stable Runtime-assigned public UUID. Reuse that mapping
on replay. Visibility cannot confer independent control or a parent's grants.
See [child evidence](../env/native/docs/child_sessions.md).

## Runtime lifecycle

**Approved direction (operator, 2026-10-17).** Callers address durable Sessions; the Runtime owns
harness startup, native conversation preparation, reconciliation and process replacement. Process
allocation stays internal. This decision does not select process/store counts, shared-store write
safety or the remaining native-ID creation contract above.

### Admission and execution

Dispatcher durably queues the exact destination, command ID and payload before acknowledging queued
acceptance or requesting authorized Environment wake. The Runtime validates membership and durably admits
input **before** starting or resuming its harness. Admission is not native readiness or confirmation
that the harness consumed the input. An unknown Session is rejected, never implicitly created.

Once admitted, work belongs to the Runtime despite caller disconnect. It ensures setup and native
conversation preparation, reconciles durable evidence, then delivers input. Concurrent inputs share
one necessary startup attempt and preserve Session input order. Startup must not hold the admission
lock across native I/O or prevent controls from being processed. Definitive startup failures become
journaled command failures with their concrete cause. Specify bounded transient retries and how
all affected admitted commands settle; do not leave them pending indefinitely. Ambiguous native
creation or delivery requires reconciliation before retry, not blind recreation or replay of tool
effects. Same command ID/payload returns the original admission; conflicting reuse is rejected.

### Runner protocol and callers

- The Runner API has no `ResumeSession` or `StopRunnerSession` RPC, executable stop command
  variant, or corresponding Dispatcher/client surface; the removed wire field numbers and names are
  reserved. Add no process kill/restart RPC.
- Keep `CreateSession` as an idempotent durable Session reservation with immutable creation
  configuration. Its acknowledgement does not prove a running harness or completed native creation;
  repeated creation confirms the reservation rather than acting as a resume command.
- Keep the `SubmitInput` request and admission response shapes. Return durable admission without
  waiting for startup; later startup/delivery outcomes belong in the journal.
- Keep `InterruptTurn` and its required target `turn_id`. For a new command, atomically check the
  active turn and journal admission; a mismatch returns `FAILED_PRECONDITION` without admission.
  A retry of an already admitted command returns its original admission before checking current turn
  state. Serialize native interrupt dispatch with turn transitions so it cannot affect a successor.
  If the target finishes naturally after admission, record that outcome. Interrupt never starts a
  harness or cancels other queued/admitted inputs. No Session-wide interrupt or pause is introduced.
- Preserve Environment `Quiesce`: refuse new execution, settle work, stop harnesses, seal journals
  and wait for ingress acknowledgement before reporting quiescence. Serialize admission against
  quiescing; a racing send is either owned by the runner or remains queued for retry/wake.
  Let running Session setup scripts finish naturally before teardown
  completes, rather than cancelling them partway through initialization. Orderly runner shutdown
  also waits for them; unexpected process loss is recorded as interrupted and never silently rerun.

Keep the guarded turn interrupt control and distinct Environment suspend/resume controls. Sending to a
dormant Session uses runner-managed readiness; existing Environment wake authorization still applies.
The app calls the [Environment resume API](../controlplane/environments/internal/service/SPEC.md#resume-and-ownership).
The Runtime owns recovery of retained native state.

### Provisional introspection model and Environment page

Expose a coherent runner snapshot of harness processes and Sessions for frontend introspection.
Include per-spawn process identity, PID, harness kind, process state and assigned Session IDs;
per-Session status includes its assigned process (if any), persisted native conversation ID (if
known), preparation/readiness, setup state, active turn and failure evidence. Store identity may
appear as diagnostic information. Commands continue to target public Sessions, never a process ID.

The initial Session states are `DORMANT`, `PREPARING`, `READY` and `FAILED`. `READY` means native
conversation creation/resume and reconciliation have completed and the process can serve that
Session; no turn need have started. `PREPARING` includes process assignment/startup and conversation
preparation. Assignment may therefore precede readiness. A running Codex app server does not make
all conversations in its data directory ready or assigned: retained conversations remain dormant
until the runner prepares them. The default is lazy preparation when input needs it. Process status
uses `assigned_session_ids`, including preparing Sessions, rather than implying that all are ready.

Show process topology, Session mappings and per-Session status on the frontend **Environment page**.
Distinguish live status from unavailable status when suspended or disconnected; reading status must
not wake an Environment. Identify any retained snapshot as stale. Status fields and enum shapes are a
provisional information model and may change; clients must not use them to authorize, route or
coordinate lifecycle operations. The runner remains authoritative at execution boundaries.

### Rollout and rollback

**Lifecycle rollout accepted (2026-10-17 PDT).** Implementation #10950, promotion #10961
and explicit Claude `bypassPermissions` #10965 are deployed. Flux Image Automation owns all service
and runner image pins; the temporary starts/wake hold is released. Deployed acceptance covered
Pod/VM context retention, dormant/ready status, retained staging history and volume identities,
and the two Claude tool cases after the permission change.

**Operator UI acceptance (2026-10-17 PDT):** the operator reports a basic Codex message worked,
then test-drove idle suspension after the five-minute interval and successfully sent a message to
wake the Environment. This is acceptance of the tested staging UI path; it does not establish a
separate VM UI drive.

Keep previous image revisions and a tested persistent-format rollback policy. Before new work is
accepted, revert the coordinated release if necessary. After new writes, reconcile/preserve them;
rollback must not overwrite new authored data or replay command side effects. No live data deletion
or Environment replacement is implicit in this rollout.

## Harness capability boundary

The [test capability index](../env/native/README.md#behavioral-coverage) and its linked modules
record what the pinned binaries do in scripted scenarios. Codex's test demonstrates two root
threads over one app-server. The pinned Claude Code 2.1.252 test shows that a candidate `session_id`
on an inbound `user` frame does not route to a concurrent second root: its lifecycle receipt names
the process's selected root, and it queues while that root is active. Separate Claude processes
with distinct workdirs and config
directories can make concurrent model requests with different model settings; interrupting one
process leaves the other's request usable. Different credentials, sharing one config directory
across processes, and concurrent multi-process crash recovery remain untested. The existing
single-session `--resume` tests cover restart of one root in a new process.

The operator reports a finding from the private Claude remote-control investigation: an
orchestrator daemon polls outbound HTTP for session-start work and launches each Session in its
own Claude process speaking RemoteIO, which the operator describes as essentially the existing
stream-json stdio protocol. This has not been reproduced as a runtime process-count test here.
It gives no process-sharing benefit to adopt that mode solely for multiplexing. Use one Claude
process per root Session as the present allocation baseline and allow Codex to use its
demonstrated shared app-server, both behind the same public Session interface.
Neither process policy belongs in the public address or requires one process per store; another
Claude mode could change the evidence later.

Neither result decides how many processes or stores a Runner should use, whether concurrent Sessions
may safely write one store, or which native children can be controlled. The approved public address
does not settle those internal allocation questions; these tests do not authorize runtime changes.

## Runner delivery acceptance without History

A focused delivery integration target can omit the History Service while retaining PostgreSQL for
the Session Dispatcher queue. The test owns a small real `SessionJournalIngress` endpoint implementing the
runner's journal push and acknowledgement protocol, drives the Session Dispatcher API, and waits
for the runner's journal receipt to arrive at that endpoint. Correlate the delivered command by
Session ID and command ID; verify ingress cursor acknowledgements and that Quiesce reaches
`QUIESCED` only after the exact sealed cursor is acknowledged. This exercises queued delivery,
runner journaling and the ingress flush contract without a History fold or archive read. It is a no-History test tier, not a CNPG-free tier: the Dispatcher still uses its
PostgreSQL queue.

## CNPG-free K3s integration tier

Compare the [K3s fixture](../system_tests/deployment/fixture_database.py), which
runs a PostgreSQL Deployment, with flows that could run without PostgreSQL.
Omit Dispatcher admission. The delivery test above depends on its queue even
without History. Omit GitHub Observer and History where independent flows allow it.

Cover Pod and VM runner paths with test ingress where needed. The K3s VM rendering uses KubeVirt
under emulation and a Bazel-built guest. Select independently usable flows and record their
remaining state owners under the [test-tier gate](../plans/task_dag.md#cnpg_free_k3s_integration_tier--add-a-narrow-database-independent-integration-tier).
