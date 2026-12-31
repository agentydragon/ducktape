# Keeping Code Mode state across Sampler rollouts

**Draft proposal; nothing is built.** Decision node:
[`CODE_MODE_HOST_DESIGN`](../../plans/task_dag.md#code_mode_host_design--keep-codexs-code-mode-host-or-own-one).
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

## Goals

- Saved values and committed output survive any change of Sampler owner.
- Live cells survive a Sampler rollout in placements that run apart from the Sampler.
- Multiple replicas on both sides. Any Sampler replica that holds a Session's lease can reach any
  supervisor replica serving that Session's cells. A Session's cells may run on different supervisor
  replicas, and supervisor replicas scale and drain on their own.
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
- Reflected RPC tools call the target service directly as the Session's Identity: the Sampler's service
  SVID plus a [delegation envelope](../../docs/delegated_authorization.md)
  ([`actions/client.go`](../internal/actions/client.go)). A delegating actor "can assert any live
  Identity" on the methods it is trusted for.
- [`internal/acceptance`](../internal/acceptance/) runs the Sampler's production parts in one process with
  the real host, the native executor and PostgreSQL, including host-loss and store tests.
- [Routing by `environment_uid`](../../plans/environment_route.md) is being built, and
  [unary Executor RPCs](../../plans/executor_by_environment.md) are proposed. Processes owned by their
  caller instead of by one execution session could outlive a handoff; today a lost host abandons them.

## Scope of an owned host

Keep the helpers in the [advertised contract](../internal/toolcontract/exec_description.txt): `ALL_TOOLS`,
`tools`, timers, `notify`, `exit`, `yield_control` and text, image, audio and generated-image output.
`store` and `load` keep their names; their semantics are decision 4.

The Sampler owns the output cursor and applies each `exec` or `wait`'s observation deadline and output
budget. Cancelling a wait stops observation; terminating a cell sends `Cancel` to the supervisor. This
covers Codex's `Wait`, `CancelWait` and `YieldObservation` without separate supervisor methods.

Each cell delegates its calls to one Sampler owner. Leave out Codex's filtered tool subscriptions and
routing between subscribers, the stdio transport and its capability negotiation, the plugin UI runtime
and the process-metrics RPC (service metrics cover it). Generic gRPC tools in place of one tool per
Action are a separate question,
[`AGENT_GENERIC_RPC_TOOLS`](../../plans/task_dag.md#agent_generic_rpc_tools--consider-generic-grpc-tools-instead-of-one-tool-per-rpc).

## Terms

- **Supervisor:** the gRPC server the Sampler dials. It places cells and owns their streams.
- **Worker:** the OS process that runs isolates. A supervisor runs one or more.
- **Cell:** one `exec`, in a fresh isolate on its own OS thread inside a worker.

## Placement is configuration

The [protocol](#sampler-to-supervisor-protocol) is the same wherever the supervisor runs. A required
Sampler setting names the placement; the Sampler only picks an endpoint per cell.

| Mode        | Supervisor runs                                    | Rolls with         | Worker holds                       | Kubernetes                      |
| ----------- | -------------------------------------------------- | ------------------ | ---------------------------------- | ------------------------------- |
| Sidecar     | Beside each Sampler replica, as today              | The Sampler Pod    | No credentials                     | Not needed: a local process     |
| Shared pool | Any number of replicas, each serving many Sessions | Its own image only | No credentials                     | Not needed: any set of hosts    |
| Per Session | One per Session, started by its first cell         | Its own image only | Optionally that Session's own SVID | Needed for a Pod; not a process |

Only the shared pool and per-Session modes keep live cells through a Sampler rollout. A sidecar still
keeps saved values and committed output, since those move to PostgreSQL in every mode.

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
- **Intent recording.** If the worker dispatches tools itself, the Sampler no longer records an intent
  before dispatch. The worker would have to ask the Sampler to record it first, which keeps a round trip
  and the Sampler in the path.
- **A registration holder.** Registrations have three holder kinds today: Environment, Action box and
  standing workload. A bare per-Session process would need a fourth; an Environment would not.

## Isolation around the isolates

Cells run raw JavaScript: no Node, file system or network
([contract](../internal/toolcontract/exec_description.txt)). Codex links V8 with its in-process sandbox
enabled ([test](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/code-mode-runtime/src/runtime/mod.rs#L350)).
The remaining risk is a V8 escape, or a cell exhausting shared memory.

The boundary that matters is between Sessions, since they can belong to different Identities. Cells in
one Session deliberately share saved values and reach the same workspace through authorized tools, so
walling them off from each other buys little.

Like placement, the worker unit is a supervisor setting, and the protocol does not change with it:

| Worker unit        | Separates                         | Costs                                                                    |
| ------------------ | --------------------------------- | ------------------------------------------------------------------------ |
| Shared worker      | Heaps only, as Codex does         | Every Session on it shares its privileges; a V8 crash takes them all     |
| Worker per Session | Sessions, so Identities           | A process start on a Session's first cell; idle memory per live Session  |
| Process per cell   | Every cell, even within a Session | A process start on every `exec`; separates cells that already share data |

A worker per Session runs with no network and no credentials, under its own memory limit. A process per
cell additionally gets only its inputs and a private channel to the supervisor: no sibling processes, no
shared writable files, with the Sampler's socket kept outside.

In any worker:

- Bind callbacks to the Session, cell and generation before running JavaScript. A cell can ask for
  `load("build")` but cannot choose which Session answers.
- Keep a termination handle outside the cell's OS thread. On cancellation or the drain deadline, settle
  the cell's pending calls and call V8's `terminate_execution()`. A yield only wakes the observer.
- If a cell does not stop within the cancellation budget, retire the worker. The Sampler reconciles every
  unfinished cell on it from its last durable events.

## Limits

Every limit is a required setting with a validated range, passed to the component that enforces it
([Agentplane settings](../../AGENTS.md#settings)). No limit has a default.

| Setting owner | Limit                                                            | Enforced by                                                        |
| ------------- | ---------------------------------------------------------------- | ------------------------------------------------------------------ |
| Supervisor    | V8 heap per isolate (ceiling)                                    | V8 heap limit, with a near-limit callback that terminates the cell |
| Supervisor    | External memory per isolate (`ArrayBuffer`s)                     | The isolate's array buffer allocator                               |
| Supervisor    | Memory per worker process                                        | cgroup or `RLIMIT_AS`; the Pod limit in Kubernetes modes           |
| Supervisor    | Live cells per worker and per Session                            | Admission of `Start`                                               |
| Supervisor    | Events buffered per cell while no Sampler is attached            | Backpressure on the cell                                           |
| Supervisor    | Bytes per frame and per `Reply`                                  | The gRPC server                                                    |
| Supervisor    | Cancellation budget; drain grace                                 | Worker retirement; drain                                           |
| Sampler       | Heap, output bytes and run time per cell, sent in `Start`        | Supervisor; it rejects a `Start` above its own ceilings            |
| Sampler       | Bytes per saved value, keys per Session, total bytes per Session | The store write, in the transaction that commits it                |
| Sampler       | Unread output bytes per cell                                     | Output checkpoints                                                 |
| Sampler       | Retention of results nobody collected                            | A cleanup of committed results                                     |

Codex has no per-cell run time limit: a background cell runs until cancelled. A limit keeps one cell
from holding worker capacity indefinitely.

## Session store

Saved values live in the Sampler's PostgreSQL database, keyed by Session and key, written only by the
lease owner and fenced by lease generation. Store each value as the cell's UTF-8 JSON in a `json`
column, as [Agentplane payload rules](../../AGENTS.md#postgresql-payloads) require for opaque JSON from
agents. The Sampler returns it without parsing it. A missing key loads as `undefined` and stored JSON
`null` as `null`. An idle Session needs nothing resident.

How cells see each other's writes is decision 4. Under either option, a write takes effect only once
it commits, interruption after commit cannot undo it, and concurrent writes to a key apply in database
order. A load followed by a store is not an atomic increment.

## Sampler to supervisor protocol

The Sampler opens one bidirectional [`Run`](../../code_mode/supervisor.proto) stream per cell over mutual
TLS. It records the placement before sending `Start`. The supervisor deduplicates starts by Session, cell
and supervisor incarnation, rejects conflicting starts and keeps a tombstone for retired IDs through the
retry window. A catalog cache miss rejects the start before execution, so the Sampler can resend the full
catalog. A disconnected stream leaves JavaScript running; only an explicit `Cancel` stops it.
Model-facing `wait` stays in the Sampler.

After a handoff, `Attach` must find the original cell. The supervisor checks the new owner's lease
generation before replacing the old stream, and rejects a stale owner or a different supervisor
incarnation. It replays events after the Sampler's committed cursor, bounds what it buffers while
detached, and releases the cell once the Sampler acknowledges `Finished`.

An `Ack` advances the durable cursor. A [`Reply`](../../code_mode/calls.proto) settles one JavaScript
request. For example, with per-call writes (decision 4, option B):

1. Event 12 carries call 3, `store("build", 42)`. The Sampler commits the value, the result for call 3 and
   cursor 12 together, then dies before replying.
2. The new owner sends `Attach(committed_through=12)`. The supervisor answers
   `Attached(pending_call_ids=[3])`. Event 12 needs no replay.
3. The Sampler returns the recorded `Committed` reply for call 3. Writing again could overwrite a newer
   value from another cell.

### Routing to a supervisor replica

**Proposal; the operator has not decided it.** The Sampler dials the exact replica that holds a cell,
and its database records which one that is. Nothing load-balances a cell's stream.

1. **Discovery.** A required setting names the supervisor replicas: a DNS name, such as a headless
   Service's on Kubernetes, which returns every Pod address without the Kubernetes API, or a static
   address list. Each Sampler replica keeps a status watch open to every supervisor replica, reporting
   its incarnation, free capacity and whether it is draining, as the
   [Runtime Gateway](../../runtime_gateway/SPEC.md) keeps a stream per assigned Runtime.
2. **Placement.** For a new cell, the Sampler picks a ready replica with room and records the cell's
   replica address and incarnation before sending `Start`. The supervisor's admission is the final word
   on capacity; on refusal the Sampler picks another replica.
3. **Handoff.** The next lease owner reads those rows, dials each recorded replica and sends `Attach`. A
   Pod restarted on the same address has a new incarnation and rejects it, and the Sampler settles the
   cell as `INTERRUPTION_REASON_WORKER_LOST`.
4. **Worker per Session.** A Session's cells go to the replica hosting its live worker. Once that
   replica drains, the next cell starts a new worker on another replica; saved values are in
   PostgreSQL, so nothing moves.

Rejected here: a load-balanced address that forwards between supervisor replicas (an extra hop, and the
stream dies when the forwarding replica rolls); hashing Sessions onto replicas (breaks per-cell
placement and draining); supervisors dialing in to the Sampler, the shape Agentplane removed for
Runtimes.

## What crosses a handoff

- **Before tool dispatch**, record the tool intent ([`intentrecord`](../internal/intentrecord/)) apart
  from saved values. A saved build request proves intent only. If dispatch may have succeeded,
  reconcile by remote ID where possible and report uncertainty otherwise. Never rerun the cell to
  rebuild its state.
- **At yield or completion**, commit bounded unread output and cell status together before showing the
  result. A background cell reports completion even with no pending wait. The model's cell ID stays the
  same across supervisors. The read cursor advances when the matching tool output commits to the
  conversation; History then owns the delivered output.
- **On interruption**, leave committed values in place. Return checkpointed unread output as partial,
  name the uncertain calls and mark the cell interrupted. An external command may still be running.
  Saved process IDs alone do not restore live process handles; caller-owned processes under the
  [unary Executor proposal](../../plans/executor_by_environment.md) could.

## Drain and recovery

When only the Sampler drains, it commits pending events and releases ownership. The new owner reattaches
to live cells, including background cells whose turn has ended. A Sampler rollout does not require them
to finish.

When a supervisor drains, its cells get a bounded grace period. A sidecar fits inside the Sampler's
required `shutdown_drain_timeout` and `shutdown_budget` (staging: 40 s and 55 s inside a 60 s
termination grace) and stays up through the Sampler's cleanup. At the deadline the supervisor cancels the
remaining cells and reports them interrupted, keeping time to deliver the final event.

For example, a cell prints a build ID and then waits on a tool. At the drain deadline the supervisor
stops the isolate and ends the cell's stream:

```textproto
event { seq: 8 output { media_type: "text/plain" data: "Build 42 started" } }
event { seq: 9 call { call_id: 3 invoke_tool { name: "poll_build" arguments_json: "{}" } } }
event {
  seq: 10
  finished {
    status: STATUS_INTERRUPTED
    interruption_reason: INTERRUPTION_REASON_DRAIN_DEADLINE
  }
}
```

The Sampler commits event 10 before acknowledging it. The next `wait` returns the unread output marked
partial, the drain reason and any unresolved tool outcomes. Text an earlier wait already returned is not
repeated. The cell is not rerun.

A disconnect alone triggers reattachment. If a supervisor disappears before delivering `Finished` and its
worker is confirmed lost, the Sampler records `INTERRUPTION_REASON_WORKER_LOST` from the last durable
evidence and fences late writes from the lost generation. A broken stream does not imply a drain
deadline.

### Draining a shared pool

For each new cell, the Sampler picks a ready supervisor with capacity. A draining supervisor accepts no
new cells, even from Sessions it already serves, but keeps serving waits, cancellation and tool calls for
its live cells, [routed](#routing-to-a-supervisor-replica) by Session, cell and supervisor incarnation until their
results commit.

Cell 7 can finish on a draining supervisor while cell 8 from the same Session starts on a new one. Once
cell 7's result commits, the old supervisor may exit even if nobody has called `wait(7)`; the Sampler
answers that wait from storage. Only live cells and uncommitted results hold up a drain, up to its
deadline. Choosing a supervisor per cell, not per connection, spreads load again as cells finish.

## Open decisions

Each has a recommendation; none is decided.

1. **Which worker units to build.** The operator expects to implement a worker per Session
   ("probably"). Still open: whether the shared worker stays a supported mode (it is the cheapest, and
   the sidecar could keep using it), and whether a process per cell is ever worth building. Measure
   worker start latency and idle memory first (experiment 2).
2. **Which placements to build.** The protocol supports all three. **Recommended:** build the shared pool
   first, since it alone keeps live cells through Sampler rollouts with no new Kubernetes coupling. Keep
   the sidecar for installs without a pool; add per-Session placement when the Identity boundary is
   wanted.
3. **Who calls services in per-Session placement.** Through the Sampler, as today, or directly with the
   Session's own SVID. **Recommended:** through the Sampler first. Direct calls remove the delegating
   authority from the code-mode path but need intent recording redesigned and a registration holder for
   the worker.
4. **When writes become visible.**
   - A, like Codex: a cell starts with a snapshot of its Session's values, and its writes commit with its
     terminal event in one transaction. `store` and `load` stay synchronous. A cancelled or interrupted
     cell's writes are lost, as today. `Start` carries the snapshot, bounded by the Session's byte limit,
     and `Finished` carries the writes, so the `Load` and `Store` calls go away.
   - B, this draft's earlier choice: each `store` returns a promise that settles at commit, so writes
     survive interruption and other cells see them at once. This changes the advertised helpers, and
     models trained on Codex call `store` without `await`.

   **Recommended:** A. It keeps the agent-facing contract, and the build example above behaves the same
   when the cell finishes. Choose B only for a workflow that needs writes from interrupted cells.

5. **Extend Codex's host or own one.** Upstream has the needed pieces but keeps values in memory, has no
   store delegation, clears heap limits and reports no output checkpoints. Patching it means carrying the
   patch across every Codex bump. Its runtime crate's entry points are crate-private, so reusing it as a
   library is a fork in practice. **Recommended:** own the supervisor and worker, using Codex's runtime
   as the reference for helper behavior.
6. **Uncollected results.** How long to keep a finished cell's result that no `wait` collected, and what
   `wait` reports after it expires.

## Experiments before deciding

Build these on [`internal/acceptance`](../internal/acceptance/), which already kills the host in
`TestCodeModeHostLossSettlesAndResetsJavaScriptState`.

1. Run the build example. Kill the worker before dispatch, after dispatch, and after completion but
   before collection. Check saved values, unread output and that nothing dispatches twice. Repeat with
   two cells writing the same key, under each option of decision 4.
2. Measure worker start latency, idle memory and peak memory for a worker per Session against one shared
   worker, at staging's Session count. Use the results to set the limits above.
3. For each placement, count interruptions per rollout, drain duration and load spread across
   supervisors. Test fenced reattachment and bounded buffering while the Sampler is detached.
4. [Codex sends large tool replies on separate streams](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/code-mode-protocol/src/grpc/codex.code_mode.v1.proto#L27).
   On our single `Run` stream, throttle a large `Reply` and cancel the same cell mid-transfer. The
   supervisor must stop the cell within the cancellation budget and the Sampler must collect its terminal
   status. If cancellation queues behind the payload, move bulk replies to their own stream.
