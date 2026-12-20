# Operations CLI plan

<a id="one-machine-and-one-schedule"></a>

## Current priorities

**Restarting from `devel`?** The [December 19 handoff](plans/restart.md)
lists the unmerged proof branches, exact commits, integration order and
controls to rerun. Check it before redoing an exchange or deleting a proof.

**1. One authored layout, one suspending machine.** The [contract](../SPEC.md#acceptance)
retires recursive depth. Translate all consumers and delete the evaluator,
order guesses, retries and duplicate proofs. The CLI still has the gaps below.

**2. Test the [held reader's observations](#after-startup-a-stateful-caller).**
The live counter proof exposes identities and values after each write
and throw. Check indirect writes against Node as well: the
[capture controls](corpus_captures_test.mjs) exercise getters, callbacks,
key conversion and a writable built-in.

Freeze whole statements, owners, names, exports and every importer's
ordered requests, including `[]`. The author resolves conflicts. Preserve
spelling and statement boundaries. No search, fallback or second mode.

```mermaid
flowchart TD
  C[C: Machine contract] --> R[R: One authored graph]
  C --> V[V: Shared machine laws]
  V --> O[O: Ordered links]
  V --> E[E: Exchanges and weaker observations]
  V --> S[S: Startup and trace]
  R --> A[A: Shared staged artifact]
  R --> M[M: Use one checker in production and fixtures]
  O --> M
  E --> M
  S --> M
  A --> M
  M --> D[D: Verify deletions]
  S --> H[Held reader on reinstalled output]
  A --> H
  H --> L[L: Witness initial read]
  L --> W[W: Link normal write to read]
  W --> T[T: Link both writes to throws]
  T --> B[B: Read from each caught state]
  B --> P[Publish caller guarantee]
  D --> P
```

The gates below apply to the same source, installed output, host premises
and display. [ALGORITHM.md](ALGORITHM.md) states the obligations;
[the verification roadmap](VERIFICATION_ROADMAP.md) indexes existing evidence.

<a id="stage-c"></a>

**C · Contract decided.** Compare the installed original with the
reinstalled output in every admitted world at every common display
and original machine budget, including zero and one. Require identical
results before jobs and through FIFO drain, live entry exports and
each original module's public cells. Separately transfer a witnessed
normal startup. No recursive fuel comparison remains a goal.

**Strict files.** Ordered and reordered layouts must both carry the
[all-budget machine proof](Operations/StartupTransfer.lean) through
[reinstallation](Operations/GraphTrace.lean). A bounded startup check
alone can still serve an AST-only client.
The [moved-write proof](Operations/MachineFuelBoundary.lean) demonstrates the
two obligations on different linked schedules: agreement at every budget and
normal startup at reference fuel. Publication still requires checking the staged files.
The [private-throw preview](Operations/PrivateThrowEntry.lean) now checks
a primitive throw past a fresh literal declaration. Exact exchanges and the
[callback prefix audit](Operations/ExchangeCutAudit.lean) now use machine
runs at equal budgets. The weaker pivot paths still need their depth-indexed
locality and completion arguments replaced.

For an admitted `Object.defineProperty` capture moved across two scalar
declarations, the [property test](Operations/PropertyReadTest.lean) now checks
both authored rotations and obtains the installed machine family. The
[constructor test](Operations/MachineConstructionTest.lean) covers
`const item = /tag/; const aux = new RegExp("x");` in the installed graph.
The [direct exchange](Operations/MachineRegExpDirect.lean) checks allocation
and initialization at each reached cell and compares both orders through
the 14-tick boundary. It also covers a native constructor crossing a
numeric constant in either direction on the original rows. The [adjacent checker](Operations/MachineExchange.lean)
replays the submitted positions on the linked rows. A failed crossing
retains the two original unit IDs for diagnostics. [Property rotations](Operations/MachineCapture.lean) check the original rows
with the effective host promises.

The [linked step](Operations/LinkedExchange.lean) now checks array
allocations, redundant private resets and protected constant calls in
the same traversal as literal and alias writes. The [exchange fixtures](Operations/MachineExchangeTest.lean)
require the installed machine family after suspension.

The [scalar reorder](Operations/ScalarStartupTest.lean) uses saved
machine evidence. At fuel one, the [ordered checker](Operations/OrderedExecution.lean)
can prove exhaustion separately for each full schedule. For a leading
block, loop initializer or `for…of` binding it checks scope entry in
the statement's region at the linked probe state. Success exhausts the
tick before the body, initializer or source expression runs.

The [caught allocation control](Operations/CaughtAllocationTest.lean)
checks a local call moving past a record and a read of its nested field.
The [linked exchange](Operations/LinkedExchange.lean) compares both
machine budgets at each crossing. Keep the rethrow control: the same
exception value can leave different heaps. Preserve the original
29-tick completion boundary on the full linked schedules.

<a id="stage-r"></a>

**R · One authored graph.** [Resolved](Operations/Resolved.lean) requires
explicit requests for the entry, each authored chunk and each emitted
owner. The CLI checks all chunks and requested renames atomically. The CLI rejects `split_intervals` and
does not propose helper files during publication. Raw logs already require declared requests for moves,
batches and phases. [Graph](Operations/Graph.lean) checks a declared batch
against final ownership, builds each touched file once and reports failure
directly. There is no serial planning fallback. `--keep-going` does not
retry a refused batch as individual moves.

**Control.** Exercise the full [Acorn 8.19.0](../integration/library_splits/COMPLEXITY_LADDER.md)
entry (`e2478dfe…`). Require these [exact rows](ALGORITHM.md#representation):

| File             | Source ordinals and contents                                          | Requests in order           |
| ---------------- | --------------------------------------------------------------------- | --------------------------- |
| `setup.mjs`      | 0–21, 24–34: early initialization                                     | `[]`                        |
| `whitespace.mjs` | 22–23: `isNewLine`, `nextLineBreak`                                   | `[]`                        |
| `location.mjs`   | 35–38: `Position`, offset assignment, `SourceLocation`, `getLineInfo` | setup, whitespace           |
| `entry.mjs`      | 39–446 including the original public exports                          | setup, whitespace, location |

The [strict run](https://app.buildbuddy.io/invocation/06d4a457-4073-4d0e-932c-c72636aca017)
published all four files. Node checked export names, constructor identities
and source locations. The [Acorn test](../integration/library_splits/AcornMachine.lean)
reconstructs the ordered proof for the same four files Node imports.
Despite the shift of units 22 and 23, the reinstalled program matches the
source through the drain at every display and fuel in every admitted
ECMAScript world. This includes matching stops. The check runs outside
the CLI verdict.

**Why setup comes first.** Leaving setup in the entry with requests
`[whitespace, location]` runs unit 35 before 29. This [three-file preview](https://app.buildbuddy.io/invocation/865f6fe1-c951-400f-878e-75ca2e4f4178)
matched the tested Node observations. The [strict check](https://app.buildbuddy.io/invocation/dab7371d-163a-48c1-b95f-61b8f58d5d4d)
refused operation 1, move 2: it could not exchange units 31 and 35.
The same diagnostic flags a possible throw by 36 ahead of 6. No throw was
observed and no files were published. A [different observation](ALGORITHM.md#acorn-checkpoint)
refutes exact machine equality for this order. The four-file spec puts
29 before 35 explicitly. The checker never needs to guess that edit.

**Stable reads.** After a refusal on the original rows, the
[linked checker](Operations/Schedule.lean) can still
retry on projected schedules. It now collects [receiver facts](../EsmSplit/CoreJS/RecordReceiver.lean)
once per linked order, restores unmatched substitutions on both sides
and checks one projected pair. It no longer tries a direct receiver and
then a factory receiver. To retire projection, prove the reached receiver,
own descriptor and prefix effects on **both** sides of each crossing.
The [record proof](Operations/ReachedRecord.lean) preserves earlier bindings
through property writes. Keep the [wrong-address control](Operations/RecordRotationTest.lean)
and the [machine budget controls](plans/stable_member_reads.md#risks).
A host-call stop supplies no normal startup witness.

<a id="stage-v"></a>
<a id="stage-s"></a>
<a id="stage-a"></a>
<a id="stage-o"></a>

**V · Shared machine laws.** Use the actual checked links and ready
states. Share full-row alignment, live lookup and checkpoint proofs
across these consumers:

- **O · Ordered.** Use the [ordered family](Operations/MachineBeforeJobs.lean)
  on both full schedules. [Display transfer](Operations/DisplayTransfer.lean)
  and [missed replies](Operations/MachineMissedReplyCheck.lean) now use machine
  checkpoints. [Layout proofs](Operations/LegacyHolds.lean) use the saved
  machine evidence for ordered moves. Keep first-tick refusals and check
  unsupported scopes before publication.
- <a id="stage-e"></a> **E · Exchanges.** Replace the [proof ladder](Operations/Schedule.lean)
  with one validation of the fixed rows. Share reached-state laws for
  reads, writes, captures and abrupt exits. The [preview receipt](Operations/PreviewReceipt.lean)
  reports `previewMachineGuarantee` for the physically checked pair at
  the strength proved, including the [WeakMap](Operations/WeakMapMachine.lean)
  and [unresolved import](Operations/ProjectedStop.lean) observations.
  Each accepted exchange now carries machine evidence. The recursive
  evaluator and its proof and test dependencies have been removed.
  A bare script supplies no such receipt. Generalize the private
  throw check to reached prefixes without treating weaker claims as strict startup.
- **S · Startup and diagnostics.** [Startup](Operations/MachineTrace.lean)
  and [observations](Operations/TraceObservation.lean) now share the production
  trace. `machineTrace_beforeJobs` and `machineTrace_program` relate it to
  both checkpoints. Keep testing that instrumentation erases through
  suspension, FIFO enqueue, callback errors and throws with pending jobs.
  For a refused adjacent exchange, keep the checker's original reason and unit
  IDs. The optional inventory walks the remaining requested indices without
  checking those pairs again. See the [CLI contract](README.md) for the
  distinction between refused and untested crossings.

**A · Shared artifacts.** [ScalarTree](Operations/ScalarTree.lean) and
[production](Operations/Main.lean) now share [graph output](Operations/GraphOutput.lean)
and `certifyOutput`. Production passes one verified decode through
[`SelectorRealization.stage`](Operations/SelectorRealization.lean) and
`GraphRealization.checkSites`. The fixture still calls
[`GraphRealization.check`](Operations/GraphRealization.lean) in its own
callback. Exercise the production path through writer accounting,
selector and deployment checks and reinstallation in both.

<a id="stage-m"></a>

**M · Switch consumers.** The CLI, action and regressions must exercise
the same validator and realization path. Replace the recursive results
in graph, batch, registration, cut and saved schedule proofs. Keep
independent native controls. Block publication on any missing evidence.

<a id="stage-d"></a>

**D · Delete and verify.** Remove the recursive runner, depth results,
their imports and audits, duplicate proof projections, selection retries
and fallback scripts. The [runtime guard](Operations/RuntimeGuardTest.lean)
already handles absent runners and rejects calls into `Eval` from CLI
`main`. Audit proof, build and executable paths outside that check,
including tests and diagnostics.
Require [positive and negative controls](VERIFICATION_ROADMAP.md#what-to-investigate-first)
on the same revision. A helper unused by production does not close a gap.

<a id="research-client-interaction-equivalence"></a>

## After startup: a stateful caller

**Held reader · One checked client.** The [live counter](Operations/LiveThrowFixture.lean)
uses the [published family](ALGORITHM.md#after-drain) on the reinstalled
program to transfer witnessed normal startup through the drain.
[MachineClient.installed](Operations/MachineClient.lean) equates
the whole exercise on both links, including its final state on success.
It also applies to a chosen prefix, but equality alone permits two stops.

The [Lean runner](Operations/GraphRealizationTest.lean) requires both
executions to succeed. The [Node test](corpus_exports_test.mjs) repeats
the checks on source and emitted files. The held reader keeps its identity
and agrees with both live names (0 → 2 → 5 → 9). The snapshot stays at 0.
Both throwing calls must throw 7. The [single-alias control](Operations/OrderedPublicationTest.lean)
separately checks thrown object identity.

**L → W → T → B · Linked states.** Given one successful source exercise,
`sharedSteps` identifies the same export lookup and drained state on both
links. It traces one retained reader through the initial check, the check
after `write(2)` returns 2 and the checks after both throws of 7. The check
after writing 5 supplies the starting state for the write of 9.

The [proof](Operations/LiveThrowFixture.lean) exposes the shared address
of `count` and `alias` and the distinct address of `snapshot`. Each
`Reading` identifies the held reader by strict equality and gives its
result, both live values and the stale 0. The premise is a successful
source exercise. The runner checks that premise on the concrete fixture.

### Exit criteria

Require the machine-only path through readback, negative controls,
proof audits and matching authorized observations at every step above.
Publishing a caller guarantee also waits for **M**. Keep strict rejection
without output.
A startup receipt alone certifies no later call. Defer callbacks retained
by the host, queue interleavings, reentry and arbitrary clients.

## Test inputs

Use focused regressions from the repository root:

```sh
p=//devinfra/js/debundle/lean/operations
bbr test "$p":operations_runtime_guard_test "$p":ordered_alias_test \
  "$p":{live_throw_fixture,machine_client}_axioms_test
bbr test "$p":corpus_{literals,declarations,captures,abrupt,exports}_test \
  "$p":{division_pair,certified_startup,materialize_publication}_test
```

## Publication gates

Require the [machine contract](../SPEC.md#acceptance) for every strict
layout. Carry witnessed startup and the all-bound family to the exact
program reinstalled from the staged files. Check the authored rows,
live bindings and deployment before promotion. The parser and model
remain part of the [trust boundary](debug/plain_trust/README.md).

Keep the [CLI](certified_startup_test.mjs) and [Bazel action](materialize_publication_test.py)
checks for rejection without output. A stopped run, a partial placement,
a [recording](../docs/lessons_learned.md#keep-recorded-startup-out-of-the-publication-proof)
or a `--placement-only` preview cannot establish that the requested split
passed these gates.

## Deferred work

Later interactions need evidence for every callback, queued job and
host reply. Reentry during startup requires a relation at the interrupted
prefix. Neither replaying one trace nor equality after drain gives that
result. See the [earlier interaction discussion](https://github.com/agentydragon/ducktape/blob/07f7770ce74e56605800ffcb55c67d501a6b652e/devinfra/js/debundle/lean/operations/PLAN.md#research-client-interaction-equivalence)
for the stronger question.

<a id="small-specs"></a>
<a id="cli-corpus-migration"></a>
<a id="deployment-level-evidence"></a>
<a id="follow-up-work"></a>
<a id="next-evidence-for-the-browser-free-milestone"></a>
<a id="lodash-publication-gates"></a>
<a id="checking-a-changed-order"></a>
<a id="what-the-top-level-theorem-should-say"></a>
<a id="which-bounds-matter"></a>

<a id="status-2026-12-06"></a>

## Historical plans

See the [archived worker URL decision](https://github.com/agentydragon/ducktape/blob/07f7770ce74e56605800ffcb55c67d501a6b652e/devinfra/js/debundle/lean/operations/PLAN.md#status-2026-12-06).

The [previous plan](https://github.com/agentydragon/ducktape/blob/07f7770ce74e56605800ffcb55c67d501a6b652e/devinfra/js/debundle/lean/operations/PLAN.md)
records the earlier corpus, library assumptions, Lodash and deployment
questions. They are context for older reports.

The numbered work assignments and dated checklists below refer to earlier
revisions. Use the [engineering log](ENGINEERING_LOG.md) to interpret them
and the [current priorities](#current-priorities) for new work.

<a id="task-dag"></a>
<a id="parallel-work"></a>
<a id="deletion-checklist"></a>

The archived [task DAG](https://github.com/agentydragon/ducktape/blob/adf188eb4985a8457d3b2e33da1352ad5f395c55/devinfra/js/debundle/lean/operations/PLAN.md#task-dag),
[parallel work and handoffs](https://github.com/agentydragon/ducktape/blob/adf188eb4985a8457d3b2e33da1352ad5f395c55/devinfra/js/debundle/lean/operations/PLAN.md#parallel-work)
and [deletion checklist](https://github.com/agentydragon/ducktape/blob/adf188eb4985a8457d3b2e33da1352ad5f395c55/devinfra/js/debundle/lean/operations/PLAN.md#deletion-checklist)
preserve the original task IDs, dependencies and completion evidence.

<a id="progress-and-next-steps-2026-12-14"></a>
<a id="next-milestone"></a>

The [December 14 checkpoint](https://github.com/agentydragon/ducktape/blob/adf188eb4985a8457d3b2e33da1352ad5f395c55/devinfra/js/debundle/lean/operations/PLAN.md#progress-and-next-steps-2026-12-14)
and [registration, swap and reaction checks](https://github.com/agentydragon/ducktape/blob/adf188eb4985a8457d3b2e33da1352ad5f395c55/devinfra/js/debundle/lean/operations/PLAN.md#next-milestone)
record earlier milestones and their failure criteria.
