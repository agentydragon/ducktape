# Operations CLI plan

<a id="one-machine-and-one-schedule"></a>

## Current priorities

**1. Consolidate correctness on one suspending machine.** Retire duplicate
proof paths only after preserving each caller's synchronous guarantees
with a proved bridge or obtaining an [approved contract revision](#stage-d).

**2. Prove the [held reader's intermediate states](#after-startup-a-stateful-caller).**
The live counter transfers one complete client across readback. Use the
same successful source run to connect each write and catch to the next read.

Work on **one fixed layout of whole top-level statements**. The author
supplies owners, names, exports and every ordered request list, even
an empty one. Accept additional pins such as phase boundaries. Preserve
spelling and statement boundaries. A conflict goes back to the author.
Renaming, inference, search, planner or selector changes, benchmarks
and feature ladders are outside this work.

```mermaid
flowchart TD
  C[C: Machine contract] --> V[V: Ordered machine proof]
  R[R: Authored statements and linked exports] --> V
  V --> S[S: Normal source run and drain]
  V --> A[A: Physical readback]
  S --> O[O: Discharge ordered evaluator obligation]
  A --> O
  O --> E[E: Machine laws for remaining moves]
  E --> D[D: Retire duplicate paths]
  D --> M[M: Switch callers]
  S --> H[Held reader on reinstalled output]
  A --> H
  H --> L[L: Witness initial read]
  L --> W[W: Link normal write to read]
  W --> T[T: Link both writes to throws]
  T --> B[B: Read from each caught state]
  B --> P[Publish caller guarantee]
  M --> P
```

The gates below apply to the same source, installed output, host premises
and display. [ALGORITHM.md](ALGORITHM.md) states the obligations;
[the verification roadmap](VERIFICATION_ROADMAP.md) indexes existing evidence.

<a id="stage-c"></a>

**C · Semantic contract · Semantics owner · Partial.** The
[current SPEC](../SPEC.md#acceptance) requires `Preserves` against the
original program for every accepted layout in every world satisfying
the host profile. Strict publication needs
[synchronous `all-outcomes`](../../SPEC.md#goal-verified-debundling-of-real-bundles)
at every evaluator bound **and** [normal machine startup](../SPEC.md#what-success-must-mean)
in an admitted world. [Ordered startup](Operations/StartupTransfer.lean)
uses `saved.machine` at reference fuel. Strict file publication also
requires [all-bound machine evidence for ordered layouts](#stage-o).

`SameExports` compares the selected entry's live cells.
`PreservesPublicExports` covers resolved names and cells of every original
module. [InstalledExact.observe](Operations/InstalledExact.lean) transfers
a live-cell observation before draining jobs. None proves startup from
another entry.

The [scalar reorder](Operations/ScalarStartupTest.lean) uses saved
machine evidence. At fuel one, the [ordered checker](Operations/OrderedExecution.lean)
can prove exhaustion separately for each full schedule. For a leading
block, loop initializer or `for…of` binding it checks scope entry in
the statement's region at the linked probe state. Success exhausts the
tick before the body, initializer or source expression runs.

<a id="stage-r"></a>

**R · Checked representation and fixed layout · Frontend owner · Partial.**
Exercise the full [Acorn 8.19.0](../integration/library_splits/COMPLEXITY_LADDER.md)
entry (`e2478dfe…`). The author supplied these [exact rows](ALGORITHM.md#representation):

| File             | Source ordinals and contents                                          | Requests in order           |
| ---------------- | --------------------------------------------------------------------- | --------------------------- |
| `setup.mjs`      | 0–21, 24–34: early initialization                                     | none                        |
| `whitespace.mjs` | 22–23: `isNewLine`, `nextLineBreak`                                   | none                        |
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

<a id="stage-v"></a>
<a id="stage-s"></a>
<a id="stage-a"></a>
<a id="stage-o"></a>

**V, S, A · Strict ordered files · Implemented.** For a final
[ordered layout](Operations/OrderedPlacement.lean), the CLI combines:

- **V:** Preserve live entry exports and the public cells of all original
  modules. Require [machine agreement](Operations/MachineBeforeJobs.lean)
  before jobs in every admitted world at every display and bound, including
  the first tick of both full schedules. Missing evidence blocks publication
  even if the reference run finishes.
- **S:** [Normal source startup](Operations/StartupTransfer.lean) through
  the FIFO drain and its transfer at the reference bound.
- **A:** [Physical readback](Operations/GraphTrace.lean) checks the
  requests, placement and reinstallation. `PublishedStartup` retains the
  ordered family on that output. The [test-only receipt](Operations/InstalledReadback.lean)
  also requires an independent decode and reinstallation.

**O · Synchronous proof · Open.** The [alias](Operations/OrderedAliasTest.lean)
and [FIFO](Operations/ScalarStartupTest.lean) fixtures use saved machine
evidence. [MoveProof.holds](Operations/LegacyHolds.lean) still needs
`OrderedLinks.equalRuns`. Require a bridge or approved contract revision,
dependency and axiom audits and both Acorn controls before retiring it.
Preserve weaker observations or obtain approval to revise their contract.

<a id="stage-e"></a>

**E · Remaining moves.** For each supported exchange, prove the
machine law on reached states, including guards, writes and abrupt
exits. Keep the [snapshot controls](corpus_arithmetic_test.mjs).
Refuse missing evidence on the fixed order.

<a id="stage-d"></a>

**D · Retire superseded paths in the candidate · Checker maintainer · Blocked on E and O.**
The [registration fixture](Operations/RegistrationFrameTest.lean) now
uses machine readback directly. Its [dependency check](BUILD.bazel) excludes
`LegacyHolds`. The [registration](Operations/RegistrationReadback.lean)
and [staged layout](Operations/StagedLayout.lean) audits remain separate.

1. [`legacy_holds_axioms_test`](BUILD.bazel) requires `MoveProof.holds`.
   [`operations_axioms_test`](../BUILD.bazel) also requires `CheckedLayout.holds`
   and [`GraphState.preservesBaseline`](Operations/LegacyHolds.lean).
   The ordered case uses `OrderedLinks.equalRuns` for the
   [batch guarantee](README.md#batches). [Display transfer](Operations/DisplayTransfer.lean)
   and [missed replies](Operations/MissedReply.lean) call `equalRuns` independently.
   Keep the evaluator proofs in `FixedLayout.Exact`, `CommonValidator` cuts
   and [saved schedules](Operations/InstalledExactLegacy.lean). Exact
   machine equality implies machine `endings` and `upToStop`. The
   [linked CoreJS regression](Operations/MachineFuelBoundary.lean) has
   `InstalledExact` and normal startup at reference fuel, yet recursive
   runs differ at depth five. It lacks `OrderedLinks` and makes no claim
   about accepted output or unbounded behavior.
   For each [claim](PROOF_INVENTORY.md), record a proved bridge and
   regression test or an explicit, approved revision of SPEC and its
   callers. Then retire duplicate row proofs, scripts and fallback checks.
2. The [CLI guard](Operations/RuntimeGuardTest.lean) follows emitted Lean
   IR calls and closure targets from `main` after proof erasure. It requires
   `CoreJS.Machine.run` and rejects reachable declarations from
   `EsmSplit.CoreJS.Eval`. Verify that no second program runner remains
   outside the guard's scope. Audit imports, proofs and build dependencies
   separately, including diagnostics. Keep shared primitives
   and require instrumented runs to erase to the [frame loop](../EsmSplit/CoreJS/Machine.lean).
   Test zero and one tick, empty versus inert rows, await resumption,
   a throw with pending jobs, FIFO enqueue and callback errors.
3. Exercise [machine preview](ALGORITHM.md#publication) on weak-only
   layouts. The [WeakMap regression](Operations/RetainedSelectionTest.lean) proves
   machine `upToStop` under `[.ecmascript]` for the inspected installed pair
   with explicit entry requests. It covers neither reread files nor equality
   at every small budget. [Preview](retained_requests_test.mjs) accepts
   the weak offer; strict mode refuses without output. Check revoked host
   reads and the final display. Require [axiom and dependency audits](VERIFICATION_ROADMAP.md#recheck-after-a-change).

<a id="stage-m"></a>

**M · Switch callers · Integration owner · Blocked on D.**
Compare the candidate offline against a frozen legacy revision. Record
each [reached attempt](ALGORITHM.md#independent-retries), strength, request
list and first refusal there. Compare the single authored case on the
same source, owners and premises. Account for changed requests, lost
retry rescues, weak verdicts and diagnostics. Keep the [six staged layouts](Operations/PreferredStageTest.lean)
as controls. Require matching readback, exports and native behavior.
Block unexplained differences. Ship one checker with no retry on failure.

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

**Next proof · Link the intermediate states.** From the same successful
source exercise, exhibit each successor and transfer the matching steps
to the reinstalled program:

1. **L:** Start the retained reader and alias checks in the drained state.
2. **W:** Carry the state after `write(2)` returns 2 into the next read.
3. **T:** For writes of 5 and 9, recover each user throw and its state.
4. **B:** Read from each caught state, carrying the first read's successor
   into the second throwing call. Match values, identities and effects.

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

[Certified startup](README.md#certified-startup) requires `all-outcomes` and
a normal [reference run](Operations/Reference.lean) in an admitted world.
[Startup transfer](Operations/StartupTransfer.lean) carries that execution
to the linked candidate. For strict files with a final ordered layout,
[Main](Operations/Main.lean) also requires machine agreement at **every**
bound. This extra gate does not apply to behavioral layouts, AST-only
checks or placement previews. [Strict readback](Operations/GraphTrace.lean)
connects the startup witness to the reinstalled program under the accepted
display. The parser and model remain part of the [trust boundary](debug/plain_trust/README.md).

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
