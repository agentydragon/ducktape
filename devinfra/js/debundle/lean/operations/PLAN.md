# Operations CLI plan

<a id="one-machine-and-one-schedule"></a>

## Current priorities

[The recursive evaluator is gone](https://github.com/agentydragon/ducktape/pull/26909).
The [held counter proof](#after-startup-a-stateful-caller) exposes
the reader's identity and observations after both throws. Keep their
[regressions](VERIFICATION_ROADMAP.md#what-to-investigate-first) as gates.
See the [dispatch queue](../../TODO.md#remaining-dispatch-order) for project
priorities. Three proof tasks remain on the path to a caller guarantee:

1. **[Share staged verification](#stage-a).** Check the same staged files
   in the CLI and fixtures. This can proceed independently of the exchange work.
2. **[Consolidate the checker](#checker-structure).** Give each fact about
   the submitted rows one owner. Keep proof selection and reporting out
   of the individual JavaScript rules.
3. **Connect a finite caller to publication.** Use the shared verification
   path to check a specific client on the installed output. A startup
   certificate alone does not justify advertising its later observations.

Freeze whole statements, owners, names, exports and every importer's
ordered requests, including `[]`. The author resolves conflicts. Preserve
spelling and statement boundaries. No search, fallback or second mode.

The gates below apply to the same source, installed output, host premises
and display. [ALGORITHM.md](ALGORITHM.md) states the obligations;
[the verification roadmap](VERIFICATION_ROADMAP.md) indexes existing evidence.

## Checker structure

**Extension test.** Adding an initializer that exhausts fuel below a
threshold and completes normally at or above it should require one rule
for that row and its tests. Prove the threshold and successor state at
the point of use. A local exchange also needs read and write evidence.
The existing folds should handle either order, a longer block and a common
prefix without new cases for each neighbor. For example, use the same
member read across an independent allocation in both directions. Change
the read to depend on that allocation and require refusal
([control](Operations/Reached/Test/FieldsTest.lean)).

Work from the inputs toward the consumers. Each step should switch a
production caller and delete the displaced code in the same PR.

1. **Prepare one pair of schedules.** [Preparation](Operations/Schedule/Prepare.lean)
   already delays the initial state comparison, changed rows and compact
   script. [Composition](Operations/Machine/Compose.lean) independently
   checks units and captures, then constructs a plan that it discards. Pass
   the prepared checks through [`JointDecision.exact?`](Operations/JointDecision.lean).
   Remove the second `planFor` and `unmatchedUnitIds` calls from this path.
   Tie the checks to the two active slices. Only reuse the full script on
   the slices when the unchanged suffix justifies it. Keep supplied positions
   distinct from generated ones. Exercise repeated IDs, a changed capture
   and a truncated script. Ordered moves should build no script.

2. **Give each row law one implementation.** Start with the scalar,
   object and computed initializers shared by `Compose.row?` and
   [`MachinePrefix.ordinary?`](Operations/Machine/Prefix.lean). Move their
   common decisions below both callers, then delete the duplicate alternatives.
   Keep the common module independent of scheduling and publication.
   Keep explicit inputs for host premises, permitted array iteration and
   certified lexical writers. A successful rule must say which assumptions
   it used. Check both orders from the same reached prefix, resolving reads
   again after different writes. Compare complete stores and the maximum
   row threshold. Test a missing writer, a revoked host read and fuel just
   below the threshold.

3. **Separate the move from its proof.** Let [script replay](Operations/Machine/Exchange.lean)
   own the evolving rows, position and first refusal. Keep the whole-prefix
   proof as a fast path: a successful comparison need not enumerate swaps.
   For a rotation, first validate the common prefix, crossed blocks and
   suffix against both actual links. Start with [`pathLiteral?`](Operations/RotationObservation.lean):
   replace its private prefix scan, two order checks and final lift with
   the shared cut, `onRows?` and `finish?`. Migrate `group?` and `captured?`
   one cut at a time. Remove their separate searches in `observedExchange?`
   as each law starts consuming the validated blocks. Keep their distinct
   frame and alias proofs. Reject a redirected capture even when IDs
   match. Never carry a reached state across a swap that changed its prefix.

4. **Make one decision per checked move.** [Schedule](Operations/Schedule.lean)
   owns the priority of proofs. A rule can decline, prove its stated
   claim, or report a failed prerequisite that rules out dependent proofs.
   Preserve the first exact failure and lazy untested positions even when
   a weaker proof succeeds. Carry the proved family or observation, its
   world assumptions and the displayed strength together through graph
   replay. Replace proof selection in [preview](Operations/PreviewReceipt.lean)
   with projection of that evidence. Keep a bounded script separate: it
   supplies neither a preview proof nor a startup witness. Check the
   WeakMap preview with strict refusal. Separately, check that a weaker
   displayed verdict can still carry an all-budget family.

**How to judge a migration.** Compare the same authored inputs before and
after each change. Record verdict, host assumptions, first refused pair,
untested positions and publication result. Review any change in accepted
layouts separately. On a synthetic long prefix with multiple swaps, count
plan constructions, prefix rows evaluated and positions visited. Require
one generated plan per needed cut, no repeated evaluation of an unchanged
prefix for the same proof and no replay for diagnostics. Measure the
[complete entries](../integration/library_splits/PLAIN_COST.md#repeating-the-measurement)
for time and memory. Recheck the [proof and publication gates](VERIFICATION_ROADMAP.md#recheck-after-a-change).

## Contract and migration gates

<a id="stage-c"></a>

**C · Contract decided.** Compare the installed original with the
reinstalled output in every admitted world at every common display
and original machine budget, including zero and one. Require identical
results before jobs and through FIFO drain, live entry exports and
each original module's public cells. Separately transfer a witnessed
normal startup. No recursive fuel comparison remains a goal.

**Strict files.** Ordered and reordered layouts must both carry the
[all-budget machine proof](Operations/Startup/Transfer.lean) through
[reinstallation](Operations/Graph/Trace.lean). A bounded startup check
alone can still serve an AST-only client.
The [moved-write proof](Operations/Machine/FuelBoundary.lean) demonstrates the
two obligations on different linked schedules: agreement at every budget and
normal startup at reference fuel. Publication still requires checking the staged files.
The [private-throw preview](Operations/PrivateThrowEntry.lean) now checks
a primitive throw past a fresh literal declaration. Exact exchanges and the
[callback prefix audit](Operations/Exchange/CutAudit.lean) now use machine
runs at equal budgets. A weaker observation can justify a preview even
when it cannot justify certified startup.

For an admitted `Object.defineProperty` capture moved across two scalar
declarations, the [property test](Operations/Test/PropertyReadTest.lean) now checks
both authored rotations and obtains the installed machine family. The
[constructor test](Operations/Machine/Test/ConstructionTest.lean) covers
`const item = /tag/; const aux = new RegExp("x");` in the installed graph.
The [direct exchange](Operations/Machine/RegExpDirect.lean) checks allocation
and initialization at each reached cell and compares both orders through
the 14-tick boundary. It also covers a native constructor crossing a
numeric constant in either direction on the original rows. The [adjacent checker](Operations/Machine/Exchange.lean)
replays the submitted positions on the linked rows. A failed crossing
retains the two original unit IDs for diagnostics. [Property rotations](Operations/Machine/Capture.lean) check the original rows
with the effective host promises.

The [linked step](Operations/LinkedExchange.lean) now checks array
allocations, redundant private resets and protected constant calls in
the same traversal as literal and alias writes. The [exchange fixtures](Operations/Machine/Test/ExchangeTest.lean)
require the installed machine family after suspension.

The [scalar reorder](Operations/Scalar/Test/StartupTest.lean) uses saved
machine evidence. At fuel one, the [ordered checker](Operations/Ordered/Execution.lean)
can prove exhaustion separately for each full schedule. For a leading
block, loop initializer or `for…of` binding it checks scope entry in
the statement's region at the linked probe state. Success exhausts the
tick before the body, initializer or source expression runs.

The [caught allocation control](Operations/Test/CaughtAllocationTest.lean)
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

**Stable reads.** Establish the reached receiver, own descriptor and
prefix effects on both sides of each crossing. Reuse [receiver facts](../EsmSplit/CoreJS/RecordReceiver.lean)
and [record proofs](Operations/Reached/Record.lean). Keep the
[wrong-address control](Operations/Test/RecordRotationTest.lean) and
[budget control](../EsmSplitTest/ProjectionBudgetTest.lean). A folded expression may
finish under a budget that stops the original expression.

<a id="stage-v"></a>
<a id="stage-s"></a>
<a id="stage-o"></a>

**V · Shared machine laws.** Use the actual checked links and ready
states. Share full-row alignment, live lookup and checkpoint proofs
across these consumers:

- **O · Ordered.** Use the [ordered family](Operations/Machine/BeforeJobs.lean)
  on both full schedules. [Display transfer](Operations/Display/Transfer.lean)
  and [missed replies](Operations/Machine/MissedReplyCheck.lean) now use machine
  checkpoints. [Layout proofs](Operations/LegacyHolds.lean) use the saved
  machine evidence for ordered moves. Keep first-tick refusals and check
  unsupported scopes before publication.
- <a id="stage-e"></a> **E · Exchanges.** Follow the [checker migration](#checker-structure).
  The [preview receipt](Operations/PreviewReceipt.lean)
  reports `previewMachineGuarantee` for the physically checked pair at
  the strength proved, including the [WeakMap](Operations/WeakMapMachine.lean)
  and [unresolved import](Operations/Projected/Stop.lean) observations.
  Each accepted exchange now carries machine evidence. The recursive
  evaluator and its proof and test dependencies have been removed.
  A bare script supplies no such receipt. Generalize the private
  throw check to reached prefixes without treating weaker claims as strict startup.
- **S · Startup and diagnostics.** [Startup](Operations/Machine/Trace.lean)
  and [observations](Operations/TraceObservation.lean) now share the production
  trace. `machineTrace_beforeJobs` and `machineTrace_program` relate it to
  both checkpoints. Keep testing that instrumentation erases through
  suspension, FIFO enqueue, callback errors and throws with pending jobs.
  For a refused adjacent exchange, keep the checker's original reason and unit
  IDs. The optional inventory walks the remaining requested indices without
  checking those pairs again. See the [CLI contract](README.md) for the
  distinction between refused and untested crossings.

<a id="stage-a"></a>

**A · Shared artifacts.** [ScalarTree](Operations/Scalar/Tree.lean) and
the [CLI](Operations/Application/RunAuthored.lean) share [graph output](Operations/Graph/Output.lean)
and `certifyOutput`. Move their common verification into one callback.
Use the [verified decode](Operations/Graph/Realization.lean), including
writer accounting, for physical site checks, deployment and reinstallation.
Pass that same evidence through [selector checks](Operations/Selector/Realization.lean)
when selectors apply. Delete the fixture's separate `GraphRealization.check`
call. Corrupt a writer, spelling and request order separately; require
refusal before promotion. Connect the [finite caller](#after-startup-a-stateful-caller)
to this installed output.

<a id="stage-m"></a>

**M · Switch consumers.** Use the same realization path in the CLI,
Bazel action and fixtures. Keep independent native controls. Block
publication on any missing evidence.

<a id="stage-d"></a>

**D · Guard the migration.** Keep the [runtime guard](Operations/Test/RuntimeGuardTest.lean)
and proof audits. The remaining simplification concerns how the
[schedule checker](Operations/Schedule.lean) selects evidence for fixed rows.
It must preserve the original refusal and all promised observations.
Require [positive and negative controls](VERIFICATION_ROADMAP.md#what-to-investigate-first)
on the same revision. A helper unused by production does not close a gap.

<a id="research-client-interaction-equivalence"></a>

## After startup: a stateful caller

**Held reader · One checked client.** The [live counter](Operations/Test/Fixtures/LiveThrowFixture.lean)
uses the [published family](ALGORITHM.md#after-drain) on the reinstalled
program to transfer witnessed normal startup through the drain.
[MachineClient.installed](Operations/Machine/Client.lean) equates
the whole exercise on both links, including its final state on success.
It also applies to a chosen prefix, but equality alone permits two stops.

The [Lean runner](Operations/Graph/Test/RealizationTest.lean) requires both
executions to succeed. The [Node test](corpus_exports_test.mjs) repeats
the checks on source and emitted files. The held reader keeps its identity
and agrees with both live names (0 → 2 → 5 → 9). The snapshot stays at 0.
Both throwing calls must throw 7. The [single-alias control](Operations/Ordered/Test/PublicationTest.lean)
separately checks thrown object identity.

**L → W → T → B · Linked states.** Given one successful source exercise,
`sharedSteps` identifies the same export lookup and drained state on both
links. It traces one retained reader through the initial check, the check
after `write(2)` returns 2 and the checks after both throws of 7. The check
after writing 5 supplies the starting state for the write of 9.

The [proof](Operations/Test/Fixtures/LiveThrowFixture.lean) exposes the shared address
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
