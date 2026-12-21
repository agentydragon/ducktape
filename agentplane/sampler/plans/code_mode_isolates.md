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

Start with a sampler sidecar. Keep the Session lease, PostgreSQL writes, tool authorization
and dispatch in the sampler. Give the sidecar a local socket and disposable worker processes.
Workers receive cell inputs and call back through the sampler for tools and notifications.
They need no database credentials. Actions remains one destination for calls: cells can also
drive the executor, and a runaway cell should not interrupt unrelated Action submissions.

The sidecar rolls with its Pod. Its own CPU and memory limits separate the worker budget from
the sampler's. It still shares the Pod network, and exhausting that budget can kill multiple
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

Start with one PostgreSQL round trip per operation through the sampler. Key JSON values by
logical Session and key. Fence writes by lease generation and enforce the Session byte budget
in the same transaction as the write. An idle Session needs no resident coordinator.

If cell A completes `await store("build", id)`, a subsequent `await load("build")` in cell B
reads that value or a newer one, even on a different worker after handoff. A write succeeds
only after commit. Interruption after commit cannot undo it, even if A never receives the
acknowledgment. Concurrent writes to a key take effect in database order. A load followed by
a store is not an atomic increment. Report database errors separately from missing keys.

Async calls let the worker serve other cells during I/O. The same guarantees work with a
blocking bridge for existing synchronous callers. Version the API if we adopt promises:
otherwise old code could mistake a promise for a loaded value or dispatch a tool before an
unawaited write commits. Measure per-call latency before adding a cache.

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

Use the [existing shutdown budget](../SPEC.md) (40 seconds of drain by default). Stop starting
cells locally, renew ownership and continue serving waits and callbacks for existing cells.
Include background cells even after their turn ends, a change from today's immediate release.
Keep the sidecar alive through sampler cleanup. At the deadline, cancel remaining cells and
record interruptions before releasing ownership. If the worker or Pod dies first, the next
owner settles unfinished cells from durable evidence and rejects late writes from the old owner.
Recovery never needs a serialized JS stack, promise or timer.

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
