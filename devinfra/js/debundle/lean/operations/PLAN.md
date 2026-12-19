# Operations CLI plan

<a id="one-machine-and-one-schedule"></a>

## Current priorities

**1. Consolidate correctness on the suspending machine.** First remove
the recursive evaluator requirement from the ordered proof and its
publication consumer. Then retire the remaining duplicate proof paths.

**2. Prove what a caller can observe after startup.** On that same
machine, read a live export after the drain, call a mutator, catch a
throw after a write and read the export again. Carry the successor
state through the whole interaction.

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
  S --> O[O: Remove ordered evaluator dependency]
  A --> O
  O --> E[E: Machine laws for remaining moves]
  E --> D[D: Retire duplicate paths]
  D --> M[M: Switch callers]
  S --> L[L: Read live exports after drain]
  A --> L
  L --> W[W: Call and mutate]
  W --> T[T: Write then throw]
  T --> B[B: Read again from caught state]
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
block it checks scope entry in the statement's region at the linked
probe state, without running the body.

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

**V, S, A → O · First deletion: the ordered contract.**
[OrderedPlacement](Operations/OrderedPlacement.lean) already carries
links and optional machine evidence without importing the evaluator.
**First step done:** the [alias split](Operations/OrderedAliasTest.lean)
and [FIFO control](Operations/ScalarStartupTest.lean) now use the saved
machine proof. The [layout proof](Operations/FixedLayoutContract.lean)
no longer defines `ordered` or `orderedStartup`. Stage O remains open:
[MoveProof.holds](Operations/LegacyHolds.lean) still interprets ordered
links for the recursive evaluator. The machine proof does not replace
the synchronous contract.

The test-only [InstalledExact](Operations/InstalledExact.lean) receipt
now transfers startup and live-cell observations using all-bound machine
evidence and the original modules' public bindings. [Strict readback](Operations/InstalledReadback.lean)
uses the same receipt with a separate decode and reinstallation.
The graph still imports legacy schedules, which require recursive results.

The [strict startup consumer](Operations/StartupTransfer.lean) checks
the strength tag in `strictSource` and uses that proof in `checkStartupAt`.
For a final ordered layout, [physical publication](Operations/Main.lean)
also requires first-tick agreement on both full schedules. The
[readback receipt](Operations/GraphTrace.lean) retains the resulting
all-bound proof for the reinstalled output. A missing first-tick proof
can now block file output even when reference startup succeeds.
AST-only checks still require just the reference transfer for machine startup.

- **V:** Obtain [ordered machine evidence](Operations/MachineBeforeJobs.lean)
  from the actual links and ready states. Preserve entry and all original
  modules' live export cells. Prove pre-drain equality at every admitted
  world, common display and original bound, including zero and one.
- **S:** Transfer a witnessed normal source checkpoint and successful FIFO
  drain at the selected display and bound. Reject a stop or pending throw.
- **A:** Check physical files, ordered requests, placement and reinstallation
  against that exact pair. Reject a changed import or redirected alias.
- **O:** Prove a bridge or obtain approval to revise the synchronous
  contract before removing the recursive obligation. Require a
  dependency check, axiom audit and the Acorn positive and negative controls
  above. Preserve weaker observations or document an approved contract
  change before removing their producer.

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
2. Audit executable, proof and build dependencies through startup,
   diagnostics and publication. Remove recursive execution. Verify that no
   non-suspending or shared program runner remains. The current [frame loop](../EsmSplit/CoreJS/Machine.lean)
   already suspends. Keep shared primitives. Require instrumented runs
   to erase to that loop. Test zero and one tick, empty versus inert rows, await
   resumption, a throw with pending jobs, FIFO enqueue and callback errors.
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

**Test evidence.** [MachineClient.installed](Operations/MachineClient.lean)
transfers the same finite modeled client given certified readback and
reinstallation, a common normal post-drain state (`StartupAt`) at the
chosen world, display and bound, and unique resolved export names on an
original module. Equality includes the successor state when present.
It does not guarantee progress.
The [reinstalled split](Operations/OrderedPublicationTest.lean) checks
one live alias (0 → 1 → 2), a snapshot that stays at 0 and a thrown
object returned by a later call. Engine diagnostics bypass the handler.

The [two-alias fixture](Operations/LiveThrowFixture.lean) and
[Node check](corpus_exports_test.mjs) observe both live names after a
write and two caught throws (0 → 2 → 5 → 9). The snapshot stays at 0.

**Remaining sequence.** Use **V, S and A** on the same pair.
Require source progress and matching successors at each step.
The production claim also waits for **M**.

1. **L · Read.** Resolve two live aliases of a mutable export and retain a
   callable. Check the shared cell and callable identity. Keep a snapshot
   with the same initial value as a negative control.
2. **W · Mutate.** Call with a fixed receiver, arguments and budget.
   Match the return value, observable effects and new state. Both aliases
   must see the write; the snapshot must stay stale.
3. **T · Throw after writing.** From that state call a writer that changes
   the cell again and throws. Catch the same user value on both sides.
   Compare effects and keep the exceptional successor, including the write.
4. **B · Read again.** Read both aliases from the caught state. Reject a
   rollback, redirected cell, stale read or changed identity. Check the
   sequence on actual output in Node as an independent example.

### Exit criteria

Require the machine-only path through readback, negative controls,
proof audits and matching authorized observations at every step above.
Keep strict rejection without output. A startup receipt alone certifies
no later call. Defer callbacks retained by the host, queue interleavings,
reentry and arbitrary clients until this sequence is proved.

## Test inputs

Use focused regressions from the repository root:

```sh
p=//devinfra/js/debundle/lean/operations
bbr test "$p":corpus_{literals,declarations,captures,abrupt,exports}_test \
  "$p":{division_pair,certified_startup,materialize_publication}_test
```

## Publication gates

[Certified startup](README.md#certified-startup) requires `all-outcomes` and
a normal [reference run](Operations/Reference.lean) in an admitted world.
[Startup transfer](Operations/StartupTransfer.lean) carries that execution
to the linked candidate. [Main](Operations/Main.lean) checks the staged
decode and template installation. [Strict readback](Operations/GraphTrace.lean)
connects the startup witness to the reinstalled program under the accepted
display. The parser and the model remain part of the [trust boundary](debug/plain_trust/README.md).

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
