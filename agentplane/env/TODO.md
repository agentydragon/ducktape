# TODO — Agentplane environment

## Report Environment Runtime quiescence precisely

Expose the [Runtime stages](runtime/internal/lifecycle/contracts.go) in the public
[`QuiesceStage`](../proto/session.proto) so an operator can tell whether shutdown is
waiting for turn interruption, process exit, fencing, journal sealing or History.
Preserve existing wire numbers. Test mixed versions: unknown stages must never
authorize storage release, and only `QUIESCE_STAGE_QUIESCED` means quiescence completed.

“Runner” is anachronistic here. Update comments, diagnostics and API terminology to
name the Environment Runtime where it hosts or stops harnesses, and the Executor
where it runs commands. Migrate public names such as `DELIVERY_STATE_RUNNER_ADMITTED`
compatibly with existing clients and stored receipts.

## Complete Codex execution protocol coverage

The execution backend rejects restricted sandbox policies, managed networking, network-proxy
launch and shell snapshots; it must never silently run those requests unrestricted. Implement and
test the supported Linux policies before enabling them for the Codex harness. Add differential
tests against the pinned Codex exec-server for capability discovery, filesystem and process
operations, error data, reconnect and HTTP edge cases; current tests cover selected flows, not full
protocol parity. Discovery V2 and environment configuration reads are not implemented. Separate
the backend's memory budget from its commands so a tool OOM does not kill the execution owner.

## Decouple the Executor gRPC contract from Codex

Review the [Executor API](runtime/execution/executor.proto) for Codex-specific choices such as
`ExecutionEnvironmentPolicy.ignore_default_excludes`. Define what native callers need to express
without requiring them to know Codex defaults. Evaluate translating Codex WebSocket requests and
notifications to and from the gRPC stream at the compatibility boundary. Check that process output,
exit and reconnect behavior survive translation and reject unsupported policies before launch.
Plan for mixed client and server versions before retiring any protobuf fields.

Test reconnect after output eviction. In a [replay probe](https://app.buildbuddy.io/invocation/001ce4f3-e309-4942-bdc5-a5a4f451408f),
a process exited with code 7 either before or after the first byte of output. A descendant wrote
a second byte after exit. With only the second byte retained, gRPC `ReadProcess` returned identical
responses for both histories at every cursor from 0 through 4. Codex WebSocket replay reported
`process/exited` at sequence 1 or 2, then output at 3 and close at 4.

A [second probe](https://app.buildbuddy.io/invocation/c5f807a2-75ab-43a0-b67a-255ed6d10a74)
exposed the native exit and close sequence numbers as optional `ReadProcess` response fields.
For a known, closed process, all 100 comparisons matched the WebSocket notifications across five
runs, two histories, two retention limits and five cursors. The fields are experimental. A fresh
adapter also needs to discover retained processes on resume. The [shim](runtime/execution/codexshim/shim.go)
calls `Session.ProcessIDs()` directly. The typed API lacks that operation.

## Decide which child environment restrictions belong in native execution

The [native executor](runtime/execution/envpolicy/policy.go) follows
[Codex 0.162.1](https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/protocol/src/shell_environment.rs#L14-L34)
and strips six names even after explicit overrides. The launcher passes configured
`harness_environment` values to the executor. A source audit found no Agentplane launcher
configuration supplying these names. Check deployment-specific inputs before relaxing the policy.

- `CODEX_EXEC_SERVER_NOISE_AUTH_TOKEN` authenticates Noise rendezvous.
- `CODEX_GUARDIAN_DECISIONS_API_KEY` authenticates Guardian scoring requests.
- `NODE_REPL_AUTH_TOKEN` authenticates Node REPL MCP requests. Codex separately
  [allows HTTP header lookup](https://github.com/openai/codex/blob/rust-v0.162.1/codex-rs/exec-server/tests/http_request.rs#L46-L84)
  for this token, as does the [shim](runtime/execution/codexshim/http.go).
- `OPENAI_FEDERATION_RULE_ID`, `OPENAI_IDENTITY_TOKEN_FILE` and optional
  `OPENAI_WORKLOAD_IDENTITY_CONTEXT` configure workload identity. Removing the assertion file
  path from the environment leaves the file's access permissions unchanged.

Decide whether native gRPC needs each restriction independently of Codex compatibility.
Before removing a restriction, test the intended child environment through both gRPC and the
Codex WebSocket shim with inheritance, policy overrides and explicit values.

## Resolve legacy Codex inputs without a client message ID

Some retained Codex inputs predate `clientUserMessageId`. A matching historical text item does
not prove its origin: an earlier identical queued input may drain after the later request was journaled, and
the native thread may have other writers. Define an operator-visible resolution path and any
closed-world proof of exclusive writer, complete history and unambiguous delivery. Preserve the
original evidence and command identity; never resend an uncertain input or clear it by inference.

## Prove VM guest boot and console autologin

The VM system suite boots a test guest using shared Runtime units, not the production NixOS guest.
The production image's checks evaluate its mount table and rendered VM resources but do not boot it
or prove Runtime readiness. Add production-guest coverage that waits for Runtime readiness and
verifies the serial console shows a login prompt when `console_autologin` is disabled and a root
shell when it is enabled.

## Reduce Firecracker checkpoint and restore disk I/O

The production-guest acceptance captured RAM in seconds but spent minutes copying and hashing
the backing disks, including the 8.5 GiB root image. Sparse copies already preserve holes; bulk
content hashes have since been removed from local checkpoints. Restore now copies every backing
disk from the committed generation, without hashing or reusing live contents. The
[storage probe](../debug/2026_11_04_firecracker_storage_probe.md) measured the worker's I/O and
built and booted a variant without the pre-commit bundle, reducing closure bytes by 67.2%, with
reduced tool availability. The separate Bazel-built CI guest now passes RAM-resume acceptance
with a 733 MB root disk; production remains unchanged. Measure remaining populated-disk copy/sync
latency, including the writes from unconditional restore. Establish required tools before selecting a smaller production guest;
consider keeping heavy tools in an immutable disk. In every case,
preserve the paused disk/RAM boundary, durable manifest commit and identity fencing. The
[system-test scenario](../system_tests/scenarios/firecracker.py) exercises the current CI guest.

Measure whether a Firecracker writer using bounded, aligned direct I/O to a fresh memory
file lowers the second checkpoint's cgroup memory peak. The pinned Firecracker API uses
buffered capture. Verify direct I/O support on the staging state filesystem, checkpoint
latency, successful repeated restore and the existing durable generation commit before
reducing the launcher limit.

## Explore keeping control services outside Firecracker guests

Consider keeping the runner/Environment Runtime, Codex exec-server and other control services
outside Firecracker, with the guest limited to workload execution and its filesystem environment.
Map process ownership and choose a minimal guest agent and gRPC/vsock boundary; determine which
parts of Codex exec-server can move given its current ownership of native sessions and processes.
Preserve RAM-resumable guest processes, host/guest state coordination, identity fencing and no
replay, with explicit session parking, reattachment and terminal cleanup.
Probe thaw without reattachment for longer than Codex's 30-second detached-session grace;
define parking and durable terminal release before promising indefinite process retention.

## Simplify Environment Runtime reconciliation and coordination

- Map lifecycle transitions and mutation ownership across Sandbox Controller, Gateway, launcher,
  Runtime and native executor: admission, checkpoint/thaw, connection replacement and terminal
  cleanup. Include `PrepareSuspend`/`ResumeAdmission` generations, lost replies, controller restart,
  concurrent wake and deletion. Then simplify one coordination path under the race tests,
  preserving identity fencing, cleanup ownership and no replay. Use this map to evaluate the
  control-services-outside-Firecracker proposal above.
- Systemd observations are typed; process start, exit and stop still use a revision wakeup and
  process-owned result slots. A start-fact prototype retained the live worker slot and required
  additional reads to reconcile COSI observations with completion and teardown. Revisit when a
  typed fact can replace coordination or serve another consumer. Preserve completion ordering,
  teardown finalizers, fencing and no replay.
- Measure Session reconcile fan-out and contention before optimizing: Environment lifecycle updates map to
  every Session, app-server updates map to every Codex Session, and snapshot publication uses a
  manager-wide mutex. If significant, narrow subscriptions or locking without losing the
  pre-fence settlement status and wakeups needed by the drain barrier.
- Profile aggregate shutdown scans before adding cached inventory or generation-scoped scan state.
  After admissions settle, each non-Running reconciliation lists retained Session IDs, loads missing
  Sessions and sorts the live inventory; a full pass reads each Session's lifecycle status twice and
  inspection once, plus for a sealed shutdown the journal seal twice and the exact durable
  acknowledgement, and each harness process needs its desired state, status and finalizer. No
  profile exists. Measure a real shutdown with many retained Sessions and process attempts; use
  a Go CPU profile to separate inventory listing, sorting and COSI reads, and record resource counts
  and blocker transitions. Preserve the full membership and recovery proof if optimizing.

### Tentative review findings (2026-11-19)

Review candidates; validate each proposed change before burning it down. Estimates of net savings
need prototypes and must include tests, migration and glue. Preserve the [lifecycle barriers](runtime/docs/lifecycle.md),
durable user data and uncertain-effect handling in any accepted change.

- **Session operations:** Consider consuming operation completions and deciding the next action in
  the live Session owner, publishing smaller observations for the environment aggregate. Today
  [snapshots](runtime/session/inputs.go), operation revisions, local slots and
  [lifecycle status](runtime/session/resources.go) coordinate the same work; Codex app-server has a
  related pattern. Keep durable journal authority, admission guards, completion ordering and no replay.
  The setup snapshot no longer duplicates whether the retained script is present. Prototype one
  operation before deciding whether a broader ownership change actually saves code.
- **Bootstrap output:** COSI retains every output chunk and loads it on restart, although no production
  reader of the output bytes was found. `OpenLog` validates the sequence without cloning each payload
  again. Decide whether full retained output is needed before changing the contract. A bounded/indexed
  store preserves output but needs data-preserving migration and rollback; bounded diagnostics would
  discard future output.
  The [storage comparison](runtime/debug/2026_11_04_bootstrap_event_storage_comparison.md) has synthetic
  measurements, not production output distributions. Preserve existing evidence and one-shot outcomes.

Moving native protocol translation out of Runtime is a cross-service tradeoff, not established net
savings; see the existing [native interface proposal](../plans/native_harness_interfaces.md).
Removing Pod or VM supervision likewise drops a deployment mode and requires a separate decision.

## Simplify ownership and process fencing with COSI lifecycle primitives

Runtime holds the COSI backing database's process lock through cleanup. Pod PID1 descendants rely
on the private PID namespace and its outer runtime fence. Execution uses Runtime ownership and the
COSI Execution controller's serial, joined native fence; its independently supervised Pod companion
retains the generation lease and namespace fence.

Use COSI's [exclusive controller outputs, strong inputs and finalizers](https://github.com/cosi-project/runtime/blob/v1.16.2/README.md#controllers)
and teardown phases to express ownership and cleanup barriers where they can replace private
coordination. The [Process controller](runtime/supervision/controller.go) already holds a finalizer
through its native fence; build on that model and consider whether persisted lifecycle resources or
another COSI backend can improve recovery across Runtime death.
COSI controller ownership and finalizers describe reconciliation, but the current engine and its
in-memory state cannot themselves stop a stale external process after the engine dies. Identify
what enforces each external effect and how a successor proves cleanup before accepting work.

Also evaluate replacing the invocation-specific systemd lifetime marker with a simpler
systemd-native or COSI-coordinated fence. Preserve the `ConditionPathExists` guarantee that a
queued launch from a dead invocation cannot execute after its replacement's inventory scan.
Validate crash and restart, overlapping owners, late starts, uncertain fence outcomes and detached
descendants for each affected backend. Remove redundant mechanisms only after their guarantees have
an identified replacement; do not assume the existing set of locks and markers is minimal.

## Reconsider COSI persistence for the Session journal

Keep the SQLite journal as the authority for now, and revisit COSI if a disk-backed implementation
or a different resource model makes it a good fit. The upstream
[`state-sqlite`](https://github.com/cosi-project/state-sqlite) backend reads resources from SQLite
without requiring every resource to remain in COSI's in-memory state; controller caches and large
lists can still retain or load many resources. Compare transaction and replay semantics,
indexed and paged reads, startup and memory use, and write throughput at realistic journal sizes.
Any replacement must retain atomic command admission, dispatch and event/checkpoint updates,
commit-before-publication, ordered replay and reconciliation of uncertain native effects. A COSI
watch is a change notification, not by itself a durable journal. Avoid duplicating journal authority
in COSI merely to expose observations controllers already need.

## Reconsider the Session state model

Runtime owns Session management, retained Session records and History journal delivery.
`SessionRecords` are already protobuf-backed COSI resources, persisted in bbolt and held in COSI's
in-memory state. Session journals remain separate SQLite databases. Evaluate whether a different
disk-backed state implementation improves memory and indexed access at realistic Session counts;
controller caches and list operations may still load additional resources. Define ownership and
transaction boundaries with journals and command outcomes before changing storage, including
recovery of uncertain native effects.

The broader [Session/runtime model decision](../plans/task_dag.md#session_runtime_model_design--sessions-harness-placement-and-execution-attachments)
also covers Sessions independent of environments and harnesses inside them. Use `CreateSession` as a
concrete example: separate reservation, placement, native process startup and observable readiness
or failure without assuming all harnesses support the same placement.

## Use COSI primitives where they fit the lifecycle

COSI runtime is pinned in `third_party/go.mod`; evaluate its APIs against the actual ownership and
teardown contracts rather than treating every controller as a simple resource transform.

- `runtime/internal/cosi.Write` also serves Bootstrap, Session, Codex app-server and Execution status writes,
  where `changed` wakes Runtime or app-server waiters. The Session aggregate's `WriteStatus`
  delegates to `cosi.Write` and queues another reconcile on change because it does
  not watch its own output. A pre-read is not an atomic change detector: a competing writer
  could change the resource between that read and Modify. These controllers declare exclusive
  outputs and serialize the relevant key; no competing production writer was found. Any replacement
  must handle creation and conflict retries and preserve those notifications without a wakeup loop.
  A pre-read that returns early also bypasses COSI output tracking; no environment controller
  currently enables `StartTrackingOutputs`.
- `cosi.Write` uses Go `==`, so its comparable constraint does not give protobuf values structural
  equality. Pointer-backed COSI protobuf specs need their own equality-aware path; no current
  `cosi.Write` caller uses those persisted protobuf specs.
- Keep the retryable _mutations_ and their outer barriers: Session input publication increments
  demand inside `StateModify` while `publishMu` serializes snapshots; Runtime admission accounting
  updates a delta under the admission lock and advances its local count only after successful COSI
  publication. The observed count gates shutdown, and a missing resource fails closed; its updates also
  wake controllers when a Running generation is accepted. A wakeup-only resource would retain the
  synchronous publication and failure path, while COSI-only accounting changes ambiguous-write
  behavior. Retained Session field updates patch an existing record
  with `StateUpdateWithConflicts`. Execution's `inputMu` also orders demand and completion against
  native handle registration; its completion callback has side effects and cannot simply move
  inside a retryable updater. COSI retries update conflicts, but its absent-resource Modify path can
  still return an AlreadyExists error if a concurrent creator wins.
- COSI's generic mappers are not drop-in replacements here. Session operation routing reads the
  operation to ignore its destruction; labels remain present on COSI's destroyed event, so a
  label-only mapper adds a wakeup after consumption. The Process host accepts a namespace at runtime,
  whereas `MapperSameID` derives it from the resource definition, which currently has no default.
- The current lifecycle controllers are not simple `qtransform` candidates. Its transform runs
  inside a retryable `Modify`, potentially before the output is committed or more than once; these
  controllers publish status before effects and notify waiters after writes. Its input finalizer and
  output teardown order also differ from the Process controller's retained `Exited` status and fence
  barrier. Revisit only if a proposed design preserves those contracts; do not move one-shot effects
  into a retryable transform.

## Prove central execution across Pod and VM lifetimes

The central sampler already reaches Runtime's embedded Executor through the Gateway. The Gateway
integration test exercises that route with PID 1 supervision, and the Pod system-test scenario
covers suspend and resume. Extend central execution coverage to the production PID1 Pod and VM
systemd paths, including ownership loss, executor replacement and descendant cleanup; keep the
Sandbox incarnation and uncertain-effect boundaries in those checks.

## Investigate VM executor health loss during tool OOM

The [VM OOM failure record](../system_tests/debug/codex_tool_oom/2026_11_02_vm_executor_replacement_ci.md) shows a tool
OOM followed by an exec-server health deadline, native fencing and executor replacement; the reason
the local WebSocket handshake stalled is not established. On recurrence, capture per-probe timing
and exec-server process and socket evidence before the fence, then distinguish OOM effects from
guest scheduling, systemd contention and other causes. Do not replay uncertain work or change the
health deadline solely from the observed replacement.

## Protect resident harnesses from tool resource exhaustion

Claude's direct Bash children share the harness's Pod container or VM service cgroup. Codex commands
have a separate boundary from the app-server, but share the exec-server's budget and failure domain.
Evaluate a feasible tool-resource boundary for each deployment, then test that a tool OOM leaves the
resident harness and its journal usable. Any executor restart must report lost work and must not replay
uncertain commands. See [current isolation and options](runtime/execution/ISOLATION.md).

## Exercise the shipped harness binaries

The published [`environment-tools` image](images/image.nix) uses nixpkgs Claude and Codex, while
environment e2e tests use separately pinned native binaries. The [image smoke check](images/ducktape_image_smoke.sh)
verifies versions but does not run a turn through the shipped harnesses. Add a deterministic turn
through each image binary at the Runtime boundary, or establish an equivalent release gate that
tests the exact shipped versions.

## Decide whether Agentplane should own a base prompt

Runners preserve the harness's default base prompt and add platform and Session instructions.
Consider an explicit Agentplane base prompt if a production workflow needs one; evaluate it across
the supported harnesses and model routes before replacing their defaults.

## Verify Claude interrupted-turn reconciliation across transcript flush timing

The [native interrupted-turn test](../native/claude/test_turns.py) waits for the interrupt marker to
persist; it does not establish the no-flush case or the Runtime's reconciliation result. Compare
those boundaries against `runtime/internal/harnesses/claude/history.go` and `adapter.go` with real-binary tests;
retain unknown results when the transcript does not prove what survived.

## Reconcile conversations that were compacted

Codex history RPCs report `UNKNOWN` when a compaction item appears in the recovery window;
Claude's transcript reader does the same for `compact_boundary`. The [manual-compaction probe](../native/codex/test_history_projection.py)
shows that retained history items need not remain in the model context. Keep the `UNKNOWN` barrier
until real-binary evidence covers automatic compaction, interruption or process loss during
compaction, compaction outside the observed recovery window, and external rollback.

## Decide whether a journal failure may stop only its Session

A Session journal failure reaches the shared Runtime fail-stop: admission closes and cleanup starts for every
Session. Two failures on 2026-11-15 in Sandbox `codex-cleanup-tls` did this. Both causes are fixed (cleanup no longer
stalls on a failed journal, and a delayed `turn/started` notification no longer re-inserts a known turn boundary),
but the policy is unchanged. Decide whether a Session-local storage failure may leave the other Sessions running.
The answer must cover the shared app-server readers, History supervision and admission and fence ownership.
The lock holder of the first failure (`SQLITE_BUSY`) was never observed. A diagnostic reader holding an open
`SELECT` is the leading candidate; [retained state](runtime/docs/retained_state.md) lists what to capture if it
recurs.

## Define overlapping Codex turn boundaries

A Codex `turn/start` reply can name a new turn while an earlier turn is still active, and the earlier turn's boundary
stays open. `agentplane sessions read-turns` then returns a `DataLoss` error ("retained History contains an
incomplete turn projection"); Session `551f2a33-886b-4fd8-bdf1-9857058435c7` in Sandbox `codex-cleanup-tls` showed
this on 2026-11-15. Define how accepted future work is told apart from the executing turn and when the earlier turn
completes; suppressing duplicate starts alone does not supply the missing completions. Repairing an affected
Session's retained History needs an explicit operator decision: keep it as evidence, or rebuild it from retained
native events once the ordering is defined. Never delete it as a side effect.

## Codex reconcile edge cases

- Tools other than `commandExecution` remain unknown until their API history can be compared with
  actual model continuation in real-binary tests.
- Failed or incomplete command executions remain unknown: their API display output does not establish the
  synthetic interruption output sent to the next model request.
- Reasoning recovery compares visible summaries, not the encrypted reasoning payload.

## Claude reconcile edge cases

- A non-streaming retry (a whole message in one assistant frame) followed by an interrupt has no
  runner-level test. The rule counts a frame holding thinking and text as answered.
- A native line that precedes its turn's `TurnStarted` is outside the turn's journal range and is
  not seen. That matters only for a turn whose first frame is a complete assistant frame.
- The interrupt reconcile reads the turn's native lines a second time. Its cost on a large turn is
  unmeasured.
- A `redacted_thinking` block ahead of an unanswered tool call is dropped from the resumed context.
  That was seen with the real binary but no committed test pins it.
- A tool call interrupted before its result is reported unknown on an ordinary interrupt, because
  Claude does not say whether it keeps it.

## Decide what to do with Claude Code's synthetic messages

After an interrupted or killed turn, Claude Code adds messages the operator never typed to the next
model request: `Continue from where you left off.` and `No response requested.` after a kill,
`[Request interrupted by user]` and `No response requested.` after a graceful interrupt. Whether the
thread view shows them is unchecked, and the project has not decided whether it should: surface them
as lifecycle rows, hide them, or treat them as part of the model's context.
