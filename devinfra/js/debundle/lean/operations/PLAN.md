# Operations CLI plan

## Current priorities

**Move JavaScript into readable files under one exact authored spec.**
Start with [full Acorn](#stage-r), renaming off. The author supplies
owners, names, exports, ordered requests and any phase boundaries.
Show the files and their behavior, or the first blocker for that layout.
[Placement search](../../SPEC.md#placement-planning-is-out-of-scope)
and [host features](#deferred-work) remain outside scope.

[ALGORITHM.md](ALGORITHM.md) owns the design. The [verification roadmap](VERIFICATION_ROADMAP.md)
maps today's checks to their callers. Use this graph to decide which results
can be accepted. Each arrow requires the preceding stage's evidence. At a
join, both results must apply to the same contract and inputs.

```mermaid
flowchart LR
  C[C: Contract] --> R[R: Representation and layout]
  C --> E[E: Effects and frames]
  R --> V[V: Schedule validation]
  E --> V
  V --> S[S: Linked startup]
  V --> A[A: Actual readback]
  S --> D[D: Retire old paths in candidate]
  A --> D
  D --> M[M: Migrate callers]
```

Proof discovery can start now in parallel. For example, prove composition
assuming local exchanges while others establish their premises. R and E
can close independently after C, and S and A after V. Use ongoing fixes,
the [feature ladder](FEATURE_LADDER.md) and [known cases](debug/KNOWN_CASES.md)
as evidence for these gates. Keep the [75 passing targets](ENGINEERING_LOG.md#2026-12-17-strict-splits-and-the-isolated-writer)
as a baseline. They establish no new proof.

The scalar examples below are test-only. A partial stage has evidence
for specific inputs or callers. It cannot unblock migration on its own.

<a id="stage-c"></a>

**C · Semantic contract · Semantics owner · Partial.** The
[linked contract](Operations/FixedLayoutContract.lean) derives evaluator
`all-outcomes`. Normal machine startup needs separate evidence.
`SameExports` compares the selected entry's live export cells.
`PreservesPublicExports` covers resolved names and cells of each original
module. Neither check proves startup from another entry.
See the [ordered instance](Operations/OrderedAliasTest.lean) and
[live alias and snapshot](corpus_exports_test.mjs).
Agree on the [machine contract](ALGORITHM.md#contract) and record
which callers still need recursive results before changing any promise.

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
and source locations. The current evaluator's `all-outcomes` proof and
certified normal startup do not establish universal machine equality.

**Why setup comes first.** Leaving setup in the entry with requests
`[whitespace, location]` runs unit 35 before 29. This [three-file preview](https://app.buildbuddy.io/invocation/865f6fe1-c951-400f-878e-75ca2e4f4178)
matched the tested Node observations. The [strict check](https://app.buildbuddy.io/invocation/dab7371d-163a-48c1-b95f-61b8f58d5d4d)
refused operation 1, move 2: it could not exchange units 31 and 35.
The same diagnostic flags a possible throw by 36 ahead of 6. No throw was
observed and no files were published. A [different observation](ALGORITHM.md#acorn-checkpoint)
refutes exact machine equality for this order. The four-file spec puts
29 before 35 explicitly. The checker never needs to guess that edit.

[InspectedIntent](Operations/InspectedIntent.lean) checks one captured
inventory, original occurrences and ordered requests against inspected
parts. It preserves original public export addresses. Generalize the
link from frozen intent
to both graphs, accounting for each source unit, retained declaration and
generated edge across entries and cycles. [Selector coverage](Operations/SelectorCoverage.lean)
alone leaves cell identity open. Check the [packed export](corpus_bindings_test.mjs)
and reject a [redirected capture](Operations/GraphTraceTest.lean).

<a id="stage-e"></a>

**E · Effects and frames · Local proof owner · Partial.**
[GuardedSeedPair](Operations/GuardedSeedPair.lean) exchanges copies given
both guards at one cut. [LinkedSeedCopies](Operations/LinkedSeedCopies.lean)
establishes them just after a particular producer in the probe world.
Prove the classifier sound and preserve the untouched state and peer guards
at reachable prefixes. Cover calls, throws and pending jobs. Block exchanges
with missing evidence. Test the [counter update](corpus_captures_test.mjs)
on each side of its snapshot. A read set alone misses the write.

<a id="stage-v"></a>

**V · Schedule validator · Composition owner · Partial.**
[CommonEntry](Operations/CommonEntry.lean) chooses one scan for literal
writes, including inert projection, or a guarded arithmetic or call proof
on the full order. Keep the [snapshot controls](corpus_arithmetic_test.mjs).
A layout needing both projection and guarded exchanges still needs a
composition proof. Prove [machine equality](ALGORITHM.md#contract)
for the actual linked pair under the effective promises, with the
advertised worlds admitted, at every common display and original bound.

<a id="stage-s"></a>

**S · Linked startup · Machine proof owner · Partial.**
[ScalarJoined.verify](Operations/ScalarJoined.lean) combines V's checkpoint
equality with an admitted normal source run. The reinstalled program
reaches the same pre-drain and post-drain states at the same world,
display and fuel bound. The authored receipt below uses this check.
Exercise [startup guards](certified_startup_test.mjs).

The [queued startup test](Operations/ScalarJoinedQueueTest.lean) exercises
FIFO drain after a physical reorder of the scalar prefix. The suffix that
enqueues both reactions stays in place and remains opaque to the schedule
checker. This covers one staged split and adds no rule for async motion.

<a id="stage-a"></a>

**A · Actual readback · Publication owner · Partial.**
The [standalone test](Operations/ScalarTreeTest.lean) checks V and S
before promoting a hardcoded split. The [generic authored test](Operations/ScalarAuthoredTest.lean)
stages the resolved batch and checks reinstallation against the accepted
layout. The [authored receipt](Operations/ScalarAuthoredReceipt.lean)
joins V, S and A for one test fixture. It binds the supplied reference
bytes, resolved log and staged readback to a bounded normal run with
live `result` equal to 14. It still requires strict legacy graph acceptance.
Run `scalar_authored_receipt_test` and `scalar_authored_receipt_axioms_test`
for the [contract and limits](ALGORITHM.md#publication). A stays open for
general authored layouts. This test neither authenticates the input's
history nor changes the [CLI publication gates](#publication-gates).

The [prepared readback test](Operations/PreparedReadbackTest.lean) binds
the reread files to one inspected candidate without assuming `applyAll`
succeeded. Require this equality on the selected attempt in the strict caller.
Reject [stale sites](Operations/GraphRealizationTest.lean). A proof about
a [rewritten closure](debug/const_writer/README.md) misses the code on disk.

<a id="stage-d"></a>

**D · Retire superseded paths in the candidate · Checker maintainer · Blocked on S and A.**
For each [proof and caller](PROOF_INVENTORY.md), record the old claim,
replacement theorem and test, or an approved contract change. Close
these gaps **before** migrating production:

1. Replace recursive [Eval](../EsmSplit/CoreJS/Eval.lean) laws in
   `FixedLayout.Exact`, `CommonValidator` cuts, [saved schedules](Operations/InstalledExact.lean)
   and [move proofs](Operations/LegacyHolds.lean). Exact machine equality
   implies machine `endings` and `upToStop` by `Suspending.Equivalent.of_runs`.
   It does not establish the recursive evaluator's synchronous results,
   fuel behavior or weaker observations.
   Prove each required bridge or explicitly revise SPEC and its callers.
   Remove duplicate row proofs, scripts and fallback checks. A startup
   transfer at one budget cannot replace all-bound equality.
2. Audit executable, proof and build dependencies through startup,
   diagnostics and publication. Remove recursive execution. Verify that no
   non-suspending or shared program runner remains. The current [frame loop](../EsmSplit/CoreJS/Machine.lean)
   already suspends. Keep shared primitives. Require instrumented runs
   to erase to that loop. Test zero and one tick, empty versus inert rows, await
   resumption, a throw with pending jobs, FIFO enqueue and callback errors.
3. Exercise explicit [machine preview](ALGORITHM.md#publication) on
   weak-only layouts. Projecting exact equality alone loses that coverage.
   Check [WeakMap](retained_requests_test.mjs), revoked host reads and
   the final display. Require [axiom and dependency audits](VERIFICATION_ROADMAP.md#recheck-after-a-change)
   and strict refusal without output.

<a id="stage-m"></a>

**M · Switch callers · Integration owner · Blocked on D.**
Compare the candidate offline against a frozen legacy revision. Record
each [reached attempt](ALGORITHM.md#independent-retries), strength, request
list and first refusal there. Compare the single authored case on the
same source, owners and premises. Account for changed requests, lost
retry rescues, weak verdicts and diagnostics. Keep the [six staged layouts](Operations/PreferredStageTest.lean)
as controls. Require matching readback, exports, native behavior and
reviewed [cost](ALGORITHM.md#cost). Block unexplained differences.
Ship one checker, with no legacy selection or retry on failure.

**Proof feedback (outside the graph).** On a counterexample or failed proof,
record the first broken premise and a reproducer in the [log](ENGINEERING_LOG.md).
Reopen the affected stage with its owner, mark dependent evidence stale
and [update the design](VERIFICATION_ROADMAP.md#recheck-after-a-change)
in the same PR. Revalidate in dependency order.

### Exit criteria

Apply these library checks after [D](#stage-d), before [M](#stage-m).
Use **one integrated revision** for the following evidence. Record its commit,
test targets, run links and assumptions in the [engineering log](ENGINEERING_LOG.md)
or the linked library report.

- [ ] All targeted safe controls publish with [strict certification](#publication-gates).
      The requested files contain the implementations and public observations
      match in Node. The checker rejects every unsafe control for the
      relevant reason and leaves no output tree.
- [ ] Rerun the nine [complete workloads](../integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles)
      including colord. Show a genuine split loaded through each entry,
      matching public behavior and [recovery against the intended layout](#next-evidence-for-the-browser-free-milestone).
      Report conditional runs separately.
- [ ] Resolve every unexplained in-scope discrepancy. Document remaining
      unsupported safe requests, assumptions and [deferred work](#deferred-work)
      separately. An unexplained mismatch blocks completion even if the suite passes.

## Browser-free milestone

Node runs the comparisons. Keep library code independent of browser and
Node APIs. The [contract](../SPEC.md) separates three obligations.

- [Selector realization](Operations/SelectorRealization.lean) connects the
  requested owners and spellings to the staged declarations. An export that
  only forwards to another file cannot establish implementation ownership.
- [Synchronous equivalence](../EsmSplit/CoreJS/LinkedBehavior.lean) at
  `all-outcomes` compares evaluator results at every bound in each admitted
  world under a common display. Both runs could still stop.
- [Certified startup](Operations/GraphTrace.lean) also requires a matching
  normal run in a particular admitted world at a particular bound, including
  the job drain. Calls after import test behavior beyond that witness.

### Adversarial checks for plain libraries

The [declaration controls](corpus_declarations_test.mjs) move two initializers
together. A snapshot taken before a `var` initializer must stay `undefined`.
A hoisted function reading a `let` after initialization must return 7.
Moving only the `var` initializer changes the snapshot. Moving only the
function call would read the `let` before initialization.

Use fresh instances for stateful comparisons. Vary which module
owns a writer, which binding a closure captures and which initializer runs
first. In the [live alias control](debug/plain_trust/README.md), two exports
start at zero. Writing through one setter exposes a misrouted read that
would pass a comparison at startup.

The [default export controls](corpus_exports_test.mjs) move a counter and
its writer together. After one call, `export default current` still reads
zero and `export { current as default }` reads one. Moving only the counter
would turn a successful write into an assignment to an import. Moving the
initializer before an [early snapshot](fixtures/cli/exports_defaults/early.mjs)
would change `undefined` to zero. Both unsafe layouts must refuse.

### Next evidence for the browser-free milestone

Use the [packed declaration control](corpus_bindings_test.mjs) for [R](#stage-r).
Keep the [isolated writer](debug/KNOWN_CASES.md) and
[top-level `try` layouts](FEATURE_LADDER.md#safe-layouts-still-to-certify)
as separate migration cases. A safe refusal is a coverage gap.

For the full bundles, distinguish behavior from ownership:

- **Realm assumptions.** Keep the [harness flags](../integration/library_splits/library_split_test.mjs)
  with each result. In addition to stable ECMAScript intrinsics,
  [SemVer](../integration/library_splits/entry_graph.mjs) assumes native
  `Object.freeze` and `typeof process === "undefined"`.
  [Zod](../integration/library_splits/zod/MULTIFILE_LAYOUT.md#verification)
  requires the ECMAScript global promise, native freeze, a Node error realm,
  string compilation, no `navigator` and fresh Zod globals. With only the
  ECMAScript promise its reference startup stopped at `Error.captureStackTrace`.
- **Prior measurements.** The [Zod audit](../integration/library_splits/zod/MULTIFILE_LAYOUT.md#ownership-on-this-pin)
  mapped 1,068 units to 95 distribution files and identified two bundler helpers.
  The [colord split](../integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles)
  groups 31 bindings by hand. Those groups do not establish source file boundaries.
  There is no common recovery percentage across these measurements.
- **Recovery.** For each pin, report requested versus realized implementations
  and whole source files against the contributing files in this bundle.
  Separate unrequested code, catchall units, generated glue, forwarding exports
  and refused claims. Count a source file only when its surviving implementation
  is in the intended owner. Keep measurements separate from consumer assertions.

### Reducing the cost of the next split

At [D](#stage-d), check that shared [export lookup](Operations/GraphTrace.lean)
keeps uniqueness and startup premises and shared [parsing](../EsmSplit/ModuleFiles.lean)
still checks import writes and bytes on a fresh read.

Compare revisions with the same bundle, YAML and premises for each
accepted or refused case. Compare wall time and peak memory with the
[measured baseline](../integration/library_splits/PLAIN_COST.md).
Profile before changing the checker. Preserve the first refusal, emitted
files and proof strength. Distinguish a selector miss, an impossible order,
missing evidence, unsupported execution, exhausted resources and a readback
failure. A refusal alone does not show that the reshuffle changes behavior.

## Test inputs

Run the focused examples from the repository root, then run the
[whole-bundle commands](../integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles).

```sh
p=//devinfra/js/debundle/lean/operations
bbr test "$p":corpus_{literals,declarations,captures,abrupt,exports}_test \
  "$p":{division_pair,certified_startup,materialize_publication}_test
```

Record the assumptions for each run. The [shared library harness](../integration/library_splits/library_split_test.mjs)
and [replay helper](../integration/library_splits/operations_ladder/replay.mjs)
normally enable renaming. Zod, [colord](../integration/library_splits/colord/colord_test.mjs)
and [D3 Polygon](../integration/library_splits/d3_polygon/polygon_test.mjs) turn it off.
Keep these existing workloads unchanged. Distinguish stable
intrinsic promises from a [standalone realm](README.md#standalone-ecmascript-deployment)
with writable globals.

## Small specs

Use [standalone synthetic sources](../../AGENTS.md#testing). A package
failure needs its own independent example. Keep the original library
workload intact. Compare [language behavior](../model/README.md#test262-execution)
against native execution when a failure might come from the model.

### CLI corpus migration

Keep the source, JS file list and handwritten specs in
`fixtures/cli/<group>_<case>/`. Use [runSpec](cli_fixture.mjs) in
`corpus_<group>_test.mjs`. Check emitted declarations where placement matters
and compare public observations against the source. For partial results,
account for every retained and refused request. For a refusal check the
broad category and absence of output. Keep unit numbers, proof constructors
and exact diagnostics out of these tests. Put proof invariants in Lean.

## Checking an authored move

For `A; B; C`, suppose the YAML assigns A and C to one module and B to
another. Keep that assignment. If loading the modules changes execution
order, prove the exchange or refuse. For example, three independent
literal initializers may commute. Three writes that must remain in
source order cannot run in that order in two synchronous module bodies.
Report the conflict so the author can revise the spec.

In the current CLI the [batch planner](Operations/Graph.lean) infers binding and effect edges
from selected units. The CLI spelling `phases` requires exact current order.
[Import derivation](Operations/Resolved.lean) prefers that order but keeps a
checked exchange when [interleaved owners](selector_resolution_test.mjs)
cannot preserve it. The [continuation test](batch_move_test.mjs) keeps
`import.meta.url` at its original module and routes both static importers
through the final effect. A continuation still needs a reachable static
importer with a request list the planner can extend.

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

## Algorithm and proof architecture

<a id="checking-a-changed-order"></a>
<a id="what-the-top-level-theorem-should-say"></a>
<a id="which-bounds-matter"></a>
<a id="one-machine-and-one-schedule"></a>

Use the [stage gates](#current-priorities) for current work. The earlier
[exchange arguments](https://github.com/agentydragon/ducktape/blob/afe810567a3cca581fe8d9ad31c82e32fd3432b1/devinfra/js/debundle/lean/operations/PLAN.md#checking-a-changed-order),
[theorem proposals](https://github.com/agentydragon/ducktape/blob/afe810567a3cca581fe8d9ad31c82e32fd3432b1/devinfra/js/debundle/lean/operations/PLAN.md#what-the-top-level-theorem-should-say),
[bounds](https://github.com/agentydragon/ducktape/blob/afe810567a3cca581fe8d9ad31c82e32fd3432b1/devinfra/js/debundle/lean/operations/PLAN.md#which-bounds-matter)
and [machine migration notes](https://github.com/agentydragon/ducktape/blob/afe810567a3cca581fe8d9ad31c82e32fd3432b1/devinfra/js/debundle/lean/operations/PLAN.md#one-machine-and-one-schedule)
document the reasoning behind earlier checks.

## Closing the acceptance gaps

Use the [acceptance audit](../../docs/acceptance_gaps.md) to find prior
counterexamples and their IDs. Verify the current strict path for each
applicable case. Close a discrepancy with a failing example, a nearby
valid control and the fixing revision. Check the requested bindings and
the emitted files independently of the verdict. [Guard checks](certified_startup_test.mjs)
include temporary writes and writable neighbors.

### Package regressions

Rerun the [complete inputs](#test-inputs) after a model change. Keep the
public behavior check in the library workload. Isolate a missing operation
in a [small spec](#small-specs). For example, keep Zod's `parse` and
`safeParse` results separate from the observations used to admit its
startup world. Preserve the ordering of registration calls. A getter
can defer a read, while a factory taking the constructor as an argument
needs it immediately.

## Deferred work

Keep browser and Node APIs, debug hooks, reflection, dispatch by name,
`eval`, dynamic loading and arbitrary client interaction outside the plain
library milestone. Node serves as the test harness. Report any workload
that needs extra host premises separately. Two known examples show why these
limits matter.

- [Dispatch by name](examples/name_dispatch/). Moving `invoice`
  keeps the initial status at 200. Renaming it to `handleInvoice` makes
  `dispatch("invoice")` return 404 even during startup. The CLI reports
  the rename. A guarantee for the original spelling would need to preserve
  the observed name or rule out that rename. Proving more calls under a
  [shared spelling](../SPEC.md#acceptance) would still miss this.
- [Fresh imports](examples/fresh_imports/). A test runner imports
  `entry.mjs?test=a` and `entry.mjs?test=b` in Node. Appending in order
  A, B, A returns lengths `[1, 1, 2]` before the split and `[1, 2, 3]`
  after it. Both entries now import the same state module. Supporting
  this isolation scheme requires preserving [module instances](../docs/import_guarantees.md#deployment-realization)
  across loads or restricting the allowed entry URLs.

### Lodash publication gates

The [full Lodash workload](../integration/library_splits/lodash/README.md)
inspects native function source. The [earlier conditional result](../../docs/acceptance_gaps.md#lodash-startup)
also used a finite clock trace. Keep preview recovery separate. For strict
publication, justify the source text for the actual live receiver and
realm, including any staged edits. Justify any clock assumptions and
call order or prove the result for every permitted trace. A proxy can
change the observations. Require the unchanged full split to pass the
[publication gates](#publication-gates) and compare the public entry.

## Research: client-interaction equivalence

Start from the installed programs and the common state after certified
startup and its job drain. Try to reuse exact equality before introducing
a more general relation between heaps. Each step is a separate research
question. Stop at the last proved claim if the next one needs substantial
new machinery.

1. **One export read.** [Strict readback](Operations/GraphTrace.lean)
   already transports an observation before the job drain given a checked
   link on each side and an unambiguous source namespace. For a later
   read, use the common post-drain state and the same live address.
2. **One call.** [Transfer a successful modeled call](VERIFICATION_ROADMAP.md#what-can-be-removed)
   by lookup and state equality at the certified world and bound. To
   advertise a call result, identify the function, receiver, arguments and
   budget and obtain the source execution. Account for throws separately.
3. **Repeated calls.** Use the successor state for a second call, such as
   a read after a write. Generalize to finite sequences only once each
   step reestablishes the premises for the next.
4. **Interaction.** Add queued work, retained callbacks and reentry one
   at a time. A callback during initialization needs evidence from the
   interrupted prefix. The final startup state alone cannot supply it.

Before extending a guarantee, state its assumptions, connect the proof
to installed output and test a nearby observable difference. Rerun the
affected library splits and record the cost and any loss of coverage.
Decide separately whether to offer that guarantee.

### Long-term question: arbitrary clients

[D1 in the design review](../plans/design_review.md#d-proof) asks for the
following stronger result.

For every admissible environment, match the interaction trace in both directions. At each request, match the operation, receiver, arguments and observable identities. For **every** permitted reply, relate the continuations, including exceptions, callbacks and reentry. Match normal completion and uncaught throws, including their observable values, effects and live public bindings. Cover finite prefixes of ongoing interactions without assuming termination.

A model gap or unanswered request on any reachable branch blocks this claim. Matching stops, equal fuel exhaustion and a single successful replay cannot discharge it. For example, change a return to a throw only when a host query answers false. The checker must refuse even if the recording always answers true.

Carry the result through [graph checking](Operations/Graph.lean) and the
[linked schedule](Operations/Schedule.lean) for batches and accepted subsets.
Use the final accepted spelling map on both sides, as required by
[SPEC](../SPEC.md#acceptance). Individual moves also use the graph route
([#24453](https://github.com/agentydragon/ducktape/pull/24453)).

### Reflection under a shared presentation (proposal)

Apply the [renamed spellings decision](../SPEC.md#acceptance). Keep binding
identities, callable origins and logical call sites stable across moves.
[Preserves](../EsmSplit/CoreJS/ThrowEquivalent.lean) uses one
[Display](../EsmSplit/CoreJS/ObjectModel.lean) for both runs. Prove the
same relation for **every admissible presentation shared by both runs**.
It supplies binding-derived names and error spellings, exact callable text
by proven origin, and locations and labels for logical frames. The host
policy renders the actual frame sequence, including truncation.

TODO: Revisit `registry[Editor.name] = Editor` if an input depends on the
original spelling, for example through a lookup by a fixed string. A rename
can change that key under the [shared presentation contract](../SPEC.md#acceptance).
Defer special handling until we have a concrete example from a minified bundle.

For example, rename the outer `x` to `count`:

```js
const x = 7;
function read() {
  return x + ((x) => x)(0); // x
}
if (String(read).includes("return x")) throw 1;
```

The original throws. The respelled input and emitted code should both
take the other branch. Check that only the captured reference changes
inside `read`; the shadow and comment stay intact.

Derive allowed edits from resolved bindings and input spans. Reparse the
emitted files and verify spellings, exact UTF-16 slices and frame locations
against the accepted edits and layout. Reject arbitrary replacement text
or lookup tables. Source maps alone cannot prove origin. Instantiating the
theorem with this verified output presentation would relate the emitted
JavaScript to the input under that same presentation and host policy.
Matching the original observations requires realizing the original
presentation or proving the differences cannot affect behavior.

[SharedPresentation](Operations/SharedPresentation.lean) proves a test-only
case for one ordinary function declaration in a fully decoded, ordered graph.
It derives the final text from the accepted edits and checks the identifier
and exact slice in the reread file. Both installations use the final display.
For reflection after machine startup, the saved placement must certify
the machine checkpoint at the requested fuel. A separate
[recursive comparison](Operations/RecursiveSharedPresentation.lean) allows
a helper to inspect source during startup in any world at any fuel.
Either path uses one completed or throwing source run with no pending jobs
to witness both reads on the live export. The [Node control](shared_presentation_test.mjs)
checks a shadowed parameter, a branch on source text and a thrown TypeError.
The stack label is a Node observation only.

The dispatcher handles a returned call one helper below a const initializer.
Extend this to more call sites, getters and multiple origins. Only the live intrinsic
and a receiver of proven origin justify a source lookup. Keep native,
opaque and host callables under their own contracts. Branches and key
lookups must use the actual strings. The [opt-in reporter](README.md#diagnostic-frames-after-a-split)
only translates selected frames. Extend the [stack tests](stack_presentation_test.mjs)
to check key collisions, a branch on the line number and an added or missing
frame that relabeling cannot repair.

## Deployment-level evidence

For later deployment work, connect the checked graph to the [public client contract](../docs/import_guarantees.md). Pin served bytes, entry URLs, resolution and loader assumptions. Exercise a lazy factory at startup, first request and repeat request. Check the order of effects, result identity, caching and shared errors across [cycles](../docs/import_cycles.md).

<a id="status-2026-12-06"></a>

**Worker URLs.** Keep the worker URL check and its readers together until a move preserves which URL they observe. A promise about a particular caller’s argument would hide the change. Keep Excalidraw’s first `utils` and `Scene` loader calls in their chunk.

## Follow-up work

Choose follow-ups from the [current priorities](#current-priorities).
For large graphs, profile accepted and refused requests before caching
more results. Related design notes cover [function facts](plans/proven_function_facts.md),
[initializer rules](plans/setup_time_initializers.md),
[binding identities](plans/binding_identities.md),
[schedule cost](plans/schedule_check_scaling.md) and
[selector performance](plans/lean_pipeline_performance_2026_12_06.md).

## Historical plans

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
