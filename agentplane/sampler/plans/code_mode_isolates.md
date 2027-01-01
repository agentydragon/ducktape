# Keeping Code Mode state across Sampler rollouts

**Implementation plan.** Task DAG node:
[`CODE_MODE_POOL_ACTIVATION`](../../plans/task_dag.md#code_mode_pool_activation--run-code-mode-cells-in-the-owned-postgresql-pool).
Let a Session move between Sampler replicas with its saved values and unread results intact, and give
running JavaScript a bounded chance to finish. When a rollout does interrupt a cell, the next owner must
be able to say what happened.

For example, `exec` yields cell 7. During a drain, the cell stores a build ID, prints its URL and
finishes. After the handoff, `wait(7)` returns the URL and the completion status, and a new cell can
load the ID. Neither needs the old process.

## Operator direction, 2026-12-31 UTC

- "storing data in postgres for store/load and orderly drains for peaceful rolls"
- "how much sandboxing we would do around the node isolates and such"; "to what degree it should or
  shouldn't be separated from sampler"
- "set ram and storage bytes limits for stuff like isolates and stores just to be slightly paranoid"
- "if we were to run a deployment or pod per session, we could avoid even giving the process ability to
  impersonate identities other than the one of the actual identity. It could work together with our
  workload credentials system." / "On the other hand, it might mean some couping of sampler to
  Kubernetes" / "We could also support multiple modes if that is useful" / "It might be good to not bake
  in that decision, configurability is good"
- "Worker process per session at least sounds like a good _option_ that i think we should probably
  implement"
- "Btw having multi replica support would be nice"
- On reaching supervisor replicas: "which operations even need to hit a given replica? The pattern
  we've been following in other services has been pg notify signalling". The operator then approved
  replacing direct dialing with the [PostgreSQL protocol](#protocol-rows-and-notifications) below.
- Which placement to build first, on the decision board: "Pool", the shared pool Deployment.
- Own the host or patch Codex's, on the decision board: "Own".
- On worker units, after comparing them: "let's measure then and see what we get and put it into plan".
  After the measurement, on a decision card: "Process per cell".
- When `store()` writes become durable, on a decision card: "Each store commits at once". Then:
  "store/load should be done by the code mode supervisor".
- At 11:05 UTC: "read and store should be async cause it's db reads/writes". Both JavaScript helpers return
  promises.
- Whether per-Session placement follows the pool, on a decision card: "Keep it as an unscheduled option".
- On keeping results no `wait` collected: "how about a policy like time + max bytes, configurable?"
  Then: "leave a todo to consider having a similar consistent policy with store/load and maybe making
  cleanup of that state come when sessions get let's say closed". On reopening: "we already plan to
  send it a notice about e.g. notification resubs being needed, right? a "store/load was also lost"
  would fit right in".

## Goals

- Saved values and committed output survive any change of Sampler owner.
- Live cells survive a Sampler rollout in placements that run apart from the Sampler.
- Multiple replicas on both sides, with no addressing between them. A Session's cells may run on
  different supervisor replicas, and supervisor replicas scale and drain on their own.
- Placement and worker unit are configuration, behind one protocol.
- Every memory, byte and time limit is a required setting.

## Today

Each Sampler replica starts the pinned upstream `codex-code-mode-host` (Codex 0.171.0) as a stdio child
process ([`codemode/process.go`](../internal/codemode/process.go)) and runs every code-mode Session it
owns in that one process ([SPEC](../SPEC.md#runtime-and-effects)).

| Unit              | What it holds                                                                             | Where                                                                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Cell (one `exec`) | A fresh V8 isolate on its own OS thread                                                   | [`runtime/mod.rs`](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/code-mode-runtime/src/runtime/mod.rs#L128)                |
| Session           | `store`/`load` values, the cell table and the tool catalog revision, in the host's memory | [`session_runtime/mod.rs`](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/code-mode-runtime/src/session_runtime/mod.rs#L40) |
| Sampler replica   | The host process, shared by every Session and Identity the replica owns                   | [`codemode/manager.go`](../internal/codemode/manager.go)                                                                                 |

So the isolate is per cell, not per Session, in Codex and in this proposal alike: each `exec` gets a fresh
isolate, and the [advertised contract](../internal/toolcontract/exec_description.txt) says so. A cell
starts with a copy of its Session's values
([L170](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/code-mode-runtime/src/session_runtime/mod.rs#L170))
and the host merges the cell's writes when it finishes; a cancelled cell's writes are dropped
([`commit_completion`](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/code-mode-runtime/src/session_runtime/mod.rs#L286)).
Codex's `main` branch is unchanged on these points.

This plan covers only the Sampler's host. Wrapped Codex in an Environment runs its own code mode
inside its app-server, for models whose catalog entry sets `tool_mode: code_mode_only`
([protocol roster](../../env/native/docs/protocol_roster.md)). As of Codex 0.162.1 its code-mode
workers are children of the app-server, inside the Environment and charged to the harness budget
([Codex executor](../../env/runtime/execution/docs/codex_executor.md#scope-in-codex-01621)).

Every change of lease owner loses the Session's live cells, handles and saved values; the new owner
settles them as lost (SPEC, the paragraph on the Code Mode host process generation). In the
[staging investigation](../debug/code_mode_host_loss/README.md), owner changes caused all 260 observed
losses and the host never crashed; rollouts caused 66%.

Nothing limits one isolate's memory. Codex clears the requested heap limit
([`service.rs`](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/code-mode-runtime/src/service.rs#L73)),
so the only bound is the Sampler container's 4 GiB, shared with the Go service. Saved values have no byte
limit.

Other facts the design builds on:

- The Sampler records intents, provider recipes and conversation controls as binary protos
  ([`intentrecord`](../internal/intentrecord/)), so a cell's tool intents already have a durable home.
- Any Sampler replica admits a command and sends a payloadless `NOTIFY`; lease owners scan for their own
  work and other replicas claim unowned Sessions ([README](../README.md)). The shared
  [`wakeups`](../../postgres/wakeups/hub.go) Hub and [`lease`](../../postgres/lease/lease.go) package
  carry this pattern across Agentplane.
- Reflected RPC tools call the target service directly as the Session's Identity: the Sampler's service
  SVID plus a [delegation envelope](../../docs/delegated_authorization.md)
  ([`actions/client.go`](../internal/actions/client.go)). A delegating actor "can assert any live
  Identity" on the methods it is trusted for.
- [`internal/acceptance`](../internal/acceptance/) runs the Sampler's production parts in one process with
  the real host, the native executor and PostgreSQL, including host-loss and store tests.
- [Routing by `environment_uid`](../../controlplane/environments/runtimeproxy/SPEC.md#destination-and-deadline) is in place, and
  [unary Executor RPCs](../../plans/task_dag.md#unary_executor_api_design--unary-forms-of-the-streaming-executor-rpcs) are proposed. Processes owned by their
  caller instead of by one execution session could outlive a handoff; today a lost host abandons them.

## Scope of an owned host

Keep the helpers in the [advertised contract](../internal/toolcontract/exec_description.txt): `ALL_TOOLS`,
`tools`, timers, `notify`, `exit`, `yield_control` and text, image, audio and generated-image output.
`store` and `load` keep their names but return promises (decision 4).

The Sampler owns the output cursor and applies each `exec` or `wait`'s observation deadline and output
budget. Cancelling a wait stops observation; terminating a cell requests its cancellation in the cell's
row. This covers Codex's `Wait`, `CancelWait` and `YieldObservation` without separate supervisor methods.

Each cell's calls go to its Session's current Sampler owner. Leave out Codex's filtered tool
subscriptions and routing between subscribers, the stdio transport and its capability negotiation, the
plugin UI runtime and the process-metrics RPC (service metrics cover it). Generic gRPC tools in place of
one tool per Action are a separate question,
[`AGENT_GENERIC_RPC_TOOLS`](../../plans/task_dag.md#agent_generic_rpc_tools--consider-generic-grpc-tools-instead-of-one-tool-per-rpc).

## Terms

- **Supervisor:** the process that claims cells from PostgreSQL, runs them on its workers and writes
  their events.
- **Worker:** the OS process that runs one cell's isolate, apart from its supervisor. A supervisor runs
  one per live cell.
- **Cell:** one `exec`, in a fresh isolate on its own OS thread inside a worker.

## Placement is configuration

Supervisors reach the Sampler only through PostgreSQL, wherever they run, so the
[protocol](#protocol-rows-and-notifications) does not change with placement and the Sampler addresses no
supervisor. Placement is a deployment choice; the shared pool is built first (decision 2). A sidecar is the
same supervisor run in the Sampler Pod, with a drain deadline inside the Sampler's. Per-Session placement
is an unscheduled option. It alone needs a Sampler setting, since something must start that Session's
supervisor.

| Mode        | Supervisor runs                                    | Rolls with         | Worker holds                       | Kubernetes                      |
| ----------- | -------------------------------------------------- | ------------------ | ---------------------------------- | ------------------------------- |
| Sidecar     | Beside each Sampler replica                        | The Sampler Pod    | No credentials                     | Not needed: a local process     |
| Shared pool | Any number of replicas, each serving many Sessions | Its own image only | No credentials                     | Not needed: any set of hosts    |
| Per Session | One per Session, started by its first cell         | Its own image only | Optionally that Session's own SVID | Needed for a Pod; not a process |

Only the shared pool and per-Session modes keep live cells through a Sampler rollout. A sidecar still
keeps saved values and committed output, since those are in PostgreSQL in every mode.

**Per Session.** The worker only ever serves one Identity. In the other modes every worker call goes
back through the Sampler, which holds the delegating authority. A per-Session worker could instead present
its own SVID from a [workload registration](../../docs/workload_authentication.md#workload-registrations)
for the Session's Identity and call services directly, so a compromised worker could not assert another
Identity. The costs:

- **Kubernetes coupling.** If the Sampler created Pods, a Sampler install would need a cluster. Instead,
  the per-Session supervisor could be an Environment from a code-mode template, bound to the Session's
  Identity: Environments already creates Pods or VMs and requests their registrations, and the Sampler
  stays off the Kubernetes API. Without Kubernetes, the mode runs as a local process. (This is the
  draft's suggestion, not a decision.)
- **Database reach.** A supervisor holding the shared supervisor role could claim any Session's cells,
  which undoes the boundary. A per-Session supervisor needs a role or row-level security limited to its
  own Session's rows.
- **Intent recording.** If the worker dispatches tools itself, the Sampler no longer records an intent
  before dispatch. The worker would have to ask the Sampler to record it first, which keeps a round trip
  and the Sampler in the path.
- **A registration holder.** Registrations have three holder kinds today: Environment, Action box and
  standing workload. A bare per-Session process would need a fourth; an Environment would not.

## Isolation around the isolates

Cells run raw JavaScript: no Node, file system or network
([contract](../internal/toolcontract/exec_description.txt)). Codex links V8 with its in-process sandbox
enabled ([test](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/code-mode-runtime/src/runtime/mod.rs#L350)).
The remaining risk is a V8 escape, or a cell exhausting shared memory. Workers never run inside the
supervisor's process, so an escape does not reach its database role.

**Runtime decision (2026-12-31).** Build the worker in Rust with `rusty_v8`, using the same
sandboxed V8 152.2.0 Linux release artifacts as
[Codex 0.171.0](https://github.com/openai/codex/tree/rust-v0.171.0).
Bazel pins the archive and bindings by digest for each supported target. The worker neither fetches
them at runtime nor builds V8 from C++ as part of ordinary remote builds. At startup the worker must
confirm the V8 sandbox is enabled before executing JavaScript. Keep the unprivileged process, seccomp,
V8 memory limits, and Pod memory backstop described below. Building and publishing the worker does
not activate it on staging; activation is a separate configuration change.

The boundary that matters is between Sessions, since they can belong to different Identities. Cells in
one Session deliberately share saved values and reach the same workspace through authorized tools, so
walling them off from each other buys little.

A process per cell is built (decision 1). The protocol would not change with another worker unit:

| Worker unit        | Separates                         | Costs ([measured](#worker-cost-measured-2026-12-31))                                       |
| ------------------ | --------------------------------- | ------------------------------------------------------------------------------------------ |
| Shared worker      | Heaps only, as Codex does         | Every Session on it shares its privileges; a V8 crash takes them all                       |
| Worker per Session | Sessions, so Identities           | About 3 MiB per idle Session until reaped; reaping and claim preference                    |
| Process per cell   | Every cell, even within a Session | About 5 ms more per `exec` and 3 MiB more per live cell than a shared worker; nothing idle |

Each worker receives its inputs over [gRPC on an inherited Unix socketpair](../docs/code_mode_worker_pipe.md).
It receives no
credentials, inherited network descriptors or shared writable files. The supervisor keeps its database
connection outside the worker. An unprivileged pool or sidecar worker uses `no_new_privs` and a
seccomp filter that denies network sockets. Together with a restricted filesystem, this does not
require creating network namespaces or mounting a cgroup hierarchy in the Pod.

In pool and sidecar Pods, each isolate has explicit V8 heap and ArrayBuffer bounds. The Kubernetes
memory limit is an aggregate backstop and does not give each worker a hard RSS limit. A supervisor
run on a host with a delegated cgroup subtree can bound each worker's whole process independently.
Without such delegation it needs an aggregate memory limit as well. Per-Session placement remains
unscheduled. Any supervisor can claim any cell, since no worker outlives its cell.

In each worker:

- Bind callbacks to the Session, cell and cell lease before running JavaScript. A cell can ask for
  `load("build")` but cannot choose which Session answers.
- Keep a termination handle outside the cell's OS thread. On cancellation or the drain deadline, settle
  the cell's pending calls and call V8's `terminate_execution()`. A yield only wakes the observer.
- If a cell does not stop within the cancellation budget, kill the worker and record the cell as
  `INTERRUPTION_REASON_WORKER_LOST`.

## Limits

Every limit is a required setting with a validated range, passed to the component that enforces it
([Agentplane settings](../../AGENTS.md#settings)). No limit has a default.

| Setting owner | Limit                                                            | Enforced by                                                        |
| ------------- | ---------------------------------------------------------------- | ------------------------------------------------------------------ |
| Supervisor    | V8 heap per isolate (ceiling)                                    | V8 heap limit, with a near-limit callback that terminates the cell |
| Supervisor    | External memory per isolate (`ArrayBuffer`s)                     | The isolate's array buffer allocator                               |
| Supervisor    | Memory per worker process, when cgroups are delegated            | Worker cgroup; in ordinary Pods, the aggregate Kubernetes limit    |
| Supervisor    | Live cells per supervisor and per Session                        | Claiming: a full supervisor claims nothing                         |
| Supervisor    | Cell lease duration and renewal interval                         | How long a lost supervisor's cells wait before they are settled    |
| Supervisor    | Output flush interval; bytes per event row                       | The supervisor's event writes                                      |
| Supervisor    | Cancellation budget; drain grace                                 | Worker retirement; drain                                           |
| Sampler       | Heap, unread output bytes and run time per cell, in `CellStart`  | The supervisor; it fails a cell above its own ceilings             |
| Sampler       | Bytes per call result                                            | The Sampler's result writes                                        |
| Sampler       | Bytes per saved value, keys per Session, total bytes per Session | The supervisor's store transaction, from `CellStart`'s limits      |
| Sampler       | Retention time and bytes per Session of results nobody collected | A cleanup of finished cells' rows, oldest first                    |

`RLIMIT_AS` cannot bound a worker: V8's sandbox reserves address space, and the pinned host's virtual size
is about 1.4 TB after one cell, with 21 MiB resident.

Codex has no per-cell run time limit: a background cell runs until cancelled. A limit keeps one cell
from holding worker capacity indefinitely. When a cell's unread output reaches its limit, its output
helpers block until the Sampler reads.

## Session store

Saved values live in the Sampler's PostgreSQL database, keyed by Session and key. Store each value as the
cell's UTF-8 JSON in a `json` column, as [Agentplane payload rules](../../AGENTS.md#postgresql-payloads)
require for opaque JSON from agents. The Sampler and supervisor pass it through unparsed. A missing key
loads as `undefined` and stored JSON `null` as `null`. An idle Session needs nothing resident.

Each `store` commits at once (decision 4). The supervisor running the cell writes the value in its own
transaction, fenced by the cell's lease, and the promise `store` returned settles when it commits.
`load` returns a promise for the committed value. So a write survives any later interruption, other
cells see it as soon as it commits, and concurrent writes to a key apply in database order. A load
followed by a store is not an atomic increment.

The supervisor writes values itself rather than asking the Sampler: a call through the Sampler would
add a notification round trip, and would stall while the Session has no owner. The same transaction
checks the store limits in `CellStart`, so a `store` over a limit rejects its promise.

Models trained on Codex call `store` without `await`. A cell's `Finished` waits for its pending stores to
settle, so such a write still commits. An un-awaited `load` gives the cell a promise instead of the
value, so the [advertised contract](../internal/toolcontract/exec_description.txt) must say to await
both.

## Protocol: rows and notifications

The [Code Mode storage protocol](../docs/code_mode_storage.md) defines the shared tables and
notification channels. The runtime uses them as follows.

- **Start.** The Sampler records the catalog by its content digest if it is new, then inserts the cell row, both
  fenced by its Session lease. A supervisor claims a pending cell with `FOR UPDATE SKIP LOCKED` by taking
  the row's [lease](../../postgres/lease/lease.go), and renews it while the cell runs. Claiming once
  means a retried start never spawns a second isolate.
- **Running.** The supervisor buffers output and writes event rows at most once per flush interval, and
  always before a call, yield or finish. Every write fences on the cell lease. A call is an event row;
  its result row is keyed by that row's `seq`. An unanswered call counts as Session work, so a Session
  with no owner is claimed as if it had a pending command.
- **Finish.** The supervisor writes `Finished` and releases the lease in one transaction.
- **Supervisor lost.** Its cell leases expire. The Session's owner takes each one, which fences out late
  writes, and records `INTERRUPTION_REASON_WORKER_LOST` after the last stored event.

For example, cell 7 of a Session owned by Sampler replica A runs on supervisor S:

1. The cell calls `poll_build`. S writes event 9 carrying the call and notifies the Session.
2. A records the tool intent and calls the tool. In one transaction it writes the result for event 9 and
   notifies the cell; S settles the cell's pending promise.
3. A rolls. Replica B takes the Session lease and reads cell 7's rows from the stored cursor. S and the
   cell notice nothing.

Had A died after recording the intent but before writing the result, B would find event 9 with an intent
and no result. It reconciles the call or writes `outcome_unknown`; it never dispatches the call twice.

The costs:

- Supervisors hold a database role limited to the Code Mode tables. Workers hold none.
- Each call makes a round trip through PostgreSQL instead of a stream message.
- Every notifying transaction takes a server-wide lock through its commit, which keeps the notification
  queue in commit order and serializes those commits
  ([report](https://www.postgresql.org/message-id/175222328116.3157497.2260121997954044239@wrigleys.postgresql.org)).
  Batching output keeps that rate bounded.
- Output volume lands in the database until the Sampler reads it and the cleanup removes it.

This replaces the earlier draft's gRPC stream per cell. That needed replica discovery, reattachment with
replay after a handoff, and a buffer for events while no Sampler was attached. Durable rows make all
three unnecessary.

## What crosses a handoff

- **Before tool dispatch**, record the tool intent ([`intentrecord`](../internal/intentrecord/)) apart
  from saved values. A saved build request proves intent only. If dispatch may have succeeded,
  reconcile by remote ID where possible and report uncertainty otherwise. Never rerun the cell to
  rebuild its state.
- **Output** is in the event rows from the moment the supervisor flushes it. The read cursor advances
  in the transaction that commits the matching tool output to the conversation; History then owns the
  delivered output. A background cell reports completion even with no pending wait.
- **On interruption**, leave committed values in place. Return unread output as partial, name the
  uncertain calls and mark the cell interrupted. An external command may still be running. Saved process
  IDs alone do not restore live process handles; caller-owned processes under the
  [unary Executor proposal](../../plans/task_dag.md#unary_executor_api_design--unary-forms-of-the-streaming-executor-rpcs) could.

## Drain and recovery

When a Sampler replica drains, it releases its Session leases as today. Its Sessions' cells keep
running; the next owner reads their rows from the stored cursors and answers their calls. A Sampler
rollout does not require them to finish.

When a supervisor drains, it stops claiming cells, and its live cells get a bounded grace period. A
sidecar fits inside the Sampler's required `shutdown_drain_timeout` and `shutdown_budget` (staging: 40 s
and 55 s inside a 60 s termination grace). At the deadline the supervisor stops the remaining cells,
writes their `Finished` events and releases their leases.

For example, a cell prints a build ID and then waits on a tool. At the drain deadline the supervisor
stops the isolate and writes the last row:

| `seq` | `CellEvent`                                                                                       |
| ----- | ------------------------------------------------------------------------------------------------- |
| 8     | `output { text: "Build 42 started" }`                                                             |
| 9     | `call { invoke_tool { name: "poll_build" arguments_json: "{}" } }`                                |
| 10    | `finished { status: STATUS_INTERRUPTED interruption_reason: INTERRUPTION_REASON_DRAIN_DEADLINE }` |

The next `wait` returns the unread output marked partial, the drain reason and the outcome of the call in
event 9, unknown if it has no result. Text an earlier wait already returned is not repeated. The cell is
not rerun.

### Draining a shared pool

A draining supervisor claims no new cells, even from Sessions it already serves, but keeps running its
live cells and answering their notifications until they finish or the drain deadline passes.

Cell 7 can finish on a draining supervisor while cell 8 from the same Session starts on a new one. Once
cell 7's `Finished` row commits, the old supervisor may exit even if nobody has called `wait(7)`; the
Sampler answers that wait from the rows. Only live cells hold up a drain, up to its deadline. Supervisors
claim per cell, so load spreads again as cells finish.

## Staging cutover

Add a typed Sampler `code_mode_backend` setting with `codex_stdio` and `postgres_pool` choices.
First deploy an image that supports both backends with staging still selecting `codex_stdio`. That
image must route existing cell handles and recover pending calls using the backend that issued the
handle, independently of which backend the setting selects for new cells. Only then deploy the pool
with tested limits and the supervisor's restricted database role, and switch new `exec` calls to
`postgres_pool` by changing the setting. Revert that setting to roll back; keep the pool and its
database grants until PostgreSQL cells have settled, so their handles and results remain usable.

### Pool activation gates

Keep staging on `codex_stdio` until every item below is checked against the activation candidates.
The activation PR should link the evidence for each check.

- [ ] **Compatible images and database grants.** Pin the Sampler reader and the supervisor with its
      bundled worker on the same Code Mode output protocol. Provision the supervisor login through
      CNPG first. Then roll the Sampler with that role in its settings and verify the restricted
      grants it installs at startup. Deploy the supervisor only after verifying the grants and
      setting the tested cell, output, and drain limits.
- [ ] **Readiness and drain.** The staging **supervisor deployment PR** wires Kubernetes'
      `readinessProbe.grpc` to the numeric port in the supervisor's `health_listen` setting, using the
      default gRPC health service. [The server stays reachable during drain](https://github.com/agentydragon/ducktape/pull/29686)
      and reports `NOT_SERVING`. Do not use that service for liveness. Verify this inequality against
      the rendered staging manifest, with all durations in seconds:
      `terminationGracePeriodSeconds > drain_grace + cancel_budget + worker_reap_timeout`.
      Verify a draining Pod becomes unready without being restarted.
- [ ] **Supervisor container memory.** Size the container's memory limit for the idle supervisor
      plus max live cells per supervisor × (V8 heap limit + external memory limit + unread
      output allowance + measured per-worker overhead). Leave headroom for transient output copies. Use a retaining workload for sizing: [the staging measurements](https://github.com/agentydragon/ducktape/pull/29697)
      found about 255 MiB of worker PSS for 20 cells retaining heap and external memory and about
      81 MiB for 20 timer cells. At the configured concurrency, verify that a cell exceeding its
      V8 limits fails on its own, the other cells keep running, and the container is not OOM-killed.
- [ ] **Landlock on every eligible node class.** Require Linux 6.12 or later and Landlock ABI 6 or
      later inside the actual supervisor container under its staging seccomp policy. Run a real sandboxed
      cell on every eligible class. A worker that refuses to start on an unsupported host verifies
      fail-closed behavior but does not satisfy this gate. Run these tests in a dedicated Kubernetes
      test Pod with the deployment image, user, and seccomp profile, disposable PostgreSQL, and a hard
      Landlock ABI preflight.
- [ ] **Owner handoff and terminal call settlement.** Handoff with an unresolved worker call preserves
      the live cell, its saved values, and the same intent ID. It neither replays the call nor reports a
      lost legacy host. A cancelled cell's active owner can still commit a known tool result. A terminal
      cell's unresolved call from a fenced owner is recorded as unknown without replay. Verify actual
      legacy host loss still receives the legacy notice.
- [ ] **Supervisor loss while waiting.** The serving path must run `RecoverLostCodeModeCells` under
      the current Session owner on an observer timeout or a periodic sweep. A dead supervisor cannot
      write `Finished`; without the sweep a wait can keep reporting `Script running`. Kill a supervisor
      after a worker starts and while the observer is waiting. Verify the sweep records a terminal
      worker-loss event after the lease expires and the observer returns it with any committed partial
      output.
- [ ] **Serving result retention.** The deployed Sampler runs the cleanup of uncollected results
      ([decision 6](#open-decisions)). With the rendered staging settings, verify that an
      uncollected result expires after the configured retention time. Separately, exceed the
      per-Session byte cap and verify eviction starts with the oldest finished cell, without
      evicting another Session's results. For both cases, `wait` on the removed result must
      report that it expired.
- [ ] **Output and rollback.** Check a typed media round trip and verify that committing the tool
      reply advances the cursor and releases unread output credit. Verify existing handles keep routing
      to their original backend when the default changes in either direction. Rehearse reverting to
      `codex_stdio` with a live pool cell, keeping the supervisor and its grants so the handle and
      results stay usable.
- [ ] **Legacy drain and reset notice.** Allow legacy cells the existing Sampler drain opportunity
      before terminating a replica. Announce before switching that legacy in-memory saved values
      cannot move into PostgreSQL and will reset once.

### Remaining work before removing the legacy host

The Sampler starts pool callbacks inside `connectHost`, after establishing the stdio host and its
executor connection. Losing that host also stops pool callbacks. Move callback serving to the
Session owner lifecycle, with its own executor binding, and verify that pool callbacks keep working
through stdio host loss before removing the host.

Keep the pinned Codex host and its image layer through the rollback window. Remove both in the last
PR, after staging has run the pool successfully and no rollback config or running image still needs
the old host.

## Open decisions

Decision 3 waits until per-Session placement is scheduled. Decision 7 is an unscheduled to-do.

1. **Which worker units to build.** **Decided:** a process per cell, with no shared worker mode. Every
   cell already starts from a fresh isolate and PostgreSQL holds all state, so a worker per Session would
   only save about 5 ms per `exec`, at the cost of idle memory, reaping and claim preference. Measure
   the chosen process-per-cell worker with its isolation enabled (check 2).
2. **Which placements to build.** **Decided:** the shared pool first; it alone keeps live cells through
   Sampler rollouts with no new Kubernetes coupling. The sidecar needs no code of its own: it is a pool
   supervisor run in the Sampler Pod. Per-Session placement stays an unscheduled option for the Identity
   boundary.
3. **Who calls services in per-Session placement.** Waits until that placement is scheduled. Through
   the Sampler, as today, or directly with the Session's own SVID. **Recommended:** through the Sampler
   first. Direct calls remove the delegating authority from the code-mode path but need intent recording
   redesigned and a registration holder for the worker.
4. **When writes become visible.** **Decided:** each `store` commits at once, rather than with the cell's
   end as in Codex; see [Session store](#session-store).
5. **Extend Codex's host or own one.** **Decided:** own the supervisor and worker, using Codex's
   runtime as the reference for helper behavior. Upstream keeps values and output in memory, speaks only
   stdio or gRPC, has no store delegation and clears heap limits. Patching it would mean carrying the
   patch across every Codex bump, and its runtime crate's entry points are crate-private, so reusing it
   as a library is a fork in practice.
6. **Uncollected results.** **Decided:** a finished cell's result that no `wait` collected is kept for a
   set time, and each Session's uncollected results are capped in bytes. Over the cap, the result of the
   cell that finished first goes first. Both are required settings. A per-Session cap keeps one Session's
   output from evicting another's. A `wait` on a deleted result reports that it expired, not that the
   cell is unknown.
7. **Saved value retention.** To consider: a policy for saved values consistent with the one for
   results, and deleting a Session's Code Mode state when the Session closes. A closed Session can be
   reopened, so it should be told its saved values are gone, the way it learns of cancelled
   subscriptions:
   [closing](../../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state) appends
   one summary of the cancelled sources to its mailbox. The Sampler owns Code Mode state, so it
   would have to learn of the close and add its own note.

## Acceptance checks and measurements

Build the behavioral acceptance checks on [`internal/acceptance`](../internal/acceptance/), which already kills the host in
`TestCodeModeHostLossSettlesAndResetsJavaScriptState`.

1. Run the build example. Kill the worker, then the Sampler owner, before dispatch, after dispatch, and
   after completion but before collection. Check saved values, unread output and that nothing dispatches
   twice. Repeat with two cells writing the same key, and with an un-awaited `store`.
2. Measure start latency, idle supervisor memory and peak memory for our process-per-cell worker at
   staging's Session and live-cell counts, with the isolation available in the target placement
   enabled. Use the Codex measurements below as a reference and set the limits from our measurements.
3. For each placement, count interruptions per rollout, drain duration and load spread across
   supervisors. Test lease expiry fencing a late supervisor write, and backpressure while no Sampler
   owns the Session.
4. At staging's call and output rates, measure a call's round trip through PostgreSQL and the commit
   latency of notifying transactions on the shared database. Set the flush interval from the results.

### Worker cost, measured 2026-12-31

The pinned `codex-code-mode-host` 0.171.0 (Codex's static musl build) was driven over its stdio protocol
by a script, on a 4-vCPU 2.1 GHz Xeon cloud container with the binary in the page cache. Each cell ran
`text("hi")`. Two runs of each.

| Measure                                                      | Result                                                    |
| ------------------------------------------------------------ | --------------------------------------------------------- |
| Process start to handshake                                   | 2.5–3.2 ms median                                         |
| One cell in a fresh process: start, open the Session, run    | 7.7–9.1 ms median; p90 at most 10.1 ms                    |
| One cell in a warm process, on a fresh isolate               | 3.1–3.4 ms median; p90 at most 4.1 ms                     |
| One process: idle, then after its first cell                 | 8.5 MiB, then 21 MiB resident                             |
| One process holding 20 Sessions, each with one finished cell | 21 MiB                                                    |
| 20 processes, each with one finished cell                    | 3.0 MiB private each; the binary's 18 MiB of pages shared |
| 20 live cells waiting on a timer, in one process             | 38 MiB: about 0.9 MiB per extra live cell                 |
| 20 live cells waiting on a timer, one process each           | 4.1 MiB private each; 99 MiB summed PSS                   |

A process per cell therefore adds about 5 ms per `exec` and about 3 MiB per live cell over a shared
worker. A worker per Session saves those 5 ms on a Session's later cells but holds its 3 MiB while
idle. Not measured: cgroup and sandbox setup per process, a glibc build or V8 startup snapshot, a cold
page cache after a deploy, and staging's nodes.

### Sandboxed worker and supervisor footprint, measured 2026-12-31

The [BuildBuddy-built V8 worker and Go launcher](https://app.buildbuddy.io/invocation/c4c14063-6cd2-4c57-9c20-0961cc799403)
ran in a staging Pod with a two-CPU quota, Linux 6.18.70, Landlock ABI 7, and the container's
`RuntimeDefault` seccomp profile. The worker installed its own lockdown before reporting ready.
Four sets of 50 warm-cache launches ran a single `text(...)` with an in-memory event sink. Start
ends when the worker handshake is ready; completion includes process exit and reap.

| Measure                                   |       Median |          p90 |
| ----------------------------------------- | -----------: | -----------: |
| Fresh worker to handshake                 |   4.6–6.4 ms |  5.3–13.5 ms |
| Fresh worker to completed and reaped cell | 12.0–18.7 ms | 19.1–46.1 ms |

Worker memory was sampled from `/proc/<pid>/smaps_rollup` after each live cell had emitted output and
was waiting on a timer. Each worker had a 16 MiB V8 heap limit and a 1 MiB external-buffer limit. In
the allocation case each cell first retained a two-million-element integer array and a filled 1 MiB
buffer. The idle supervisor was the packaged Go command with an empty queue and two idle connections
to disposable PostgreSQL 18. Its PSS excludes the database.

| Resident memory, accounting for shared pages (PSS) |          Result |
| -------------------------------------------------- | --------------: |
| Idle supervisor                                    |        60.2 MiB |
| One timer cell                                     |   19.0–19.7 MiB |
| Five timer cells                                   |   33.7–34.0 MiB |
| Twenty timer cells                                 |   80.8–81.4 MiB |
| Twenty cells retaining the array and buffer        | 254.5–254.7 MiB |

Twenty cells match the earlier Codex comparison. The timer numbers are a baseline; using memory
limits based on them alone would miss the cost of retained allocations. This run does not establish
the staging live-cell distribution, total Pod memory at saturation, or final production limits.

### PostgreSQL baseline, measured 2026-12-31

The [benchmark](../internal/codestore/database_bench_test.go) ran against a disposable PostgreSQL 18
container on BuildBuddy (six reported CPUs, AMD EPYC). Each case ran 300 operations three times
([logs](https://app.buildbuddy.io/invocation/427d8bb9-5033-4803-8442-2fe275a429b9)). There was
one cell and no concurrent writer. A call used two independent connection pools and waited for
both notifications. The sampler-side answer was a database fixture; there was no tool, intent
reconciliation, or running worker in the measurement.

| Operation                                      |   Median range |      p95 range |
| ---------------------------------------------- | -------------: | -------------: |
| Call through PostgreSQL and both notifications | 10.26–12.00 ms | 11.73–43.01 ms |
| Output commit, one 1 KiB event                 |   4.39–4.68 ms |   5.22–5.48 ms |
| Output commit, four 1 KiB events               |   6.78–7.20 ms |   7.66–8.30 ms |
| Output commit, sixteen 1 KiB events            | 16.69–17.88 ms | 18.73–22.56 ms |

Batching increased output throughput from 0.22–0.23 MB/s to 0.84–0.97 MB/s on this fixture. Use it
as a baseline for experiment 4. The staging-rate run must include other notifying transactions and
real tool and output distributions before choosing the deployed flush interval and batch size.
