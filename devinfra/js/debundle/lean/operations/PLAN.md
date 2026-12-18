# Operations CLI plan

## Current priorities

**Can the checker safely publish the author's exact split of an ordinary
minified JavaScript library?** Start with a static module graph, unambiguous
handwritten YAML and `--renames=off`. Keep the requested owners and import
lists fixed. [Placement search](../../SPEC.md#placement-planning-is-out-of-scope)
and [host features](#deferred-work) are outside this milestone.

**Status.** The [integrated run](ENGINEERING_LOG.md#2026-12-17-strict-splits-and-the-isolated-writer)
passed 75 targets, including nine complete libraries. A separate review
still found a safe split the checker refuses: moving only the writer of
an initialized `const`. The [exit criteria](#exit-criteria) remain open.

1. **Find incorrect acceptances first.** Compare the same public reads, calls,
   writes and exceptions in Node on the original and emitted entries. Check
   that the requested files contain the implementations. Treat a mismatch
   after strict acceptance as a blocker. Isolate the first difference in an
   [independent reproducer](../../docs/bug_reproductions.md).
2. **Build up from simple effects.** Extend the [feature ladder](FEATURE_LADDER.md)
   from literals and declaration order through arithmetic, mutation, calls,
   captures, abrupt exits and [live exports](corpus_exports_test.mjs). Vary one
   placement on the same source. Keep a safe layout and a nearby unsafe one
   wherever changing the order or binding changes behavior.
3. **Recover safe splits.** Prove the missing rule on the linked inputs for
   each [open layout](FEATURE_LADDER.md#safe-layouts-still-to-certify).
   Rerun the original YAML. Never make refusal of a safe request a passing test.
4. **Measure recovery.** Compare each of the nine splits with its
   [intended source layout](../integration/library_splits/COMPLEXITY_LADDER.md#library-standard).
   A consumer can pass even if the entry still owns the implementation.
5. **Support these checks.** Follow the [verification roadmap](VERIFICATION_ROADMAP.md)
   from authored requests to published files. Simplify [duplicated proofs](PROOF_INVENTORY.md)
   at their production callers. [Measure cost](../integration/library_splits/PLAIN_COST.md)
   and explain the first failed check without weakening publication.

### Exit criteria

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

Track the safe requests separately:

- **Isolated writer.** Move only `write` from `const initial = 1; function write() { initial = 3; }`.
  After initialization the call must still throw `TypeError` and leave `initial` at 1.
  [Moving both together](corpus_bindings_test.mjs) does not exercise a write to an import.
- **Declaration selectors.** In [bindings_owners](fixtures/cli/bindings_owners/),
  make `structural.yaml` select the two declarators in `entry.mjs` as it
  does in `unpacked.mjs`. Check both owners and both exports on the entry.
- **Top-level `try`.** Move the whole block in `bindings_owners/block.mjs`
  with `one.yaml`. Check that both bindings move. In [bindings_hoist](fixtures/cli/bindings_hoist/),
  run `entry.mjs` with both `config.yaml` and `together.yaml`. After replacement
  the lazy reader must see the new value and the eager snapshot must stay fixed.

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

- Reuse `EntryExports.lookup_eq_of_perm` in [certified observations](Operations/GraphTrace.lean)
  and [selector bindings](Operations/SelectorBindings.lean). Keep the
  [uniqueness and startup premises](VERIFICATION_ROADMAP.md#what-can-be-removed).
- Share native parsing and constructor offset selection between `loadModule`
  and `compareDirectory` in [ModuleFiles](../EsmSplit/ModuleFiles.lean).
  Preserve import-write checks, byte comparison and a fresh read from disk.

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

The [batch planner](Operations/Graph.lean) infers binding and effect edges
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

Use a [sound, deliberately incomplete checker](../../SPEC.md#goal-verified-debundling-of-real-bundles).
[Placement planning is out of scope](../../SPEC.md#placement-planning-is-out-of-scope).
The author supplies the partition. Distinguish a selector error from an
unsafe move and from a move the checker cannot prove. See the
[contract](../SPEC.md) for today's guarantees and the
[engineering log](ENGINEERING_LOG.md) for measurements and failed approaches.

Choose the proof structure that makes the end-to-end claim simplest.
For example, two modules in an import cycle may need to move together.
Compare the two complete linked graphs if neither intermediate graph
would be valid. Where a sequence of local exchanges is easier, prove
each exchange in the state established by its predecessors. The existing
operation log is an interface, not a required internal representation.

1. **Index the original.** Give each executable unit a stable ID, source
   span, original position and normalized CoreJS. Index declaration IDs,
   scopes and the target of every use, including nested captures. Keep
   spellings and original tokens separately. Resolve [selectors](Operations/SelectorResolution.lean)
   against that index. Refuse ambiguity.
2. **Freeze intent.** Record unit → owner, declaration → spelling, public
   names, pinned sites and manual request order. Apply the default policy
   only to unclaimed units. Account for every request on retries. Check
   [coverage](Operations/SelectorCoverage.lean) against the original even
   for partial results. Allow noncontiguous owners.
3. **Check the fixed graph.** Honor authored import lists. Where the
   format allows omission, keep derivation simple and deterministic.
   Ask for explicit import lists when deriving them would require
   search. Never feed proof outcomes back into selector resolution.
   Replay [actual entry traversal](../EsmSplit/ModuleOrder.lean) for each
   promised entry. A topological sort misses cycle-dependent early reads. Three
   observable appends owned A, B, A cannot interleave two synchronous
   module bodies. Report the conflicting spans; if two appends instead
   commute, the same partition may work.
4. **Link and certify.** Resolve imports and re-exports to the provider's
   live cell. A copied value has its own binding. Preserve instantiation,
   write permissions, hoists, lexical initialization and closure captures.
   Match each linked occurrence once. Identical code under equivalent
   environments, state and module context can use congruence, even if its
   effects are hard to predict. Keep the same units on each side of an
   unknown call: moving a write across it can change a callback. Require
   [evidence for changed order](#checking-a-changed-order).
5. **Publish.** Stage, parse again, check physical spellings and resolve
   uses afresh. Map decoded identities back to the source. Check owners,
   public aliases, scopes, ordered requests and the installed program.
   Compose [graph](Operations/GraphRealization.lean) and
   [selector realization](Operations/SelectorRealization.lean) with the
   behavioral evidence and [startup transfer](Operations/StartupTransfer.lean)
   before publishing. Report retained and excluded claims, assumptions,
   actual proof strength and covered entries.

### Checking a changed order

Use the [suspending machine](../EsmSplit/CoreJS/Machine.lean) as the single
semantics. Build evidence recursively. Each expression consumes facts
about the input state and returns possible values, effects and post-states
by exit. Sequence normal paths, carry abrupt exits through, and at joins
retain only facts guaranteed on every incoming path. Unknown effects
invalidate affected facts. An imprecise summary can force a barrier; a
model stop cannot witness completed startup.

For example, `(Math.E + 1) / Math.PI` needs two descriptor reads and two
primitive operations. Validate the reached binding and property, including
intervening mutations. Respect evaluation order, conversion and binary64
semantics. String addition can use the same binary rule. Adding `.split("a")`
requires more: save the callee and receiver before arguments, check live
method and `Symbol.split` dispatch, coercions, abrupt exits and fresh
allocation. Keep such calls ordered until their effects are proved.
Proving a closure's captures at creation does not require proving its body
pure. Calling it requires facts about the current captured cells.

Start with total declarations. A **frame** says which facts must remain
true for a step to keep the same result. Record read cells, destination,
value provenance, required heap and host facts, and a threshold. Prove for
every admitted world, display, fuel and state satisfying the frame:

```text
execute unit in its region =
  fuel exhausted                                      below threshold
  normal with only destination written, region reset  otherwise
```

Include destination liveness when required. Two writes to distinct
destinations with no cross-reads commute if each preserves the other's
frame. With the machine's per-unit budget, below the larger threshold
either order exhausts. Otherwise the assignments commute. Apply the lemma
at the reached state after any common prefix; prefix failure propagates
unchanged. Bind the common suffix once. Do not extend the argument to
throws, suspension, allocation or divergence without accounting for their
observable effects.

For a segment of stable summaries, index occurrences by candidate position.
Scan source accesses per resolved location. Require reads and writes to
follow the last writer in candidate order. A write must also follow the
greatest reader position since that writer. Check all of a row's accesses
before updating; a write clears the readers. Unresolved aliases must
overlap conservatively or block motion. Prove the scan preserves every
conflicting pair by transitivity. Inductively move the next candidate
occurrence across independent predecessors, transporting their frames.
Use swaps in the proof without materializing one per inversion. Check
barriers and segment membership separately.

### What the top-level theorem should say

For every successful certified publication, the decoded output realizes
the retained intent **and** has the same observable behavior as the source
under the stated contract and accepted naming policy. Parameterize the
claim by permitted entries, worlds, observations and client actions.
The practical milestone covers placement, synchronous equivalence and
normal startup. The stronger [interaction theorem](#research-client-interaction-equivalence)
is a research objective. The following state relation describes that goal.

Use a relation between states rooted at public live bindings, pending
jobs, the continuations and values the client can reach. Preserve sharing
and identity via a growing correspondence between addresses. Permit
different private allocations only while neither side can observe them;
an escaping closure can make a cell observable. Exact state equality is
a sufficient special case. Require progress across internal steps so a
diverging run cannot match a terminating one by stuttering forever.

For each related pair, let either machine take an observable step. The
other must reach the same observation after finitely many internal steps,
and the successors must be related. At a request, require this for every
admissible reply. At an exit, compare the completion and retain the
relation for later client actions. A simulation needs a progress argument
for internal steps as well. An unsupported operation is a failed proof
obligation, never an exit or an empty set of behaviors.

The Lean claim concerns the decoded CoreJS programs. State separately why
the parser and lowering, the modeled ECMAScript operations, the loader,
the host premises and the files served to the client correspond to that
claim. A proof audit alone cannot establish those correspondences.

Keep the [strict startup gate](#publication-gates) while developing this
relation. Equality of two stopped runs does not establish completion.
Neither a successful replay on one input nor tests of later API calls
establish equivalence for all clients.

### Which bounds matter

Treat machine fuel as a proof device unless the caller can observe it.
For a fixed admitted world, display and finite interaction, let each
program reach its next observation at its own bound. Match the observations
in both directions. The bound can depend on the input and the replies.
There need be no uniform cutoff for all inputs or for an ongoing client.

- **Closed runs.** [Ends and fuel_mono](../EsmSplit/CoreJS/SuspendingFuel.lean)
  say that a non-fuel result persists at every larger bound. Given two such
  witnesses, their maximum suffices to compare the results. The
  [four- and seven-tick programs](../SuspendingEquivalenceTest.lean)
  agree at completion but fail equality at four. Use
  [Evidence.ends](Operations/OrderedExecution.lean) when the ordered
  schedules agree from two ticks on. A timeout supplies no witness.
- **Interaction.** Compare the next request or exit and its visible state.
  Let each side take finitely many internal steps to get there. An
  unmatched write, a different retained callback or divergence before a
  required reply is a failure even if a sampled final value agrees.
  Matching only endings can miss the entire history of a running client.
- **Exact clients.** The current [publication contract](../SPEC.md)
  promises equality at every evaluator bound for `all-outcomes`.
  Keep that promise and the separate normal startup check. An open
  dispatcher taking the remaining budget can even return it as a value.
  Prove exact transfer there or prove the caller cannot distinguish the
  budgets before using a weaker relation.

For each replacement, identify the caller and the observation it needs
first. A discrepancy at low fuel refutes an exact claim. For an ordinary
client, follow both executions far enough to find the first observable
difference or prove the next matching step. Preserve existing stronger
results as sufficient conditions.

### One machine and one schedule

Use one linked schedule for layout, diagnostics and startup. Replace
duplicated derivations in the [proof inventory](PROOF_INVENTORY.md)
at the callers that need them. Keep the [dependency counts](ENGINEERING_LOG.md#2026-12-17-counting-evaluator-dependencies)
and [scheduler retirement history](ENGINEERING_LOG.md#2026-12-17-retiring-corejsschedule)
in the log. Removing the recursive evaluator supports the milestone.
A library split can meet the [exit criteria](#exit-criteria) before that
migration finishes.

- **Ordered schedules.** [Ordered placement](Operations/OrderedPlacement.lean)
  checks active units and captured cells. Check the full schedules for
  emptiness too. Two filtered lists can both be empty even when the
  [first machine tick](ENGINEERING_LOG.md#2026-12-17-the-first-machine-tick)
  differs. A result from two ticks onward cannot justify an exact claim
  at every bound. See [registration at two ticks](ENGINEERING_LOG.md#2026-12-17-registration-at-two-ticks)
  and [a dispatcher that observes fuel](ENGINEERING_LOG.md#2026-12-17-a-dispatcher-can-observe-its-remaining-fuel).
- **Exchanges.** A [saved script](Operations/Schedule.lean) identifies
  the swaps. Prove each one at the reached prefix and transport the
  unchanged suffix. After suspension include pending activations and
  jobs in the state. Propagate throws, stops and exhaustion. Check the
  resolved cells for aliasing, including [self-reads](Operations/EffectBridgeTest.lean).
  A throw can expose a reordered private write through a retained root.
- **Startup.** Reuse [machine evidence](Operations/MachineSchedule.lean)
  at the source run's world, display and budget. Otherwise prove the
  [transfer](Operations/StartupTransfer.lean) at that budget or refuse.
  Tie each export read to the installed cell at the [checkpoint before jobs](Operations/GraphReadbackTrace.lean).
  Keep the separate proof through the drain. A [queued initializer](Operations/InitializerOutputTest.lean)
  can retain a binding even if a helper row disappears.
- **Removal.** Check the [build guards](BUILD.bazel) on production imports,
  including `operations_main_no_recursive_schedules_test` and
  `operations_machine_schedule_no_eval_test`. Trace remaining dependencies
  through layout, tests and audits. Require the replacement proof at
  its production caller, rerun the axiom audits and check both outcomes
  of the affected CLI cases alongside the full libraries.

**Share rules by language operation.** Evaluate references, arguments and
conversions in order. Use the actual closure and body to derive the effects
of a known function. Account for [function entry](ENGINEERING_LOG.md#2026-12-17-where-the-remaining-work-joins)
even if the body ignores the arguments object. Share the machine steps
while keeping the conclusions explicit. Scope agreement, stability under
a peer write and confinement to an allocation region have different premises.

For example, [EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew)
checks the callee, `newTarget` and arguments before
[Construct](https://tc39.es/ecma262/#sec-construct). Reuse the
[construction proof](Operations/MachineConstruction.lean) for direct
calls and factories, accounting for parameter cells. Prove each constructor's
allocation law and stability under writes in the other region before using
[commutation](Operations/MachineReduction.lean). Check mixed pairs in both
orders. Distinguish the two holes of `new Array(2)` from the one element of
`new Array("2")`. Try a replaced constructor, a peer-dependent argument,
effectful coercion and an invalid length. Spreading an array also requires
evidence about the live iterator.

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
