# Running Code Mode isolates across sampler rollouts

**Draft proposal.** Let a Session move between sampler replicas with its saved values and
unread results intact. Give running JavaScript a bounded chance to finish. A rollout can
interrupt a cell, and the next owner must be able to explain what happened.

For example, `exec` yields cell 7. During drain, the cell stores a build ID, prints its URL and
finishes. After handoff, `wait(7)` should return the URL and completion status, and a fresh
cell should be able to load the ID. Neither operation should need the old V8 isolate.

## Where the isolates run

[Today](../README.md) a shared child process runs a fresh V8 isolate per cell. Its lifetime
ties saved values and live cells to one replica. In the [staging investigation](../debug/code_mode_host_loss/README.md),
ownership changes accounted for all 260 observed losses; the host never crashed.

Run supervisors in a separate Deployment so sampler upgrades can leave live cells running.
Keep the Session lease, PostgreSQL writes, tool authorization and dispatch in the sampler.
Workers receive cell inputs and call back through the sampler for tools and notifications.
They need no database credentials. Actions remains one destination for calls: cells can also
drive the executor, and a runaway cell should not interrupt unrelated Action submissions.

An alternative is a sampler sidecar. It rolls with its Pod and shares the Pod network.
In either layout, exhausting a supervisor's memory budget can kill multiple
cells. Cap concurrent cells, V8 heap, external buffers, saved values and unread output. Use a
watchdog outside the isolate to terminate stuck execution. Yield time only bounds how long
the caller waits. The pinned [Codex runtime](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/code-mode-runtime/src/service.rs#L73)
clears the requested heap limit, so setting a protocol field alone won't enforce it.

## Optional isolation between cells

Cells in one Session intentionally share saved values and may access the same workspace
through authorized tools. Keep each cell's heap, inputs and unread output private from
other workers, even if a bug gives JavaScript control of its worker process.

One option is a fresh sandboxed process per cell. Give it only its inputs and a private
channel to a trusted supervisor. Deny direct network access, access to sibling processes
and shared writable files. Keep credentials and the sampler socket outside the sandbox.
The supervisor binds the channel to one Session, cell and generation before execution.
For example, a worker can request `load("build")` but cannot choose which Session supplies
the value. The sampler still authorizes each tool call. Close the channel and discard the
process when the cell ends.

Compare startup latency and peak memory against running multiple isolates per process.
A pool of prestarted, unused processes can hide startup cost at the expense of idle memory.
Test with two Sessions using the same key and distinct values. Check that a worker cannot
select the other Session or read its pending output, while cells in the same Session can
still exchange values through the store.

## Session store

Start with one PostgreSQL round trip per operation through the sampler. Store opaque bytes
in `bytea` by logical Session and key. Fence writes by lease generation and enforce the
Session byte budget in the same transaction as the write. An idle Session needs no resident
coordinator.

The JS host encodes values as UTF-8 JSON to preserve today's `store()` semantics. The sampler
returns the exact bytes without parsing them. A missing key, an empty byte sequence and the
four bytes of `null` are distinct on the wire. The host reports a decoding error for invalid
JSON. Future hosts must still read existing values across rolling upgrades.

If cell A completes `await store("build", id)`, a subsequent `await load("build")` in cell B
reads that value or a newer one, even on a different worker after handoff. A write succeeds
only after commit. Interruption after commit cannot undo it, even if A never receives the
acknowledgment. Concurrent writes to a key take effect in database order. A load followed by
a store is not an atomic increment. Report database errors separately from missing keys.

Async calls let the worker serve other cells during I/O. The same guarantees work with a
blocking bridge for existing synchronous callers. Version the API if we adopt promises:
otherwise old code could mistake a promise for a loaded value or dispatch a tool before an
unawaited write commits. Measure per-call latency before adding a cache.

## Sampler to supervisor protocol

The sampler opens one bidirectional [Run stream](../../code_mode/supervisor.proto) per
cell over authenticated gRPC. Record the placement before sending `Start`. Deduplicate starts
by Session, cell and supervisor incarnation. Reject conflicting starts and retain a tombstone
for retired IDs through the retry window. A catalog cache miss must reject the start before
execution so the sampler can supply the full catalog. A disconnected stream leaves JS running;
only explicit `Cancel` asks the supervisor to stop it. Model-facing `wait` stays in the sampler.

After handoff, `Attach` must find the original cell. Verify the sampler's lease authority
before replacing the old stream. Reject a stale owner or a different supervisor incarnation.
Replay events after the sampler's committed cursor. While detached, bound the buffer and
apply backpressure. Release the cell once the sampler acknowledges `Finished`.

An `Ack` advances the durable cursor. A [Reply](../../code_mode/calls.proto) settles a
particular JS request. For example:

1. Event 12 carries call 3, `store("build", 42)`. The sampler commits the value, result for
   call 3 and cursor 12 together, then dies before replying.
2. The new owner sends `Attach(committed_through=12)`. The supervisor returns
   `Attached(pending_call_ids=[3])`. Event 12 needs no replay.
3. The sampler returns the recorded `Committed` reply for call 3. Repeating the write could
   overwrite a newer value from another cell.

## What crosses a handoff

- **Before tool dispatch**, record the tool intent separately from saved values. A saved build request
  proves intent only. If dispatch may have succeeded, reconcile by remote ID where possible
  and surface uncertainty otherwise. Never rerun the cell to reconstruct its state.
- **At yield or completion**, commit bounded unread output and cell status together
  before exposing the result. A background cell must report completion even without a pending
  wait. Keep the model's cell ID stable across hosts. Advance the read cursor when the matching
  tool output commits to conversation history. History then owns the delivered output.
- **On interruption**, leave committed values in place. Return checkpointed unread output
  as partial, identify uncertain calls and mark the cell interrupted. An external command
  may still be running. Saved process IDs alone do not restore live handles.

## Drain and recovery

When just the sampler drains, commit pending events and release ownership. The new owner
reattaches to live cells, including background cells whose turn has ended. A sampler rollout
does not require those cells to finish.

When the supervisor drains, allow a bounded grace period for cells to finish. For a sidecar,
use the [existing sampler shutdown budget](../SPEC.md) (40 seconds of drain by default) and
keep the sidecar alive through sampler cleanup. At the deadline, cancel remaining cells and
report interruptions. Reserve time before Pod termination to deliver the final event.

For example, a cell prints a build ID and then stalls waiting for a tool. When the drain
deadline expires, the supervisor stops the isolate and ends the event stream for that cell:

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

The sampler commits event 10 before acknowledging it. The next `wait` returns the unread
portion of the output marked partial, the drain reason and any unresolved tool outcomes.
If an earlier wait already returned event 8, omit that text. Do not rerun the cell.

A disconnect alone triggers reattachment. If the supervisor disappears before delivering
`Finished` and the original worker is confirmed lost, the sampler records an interruption
with `INTERRUPTION_REASON_WORKER_LOST` from the last durable evidence. It cannot infer a drain
deadline from a broken stream. Fence late writes from the lost generation.

## Draining a separate Deployment

With a shared Session store, a separate Code Mode Deployment can schedule and drain individual
cells. For each new execution, pick a ready worker with capacity. A draining worker stops
accepting executions, including from Sessions it already serves. Keep its control channel
open for waits, cancellation and tool callbacks. Route these by Session, cell and worker
generation until the sampler commits the terminal result.

Cell 7 can finish on a draining worker while cell 8 from the same Session starts on a new
replica. Once 7's result commits, the old worker can exit even if nobody has called
`wait(7)` yet. The sampler serves that wait from storage. Only live cells and pending result
commits hold up the drain, subject to the same deadline.

New placements gradually redistribute load as cells finish. A connection pool pinned to one
backend can defeat this, so select a worker per execution. Long-running cells stay put.

## Decisions to test

1. Prototype the build example above. Kill the worker before dispatch, after dispatch and
   after completion but before collection. Verify the saved state, unread output and absence
   of duplicate dispatch. Repeat with two cells writing the same key.
2. Compare extending Codex with owning the host. Can each enforce memory limits, export
   output checkpoints, delegate store calls and report unobserved completions? Measure peak worker memory and checkpoint
   latency before choosing quotas. Decide how long to retain uncollected results and what
   `wait` reports after expiry.
3. Compare interruptions per rollout, drain duration and load distribution across replicas
   for the sidecar and separate Deployment. To keep cells alive through a sampler handoff,
   test fenced reattachment and bounded buffering while the sampler is disconnected.
