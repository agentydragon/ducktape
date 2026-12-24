# Validating a fixed JavaScript split

Can we move a balance and its writer into a dependency? The entry may
still read the same live binding, yet see **15 instead of 10** if the
dependency now runs the write before a snapshot. Answer two questions:
does the whole layout link the same operations to the same cells, and
does the resulting execution order preserve every required dependency?

**One machine, one layout.** Use the suspending machine for every consumer.
Keep [later calls](#after-drain) separate from startup.
Resolve the authored request lists once and check their binding and effect obligations.
Compare the complete linked schedules by occurrence. Align completed
prefixes, then split at closed cuts in target order. Scan binding effects
for conflicts and require local proofs for unresolved crossings. Require
separate evidence of normal startup and of the files actually installed.
[SPEC](SPEC.md) sets the contract. The [migration](#migration) and
[plan](PLAN.md) distinguish missing implementation from existing proofs.

## Contract

Start with one captured static entry, its complete reachable JavaScript,
one authored layout of whole top-level statements, paths and resolution
rules, and explicit realm assumptions. Use strict file output, `--lower-all --renames=off
--host-promise ecmascript`, no exclusions, stand-ins or partial success.
Use the author's names unchanged. Accept tighter pins on order and
phase boundaries. Never split a statement. Record extra premises.
Validate the requested ownership, including interleaved owners. Do not search for a placement,
change requests to make a proof pass, or assume a library is well behaved.

For every such input that passes, return the staged tree and a verdict
identifying the layout, entry, assumptions and evidence for all of:

1. **Realization.** Every executable unit occurs once at its assigned
   implementation owner. Each original module keeps its public names and
   their unique live cells. Check new helper exports against the layout;
   they have no original namespace to equate. The staged files realize the checked graph.
2. **Machine behavior.** For the installed original and reread candidate
   `P,Q`, prove both equations:

   ```text
   ∀ w, HostPromise.Worlds ps w → ∀ d n,
       beforeJobs w d n P = beforeJobs w d n Q
     ∧ Machine.runProgram w d n P = Machine.runProgram w d n Q
   ```

   Fix the advertised premises `ps`. For each linked proof, discharge reads
   only under its effective promises after write filtering. Prove that
   every advertised world satisfies those premises. Use the same display
   and the original bound on both sides, including zero and one. No
   fuel offset, large-bound approximation or successful probe suffices.

3. **Normal startup.** At the final display, exhibit an admitted source
   world and bound with a normal checkpoint **and** normal FIFO drain.
   Transfer both states at those same parameters [through readback](#publication).
   Equality alone permits two identical throws, stops or exhausted runs.

**Current checks.** An intermediate [ordered placement](../checker/Checker/Ordered/Placement.lean)
always preserves order, captures and exports. With certified scopes it
also preserves both machine checkpoints at zero and from two ticks on.
At one tick the full schedules must start alike or both exhaust. [Exact exchanges](../checker/Checker/Schedule.lean) with
a checked family use the same machine checkpoint for schedule and startup
and transfer the full drain at the original budget. A script alone cannot
supply that family. A weaker observation cannot supply the machine family. [Common graph steps](../checker/Checker/Common/Next.lean) now store
the checked machine family directly. A depth verdict supplies neither
machine equation.

The spec defines source correspondence here. Inferring historical ownership
would require independent provenance. Deployment covers the checked static
files and entry under the stated resolver; later calls, other entry
traversals, dynamic loading and browser cache behavior need their own
contracts. A native consumer test samples such behavior.

The proof starts with decoded artifacts. Applying it to JavaScript relies
on input selection, YAML interpretation, parsing, scope annotation, lowering,
CoreJS and host fidelity. Lean's kernel checks proofs; we also rely on the
compiled checker, runtime, file operations and loader. Reusing the frontend
can repeat a mistake. Check public behavior independently in Node. Neither a
trace, a digest nor a serialized graph establishes a premise.

**Fixed layouts.** [FixedLayout.Exact](../checker/Checker/FixedLayoutContract.lean)
starts from two installed programs and their checked links. Equal machine
checkpoints at every common display and budget in each admitted world
give equal program results through the FIFO drain. Its
`SameExports` premise compares the selected entries' public name/address
pairs. A snapshot can start at the same value as a live export and still
refer to a different cell. The [ordered test](../checker/Checker/Ordered/Test/AliasTest.lean)
rejects this substitution. The suspended-call fixture and the separate
[FIFO control](../checker/Checker/Scalar/Test/StartupTest.lean) no longer construct
`FixedLayout.Exact`. [MachineFamily.orderedFor?](../checker/Checker/Machine/BeforeJobs.lean)
requires saved machine evidence and compares the first tick of both
full schedules. It supplies entry export agreement and pre-drain equality
in each admitted world at every common display and bound. [MachineStartup.carry](../checker/Checker/Machine/StartupEvidence.lean)
then transfers the normal source checkpoint and its FIFO drain at the
chosen bound.

A changed linked environment needs a scope proof at the tick being compared.
For example, the [sparse placement](../EsmSplitTest/SparseMetadataTest.lean) adds a second
import name for the same live cell. The logging statement still reads `x`.
`ScopedStmt.exec` uses agreement on that read at the original budget, so
the comparison includes exhaustion as well as completion. An assignment
after `await` has a different obligation: its first tick can save the
whole environment in the frame that will write the reply.
[The suspension control](../checker/Checker/Machine/Scope/Test/StatementsTest.lean)
checks that an unused binding survives in only one of the two frames.

The graph and [retry](../EsmSplitTest/RetrierPendingTest.lean)
fixtures resolve exports through [the linker](../EsmSplit/CoreJS/Modules/CheckedLink.lean)
and compare the cells reached by the machine. Scope and initializer
controls call [the unit matcher](../EsmSplit/CoreJS/Equivalence/UnitMatch.lean)
and [the shape check](../EsmSplit/CoreJS/LocalPivotShape.lean) directly. The [move test](../checker/Checker/Test/MoveTest.lean)
checks the [site lookup](../EsmSplit/CoreJS/CollectionSite.lean) for
`new Map()` before and after mutation in the machine trace.

The [initializer wrapper test](../EsmSplitTest/InitializerCallBodyTest.lean) checks
isolation of the private row and [the actual closure](../EsmSplit/CoreJS/Transformation/Initializer/InitializerClosure.lean)
before running both declarations. Compare the machine result and state
after installing only the private row in the source result. This includes
the receiver, thrown object and arguments handed to an unsupported call.
A different captured cell fails even if the cells hold the same value.

[Linked initializer fixtures](../EsmSplit/CoreJS/Transformation/Initializer/LinkedInitializer.lean)
compare the actual probe runs after clearing the generated row. Their
[readback adapter](../checker/Checker/Initializer/Probe.lean) is test-only. The
retired evaluator's all-world execution theorem does not apply to saved
machine frames. The replacement proves export address agreement in every
linked world, and equality of projected machine results for the probe and
empty display. Both runs must finish or stop at the given bound.
`CheckedInitializer.above` extends that comparison to larger budgets;
[the chain test](../EsmSplitTest/InitializerChainTest.lean) projects two rows in reverse
order and rejects two exhausted runs. Publication still requires
[completed machine startup](../checker/Checker/Initializer/Output.lean).

The [private suffix test](../EsmSplitTest/PrivateFrameTest.lean) checks the captured
bindings of each linked statement via `unitEnvOk`. The
[private prefix test](../EsmSplitTest/PrivatePrefixTest.lean) compares the reached
callee, argument, state and suffix at dispatch. For a numeric argument,
[compare the reached results](../checker/Checker/Machine/PrivateNumeric.lean)
at the actual remaining budgets: `2` and `1 + 1` agree at 100 ticks,
but a different sum and a nested call fail this check.

The [undefined call guard](../EsmSplit/CoreJS/UndefinedCall.lean)
checks a binding call with ordinary variable arguments. With an active
heap region, the machine takes four transitions per argument and ten
more to enter the binding statement, read the callee, dispatch and unwind
the type error. A leading local declaration adds five transitions.
[The field test](../checker/Checker/Test/FieldHelperTest.lean) checks the installed
method and its live `lookup` binding. An argument getter can run before
the type error, so the guard rejects it.

**Strict files.** For ordered layouts, [startup transfer](../checker/Checker/Startup/Transfer.lean)
uses the saved machine witness at the reference bound. In the CLI,
[`publishGraph`](Cli/Main.lean) forces the additional `linkedStart`
check on that pair of probe links before staging. Publication and
`orderedFor?` use [one family constructor](../checker/Checker/Machine/BeforeJobs.lean).
Publication takes witness presence from successful startup; it does not
rebuild the placement or run startup again. A missing first-tick
proof refuses publication even if both programs would finish normally
at the reference bound. Failure to prove agreement need not mean the
first ticks differ. AST-only checks still use the reference bound.
Placement previews keep the stated observation strength.

For a reordered layout, `prepareStartup` shares the saved machine proof
between startup and publication. The checker records
the evidence when it checks the schedule. For instance, moving
`const area = 6 * 7` ahead of `const fee = base + 2` can leave the
assignment outside the changed prefix. [Arithmetic placement](../checker/Checker/Arithmetic/Placement.lean)
checks binary expressions even in that case. It compares the machine
cost and reached state on both sides.

For `var re = /tag/` and `var pair = [0, -1]`, the [literal budget](../checker/Checker/Machine/LiteralBudget.lean)
checks the destination in the state after allocation. The first declaration
completes at four ticks and the second at sixteen. The same value proof
charges [object properties](../checker/Checker/Machine/Object.lean) one tick for a
literal and three for `!0`, in addition to five for the key, write and
continuations. The [boundary test](../checker/Checker/Machine/Test/LiteralBudgetTest.lean)
checks exhaustion one tick earlier and refuses missing or uninitialized
destinations.

For ordinary and deployment output, [`PublishedStartup`](../checker/Checker/Graph/Trace.lean)
retains strict readback, entry
export agreement and equality before jobs on the reinstalled program
for every admitted world, common display and fuel. Normal completion
still needs the witnessed source run and drain at the chosen parameters.
The remaining synchronous layout proof is a deletion target.

The [staged fixture](../checker/Checker/Ordered/Test/MachineTest.lean) used to cover
ordered machine runs only from two ticks onward. The separate layout
audit checked the recursive evaluator. Both now use the ordered machine
family for startup transfer and [agreement at all budgets on the reinstalled program](../checker/Checker/StagedLayout.lean).
The source run must still complete and drain. A checked exchange stores
one [verdict](../checker/Checker/Machine/ExchangePlan.lean): an unconditional
machine family, a family for admitted worlds, or an observation up to a
stop. The verdict determines the strength and the preview evidence.
Only a family can certify every budget. An identity layout retains
program equality once and still checks that entry exports resolve.

The separate [`FixedLayout.published`](../checker/Checker/FixedLayoutPublication.lean)
theorem takes a successful operation log and a supplied checked readback.
The log preserves resolved name/address pairs for each original module
whose exports resolve in the source link. This says nothing about starting
those modules as separate entries.
The readback supplies scanned sites, import-write accounting, placement and
template reinstallation. Equal fuel stops alone cannot certify startup:
the caller supplies normal source execution at `final.startupDisplay`.
The theorem uses the saved checkpoint equality at that world and budget
to recover the candidate states before and after the drain.
This theorem alone does not bind the frozen intent, flags, deployment
paths and bytes to that readback. Changes to source lowering need their
own proof.

### After drain

In the [live counter](../checker/Checker/Test/Fixtures/LiveThrowFixture.lean), `stage` checks
the ordered layout and rereads the staged files. It projects
`PublishedStartup.family` onto the program `q` reinstalled from those
files. At the final display and reference fuel, this transfers the
witnessed normal source run in `World.probe` through the drain to `q`.

Before promotion, `observe` supplies that `StartupAt`, certified output,
both checked links and unique resolved entry exports to
[MachineClient.installed](../checker/Checker/Machine/Client.lean). The common
drained state and identical live lookup give equal results for the same
modeled computation. `sharedSteps` applies this twice: to `pure` to identify
the starting lookup and state, and to the exercise to transfer the source's
successful result and final state. The proof runs no extra clients.

From that source success, `sharedSteps` recovers the held reader and the
distinct live and snapshot addresses. `count` and `alias` resolve to the same
address. At each step, `Reading` shows that a fresh lookup is strictly equal
to the retained reader. Calling it returns the value of both live exports
(0 → 2 → 5 → 9), while the snapshot stays at 0. All three export reads
preserve the state returned by the call.

The state where `write(2)` returns 2 feeds
the next check. Each `writeThenThrow` (5, then 9) throws 7, and its exact
exceptional state feeds the corresponding check. The first of those checks
finishes where the second throwing call starts. The fixture still runs the
disk exercise independently. Later drains and reentry remain outside this case.

### Acorn checkpoint

The [four-file case](https://app.buildbuddy.io/invocation/0559e721-163b-436d-a8a7-3b09473655f0)
uses the actual reinstalled output. It preserves active order and passes
the full first-step check. Its machine proof supplies the checkpoint
equation independently of the CLI. [Stage O](PLAN.md#stage-o) still
needs to retire the recursive interpretation of ordered links in the
proof suite.

In the [three-file variant](PLAN.md#stage-r), location requests only
whitespace. Its units 35–38 move before 29.
In the [full checkpoint test](https://app.buildbuddy.io/invocation/163f09f7-df8f-4476-94dd-b01bac41a517),
`HostPremises.ecmascript.specialize World.probe` satisfies `[.ecmascript]`.
With display `[]` and bound 2542, both programs stop inspecting
`%Object.hasOwn%` at unit 29 with empty queues. The same `Position` cell
contains `undefined` in the source and object `⟨36, 0⟩` in the candidate,
where unit 36 already installed `offset`. That difference refutes the
checkpoint equation. In this world both exhaust fuel at 2541. In the
specialized startup world both return normally at 2542. Neither control repairs the
failed equation or shows a discrepancy in native JavaScript.

## Representation

`Resolved.planSteps` rejects missing or extra member rows before using
ownership ordinals to select bindings. The readback controls exercise
both mismatches alongside a complete placement.

[Graph identities](../checker/Checker/Graph/Identity.lean) distinguish local ordinals
from flattened IDs. [Module intake](../checker/Checker/Graph/Module.lean) reserves
dynamic targets before planning. [Replay](../checker/Checker/Graph/Replay.lean)
proves that skipping refusals produces the same result as applying the
accepted subsequence. The graph-specific preservation proofs instantiate
this result with `GraphState.apply`.

Treat `SourceGraph` and `TargetGraph` as indexed views. Each pass produces
checked facts for the next. Suggested records are logical proof inputs,
not a new wire format.

```text
validate(capture, spec, premises):
    S = index(lower(discover(capture)))
    L = freeze(resolveExact(spec, S))
    T = assemble(S, L)
    P, Q = install(S), install(T)
    pair = checkLinks(P, Q, premises)
    A, B, actions, bridge = align(pair, L)
    effective, admits = filterWrites(pair, premises)
    effects = summarize(A, actions, effective)
    order = scan(A, B, effects)
    checkpoint = compose(pair, bridge, effects.machineLaws, order, admits)
    exact = MachineCheckpoint.transfer(checkpoint)
    run = normalSourceThroughDrain(P, premises, L.display)
    startup = transfer(pair, run, checkpoint)
    return publish(stage(T), L, Q, checkpoint, exact, startup)
```

`P,Q` are installed programs. The checked pair supplies both real links
for each admitted world and display. The bridge connects each side's
ready state and full execution to common actions, including empty lists
and low bounds. Normalized equality alone cannot establish equality of
raw results: require transport back to the installed programs.

**Index and freeze.** Key a unit by original chunk and ordinal. Store
span, syntax, normalized body and source position. Index declarations by
scope and slot, uses by syntax site (including deferred bodies), and
record each reference target or ambient lookup. Keep spelling separate.
Map declaration sites to runtime cells. [Repeated declarations](fixtures/cli/bindings_hoist/repeated.mjs)
can share a `var` cell; count both initializer actions.
Resolve selectors against this original index. Keep the last fixed point
after deferred replay and overlay failures. Decide each group once for
ownership, placement, diagnostics and receipts. Index distinct groups by
the first target’s unit in source order; pins do not compete for units.
Reject ambiguous, missing
or conflicting claims. Build a total unit-to-owner vector, applying the
unassigned policy only to unclaimed units. Freeze spellings, paths, exports, pinned sites, phase constraints and
**every** ordered request list, including empty ones, before validation.

**Resolve one layout.** For the [Acorn split](PLAN.md#stage-r),
the author supplies all four lists. Resolve each specifier once relative
to its importer. A list determines both order and membership. Reject
missing, duplicate, unknown or self targets. Check each named binding and
the importer's own side-effect obligations against that list. Keep extra
bare edges in their authored slots. Moving the last reader of `first` to
`third` can still require the entry to request `first` before `second`;
[transitive reachability](tests/bindings/retained_requests_test.mjs) won't ensure that.

Preserve an explicit row per importer, including [`.declared []`](../request/Request/Operation.lean).
Both module `imports` and `chunk_imports` accept an explicit empty list.
Reject omission separately. For raw operations
check the destination row and every affected existing owner, including
entry, even inside batches. Neither `import_order` nor the planner's
`.exact []` sentinel supplies the missing row. [Resolved.complete](../checker/Checker/Resolved.lean)
requires a request list for every chunk and owner before planning. The planner
and the staged-file check share those typed rows for a single atomic batch.
[PreservesRequests.emitted](../checker/Checker/Selector/Realization.lean) connects the
parsed declarations from before helper expansion to the reparsed files.
Importer rows may be permuted, but the requests within each row must match
in order, including duplicates and empty lists. Neither a prefix
of owners nor a subset of aliases can publish. [CLI tests](tests/selectors/authored_spec_test.mjs) exercise omitted and empty rows,
side-effect edges and exclusions. [Receipt replay](tests/reporting/operation_receipt_test.mjs)
checks that the resulting operations reproduce the emitted tree.
[Coverage](../checker/Checker/Selector/Coverage.lean) requires the published keys
to be a permutation of the distinct requested keys, with no duplicates.
It checks member names and unit ordinals on that same list. The
[omission controls](../checker/Checker/Selector/Test/ReadbackTest.lean) use valid
one-owner layouts against a two-owner spec.

The authored receipt includes `layoutDecisions` once resolution succeeds.
Each chunk reports the effective routing mode, whether it was defaulted,
the catchall target, residual unit ordinals, and private helpers added
after the original selectors ran. Compare `priority` with `owners` and
each module's `emitted` flag to see which priority entries produced files.
`unchangedChunks` lists passive inline policies and empty priorities outside
the authored layout. These declarations do not require a chunk binding.
Module comments require an emitted file. Annotation names must resolve to
one member even when the annotation contains only a note.

The spec reader rejects `split_intervals: true`. A private helper belongs
to its selected owner; a separate file requires a separate selector and row.
Readback checks these original owner records directly.

Before promotion, [checkRequests](../checker/Checker/Selector/Realization.lean)
enumerates authored owner and chunk rows independently of the move log.
For each file it resolves static imports from the staged syntax in order.
Publication requires equality of each list, including bare edges and
empty rows. [Controls](../checker/Checker/Selector/Test/RealizationTest.lean) vary the
entry order between equal literals, omit or add an edge, and insert a
side-effect import into an empty owner row.

Link this graph and check its actual traversal. On failure name the
importer, request slot or missing edge, conflicting occurrences and
the unmet obligation. Never add an edge, reorder requests, split a
phase or try another proof on refusal. The author may revise the input.

**Assemble.** Group units in source order within each owner. Check the
result against the vector, counting each original once. Label generated
glue by the edge and declaration it serves; require a local rule for
each change. Retain unchanged bodies, extract implementations, introduce
only justified import/export boundaries. A re-export alone cannot own a
declaration. These are the Retain, Extract and Boundary obligations in
[PROOF_DESIGN](../PROOF_DESIGN.md). Compose them on the final graph:
two moves may share an edge, even when neither intermediate graph links.

**Install and link both graphs.** Include templates and realm setup.
Instantiate module environments before evaluating bodies. Resolve cyclic
imports and re-exports with the linker; reject unresolved or ambiguous
required exports. Check every original module's public name-to-cell map.
Check shadowing, captures and reference kind at each write or read. An import
forwards a live cell but cannot become an assignment target. Distinguish
a default expression's snapshot from a live default export.
A snapshot needs its own cell and action; alias glue cannot replace it.

```text
visit(m):
    if m entered: return
    mark m entered
    for dependency in orderedRequests[m]: visit(resolve(m, dependency))
    append full linked rows of m in body order
```

Replay [entry traversal](../EsmSplit/ModuleOrder.lean) separately with
fresh marks. In a cycle, entering before descent prevents a second visit;
it does not initialize a lexical binding. Check hoisted functions and
their closure environments, `var` initialized to `undefined`, uninitialized
lexicals, heap identities and regions in the actual linked start states.
Keep [bare requests](tests/bindings/retained_entry_test.mjs) in their required slots
when the last user moves. Reachability alone loses their order.

The [linker](../EsmSplit/CoreJS/Modules/ProgramLink.lean) installs hoisted
functions in statement identity order. Consecutive hoists can alternate
between the entry and generated modules. During one link, keep scope
indices by the first binding address. A module's own declarations come
before its imports. Two scopes can still share a key, so `ScopeIndex.of`
checks the complete ordered bindings before reuse. An empty scope has
its own key. The cache stores addresses only. Each hoist still allocates
its function and writes its binding in the current state.

In an [ordered split](https://app.buildbuddy.io/invocation/d98abbb3-37f8-4939-8a54-754a9c89a8f4)
of 6,144 entry statements, 768 moved functions shared one owner. Keeping
only the last scope index took 130 ms in the execute phase when the moved
hoists were grouped together and 888 ms when they alternated with retained
hoists. With 768 owners the same cases took 328 and 990 ms.
[Profiling the alternating case](https://app.buildbuddy.io/invocation/7ddb25a2-adc8-4fd2-a5ac-743b796f7219)
attributed 826 and 735 ms respectively to linking the candidate.

**Align.** Map each full row to a distinct occurrence ID (unit, phase,
substep). Check that `A,B` permute the same IDs. Choose one common row
per ID. Compare each actual list to those rows **in its own order**
using [SameUnits](../EsmSplit/CoreJS/Equivalence/UnitAgreement.lean): preserve the
ID and statement, receiver, home object and every lookup on `stmt.free`.
Also check region and module context. Preserve the linked start state
under the checked identities for every admitted world and display.

For example, extract `const x = 1` from `const x = 1; const y = 2`.
The new scope can omit `y`, so whole environments differ. The initializer
still targets the same `x` cell. In `const y = 2; const x = y`, losing
or redirecting the lookup of `y` fails alignment even if values match.

Prove each machine execution agrees with its common rows. Agreement
on used names alone cannot
transport an arbitrary machine stack. For example, [OrderedMachine](../checker/Checker/Ordered/Execution.lean)
requires `SameUnits` and `compatible` (equal environments or supported
syntax) for `runTwo` at `n + 2` ticks. For claims at zero or one tick
compare full schedule emptiness and at one also establish `sameStart`
or prove the first transition directly. Ordered placements use `linkedStart`:
after `sameStart`, each nonempty full schedule may independently exhaust its
first tick. For a block, a loop initializer or the binding scope of a
`for…of` source, run the machine’s `enterBlock` at that side’s linked probe
state in the statement region. A successful entry transports to every
world and display: it allocates lexical bindings and initializes hoisted
functions, then exhausts the tick before running the body, initializer or
source expression. A failed entry, such as allocation in a missing region,
supplies no certificate.

Preserve full schedule emptiness and entry overhead. Prove setup and
glue transport at the required bounds; reject unmatched work. Dropping
an apparently inert row requires an exact law. Keep a destructuring
initializer atomic unless a decomposition preserves single evaluation
and earlier writes on abrupt exit. A different
`import.meta.url` cannot be justified by equal syntax.

**Existing test-only alignment.** [AlignedScalarRows](../checker/Checker/AlignedScalarRows.lean)
checks both full schedules against source rows in their respective
orders. After key coverage it prepares a lazy statement check per source
ID. Each side checks `SameUnits` first, including all captured names.
Identical environment objects pass the scope check immediately. Otherwise
the two sides share the test for a supported or inert statement. All
other statements require structurally equal environments, even for names
the statement does not use. `PreparedScope.all_eq` proves that each side
gets the same verdict as `supportedScope`. The first-tick check still
runs separately. Alignment transfers machine results to the linked
checkpoint used by the [scalar schedule](../checker/Checker/Scalar/Schedule.lean).

[The scalar fixture](../checker/Checker/Test/AlignedScalarRowsTest.lean)
changes the order from `0 1 2 3` to `0 2 1 3` and returns 14 on both
sides. Redirecting a read from `a` to `c` keeps the target IDs but gives
21 and fails alignment. `checkpoint` still requires the caller to prove
machine equality across the two orders. The check covers entry exports. Other original modules' exports,
selector realization and physical readback remain separate obligations.

**Inert rows in a cycle.** The [cycle test](../checker/Checker/Test/CyclicEntryRowsTest.lean)
relinks both trees from disk. The scopes of the hoisted functions `lazy`
and `read` differ from their source scopes. `inertScope` proves that
executing the same inert statement ignores this difference at every
machine bound. Keep the row, including its first tick, and check the
whole statement and every free cell. Redirecting the capture of `state`
in `lazy` to the cell for `seed` still fails alignment.

Both orders align with the original occurrences. Neither passes the
full scalar scan. With the state request first, the order is
`0 2 1 3 4` and the scan stops at source row 2 (`lazy`). With helpers
first, the order is `1 0 2 3 4` and it stops at row 1 (the read of
`seed` before initialization). The former succeeds in Node; the latter
throws. Scope agreement gives no permission to move an inert row.
In mixed mode, moving `lazy` over `state` passes and transfers startup.
The helpers-first order still fails: two active rows cross a read barrier.
The [physical cycle test](tests/publication/cyclic_entry_rows_test.mjs) observes files after
rename and reverses the requests in a separate copy. It does not certify
the staged tree before rename.
Run `cyclic_entry_rows_test` and `aligned_scalar_rows_axioms_test`.

## Effects

Summarize in source order. A **known** row carries read and write sets
`R,W` of resolved resources, a guard on incoming state, and a checked
local update law. A **barrier** must keep its order relative to every
other row, even one with empty sets. Use it when the action is identical
but its effects resist analysis. Missing identity evidence fails alignment.

Start with total scalar initializations and updates. Evaluate children
in ECMAScript order. For a reference, use its resolved cell, initialization
state and required permissions. For a binary operation, combine operand
facts and require a proved primitive conversion and result. For assignment,
keep the reference across the right side, then model PutValue. Union
accesses, sequence only normal exits, and keep only guaranteed facts at
joins. Unknown calls invalidate all facts they could change. Include
function entry, captured reads at invocation, getters, conversion hooks,
allocation, host actions and pending jobs or make the row a barrier.
Creating a closure need not execute its body.

**One arithmetic row (test only).** [ArithmeticPlacement.singleton?](../checker/Checker/Arithmetic/Placement.lean)
checks one lexical declaration using the existing prefix checker.
Only a checked budget gives meaning to the [frame](../checker/Checker/Arithmetic/Frame.lean).
An empty operand list alone says nothing about unsupported syntax.

For `const posted = (balance = fee + 5)`, read `fee` and write the
same value to `balance`, then `posted`. Keep the ordered list even when
addresses coincide. Replay requires equal binding records at every
operand and destination. Matching operands alone misses a read-only
assignment target. A changed declaration destination also fails the guard,
even if the declaration could overwrite it. This sufficient condition
does not characterize every safe replay.

The recipe fixes the value before choosing another state. Replay applies
the same writes to that state, restores region zero and preserves cells
outside the writes. The machine run determines the threshold. The transport proof erases. Computing a budget, resolving
addresses and checking binding equality still cost work at runtime.
This law alone proves neither that two rows can cross nor that a schedule
scan has linear cost.

**Arithmetic exchange (test only).** [ArithmeticExchange.comparison](../checker/Checker/Arithmetic/Exchange.lean)
requires two checked singleton budgets at the same reached state.
The scanner's keys must cover each linked operand and destination.
Independence excludes a write by either row to a cell read or written
by the other. Extra keys may prevent an exchange. Neither row may be
a barrier.

Replay each recipe after the other row. The two ordered write lists
commute across rows, including the reset to region zero. This proves
equality of the whole poststate. The machine gives both rows the same
fuel, so the pair needs the larger of its two bounds. Below it both
orders exhaust fuel. `Comparison.machine` applies at
every fuel, world and display from the linked probe state.

In the [test](../checker/Checker/Arithmetic/Test/ExchangeTest.lean), `area = 6 * 7`
can cross `posted = (balance = balance + 5)` once mutable `balance`
holds 10. Before initialization the update throws a reference error;
after a `const` initialization it throws a type error. The footprints
still look independent, but only the area-first order writes 42 before
the throw. Both cases lack a budget for the update.

`forPlan` takes readiness and coverage proofs from the caller. It adds
no runtime pair check and establishes neither premise for a particular
plan. The [common entry](#choosing-one-scan) checks the complete plan in tests.

**Advancing an enabled arithmetic slot (test only).** Record a checked
singleton budget for each slot in source order. The initial state and each
budget's next state give one reference trace. [ArithmeticAdvance](../checker/Checker/Arithmetic/Advance.lean)
tracks a set of completed slots closed under the plan's predecessors.
Each cell has its initial binding record or the record after its last
completed writer in source order.

For every operand and destination of an enabled slot, exactly its earlier
writers have completed. The same coverage proof used for exchange rules
out a writer crossing a conflicting access. A barrier keeps its ordering
and still needs a source budget. [SourceAdvance](../checker/Checker/Source/Advance.lean)
uses the resulting binding agreement to replay the slot, preserve untouched
cells and advance the invariant. This supplies a machine step
without evaluating each candidate schedule. The proof erases; building
the source budgets and the scan's slot table still takes runtime work.

The [control](../checker/Checker/Source/Test/AdvanceTest.lean) moves `posted` before
`area` at a linked cut. Changing just the declaration destination preserves
operand agreement but breaks the replay guard. The update must change
`balance` from 10 to 15 and initialize `posted` to 15. The caller still
owes the source trace and coverage for its actual plan.

[ScalarFrames](../checker/Checker/Scalar/Frames.lean) proves a test-only case for
linked `let` and `const` declarations with primitive literal initializers.
Resolving the name gives an address `(region, index)`. The initializer reads
no cells and updates at most that cell. Its normal exit restores region 0
and preserves every other cell. Both orders use the same machine budget.
Below four ticks they exhaust fuel. At four or more they produce the same
state when the full addresses differ. The schedule retains the
checked machine result for the whole segment.

Lookup alone proves neither that storage exists nor that a write is
permitted. CoreJS initialization updates an existing slot, leaves a missing
slot absent and can overwrite an initialized slot. This law does not justify
a JavaScript assignment: `PutValue` must still check initialization and
writability. The [literal fixture](../checker/Checker/Scalar/Test/FramesTest.lean) uses
index 0 in two regions, then redirects both names to the same cell. In the
latter case the last initializer wins. The [cut fixture](../checker/Checker/Test/SemanticCutTest.lean)
shows why state-dependent actions also need checks after the prefix.

For `var x = seed`, [GuardedSeed](../checker/Checker/GuardedSeed.lean) resolves both
names to full addresses in the row's environment. At each cut enabling the
row, `src` must hold the immutable, initialized seed and `dest` must be
initialized and writable. A single cell cannot satisfy both conditions.
Charge `R = {src, dest}` because the guard depends on the destination's
permissions too, and `W = {dest}`.

Under this guard the machine copies the seed in four ticks. Smaller bounds
exhaust fuel. Success restores region 0 and preserves every other cell. The [fixture](../checker/Checker/Test/GuardedSeedTest.lean)
keeps the same addresses but removes the seed's initial value: the machine
throws `ReferenceError` and leave `x` at 8. Redirecting `x` to the initialized
immutable seed instead throws `TypeError`.

[GuardedSeedPair](../checker/Checker/GuardedSeedPair.lean) exchanges two adjacent
copies when both guards hold at the same cut, the source addresses coincide
and the destinations differ. The rows can use different names for the seed.
Either write preserves the peer's guard: it touches neither the immutable
source nor the peer's destination. The writes commute, so the machine gives
the same result in both orders at every fuel bound. The bound applies per
row: below four ticks the first row exhausts fuel in either order.

After the producer, start the copy suffix at a cut where every copy's
guard holds. Each normal singleton step preserves every
such guard (`GuardedSeedPair.preserveNormal`), so induction covers any
number of completed copies. If a previous copy writes a pending destination,
its old value may change, but the binding stays initialized and writable.
The shared immutable source survives each write. Source readiness is
needed to execute a copy; destination readiness alone does not establish
the seed's value. Two copies targeting the same cell must keep their order
under this rule. The exchange theorem still requires distinct destinations.

In the [pair fixture](../checker/Checker/Test/GuardedSeedPairTest.lean), moving a copy before
seed initialization throws `ReferenceError` without writing either destination.
Making `y` read-only after initialization also breaks the premise: both orders
throw `TypeError`, but only the order starting with `x` updates it.

[LiteralChain](../checker/Checker/LiteralChain.lean) computes the state after a
test-only prefix of linked literal writes. Writes run in order, even to
the same cell. An empty prefix preserves the state at zero fuel. Otherwise
each row needs four machine ticks. Check the copy
guards on the resulting state; recognizing the prefix alone proves no guard.

[IndexedCopySuffix](../checker/Checker/IndexedCopySuffix.lean) lifts the pair law
to a test-only schedule of guarded copies. The caller supplies `Ready` at
the start of the suffix: every row can copy the same immutable seed.
`Keep` is a separate premise. A successful write must preserve every
copy's guard, even when two copies share a destination. The old value
of that destination may change. The scan permits those writes in order
and rejects an inversion.

The [fixture](../checker/Checker/Test/IndexedCopySuffixTest.lean) swaps keys 71 and 3
when the destinations occupy index 0 in different regions. Redirecting
both writes to the same cell rules out the swap. Checked key coverage
transports the machine equality from slots to the
original key lists at every fuel bound. The caller must still establish
the guards after the prefix and align the linked rows.

[LinkedSeedCopies.certify](../checker/Checker/LinkedSeedCopies.lean) establishes the
guards at one specific cut. It links both programs, checks alignment against
the source rows and requires the complete orders `0 1 2` and `0 2 1`. Row 0
must initialize the shared source. Below the producer's fuel threshold
both orders exhaust fuel there. Otherwise its literal write gives the
exact state in which the checker requires an immutable `true` seed and two
distinct, initialized, writable destinations. The pair proof then applies.

The certificate equates machine results before and after the FIFO drain at any common world, display and fuel bound.
Transporting the probe link preserves both binding records for each guard
after this producer. The proof covers this cut only.

`certifyPair` accepts the checked links directly. Given a normal source run,
`Certificate.startup` uses [`MachineStartup.carry`](../checker/Checker/Machine/StartupEvidence.lean)
with the candidate link at the same world, display and bound. It preserves
admission and the states before and after the FIFO drain. In the
[test](../checker/Checker/Test/LinkedSeedCopiesTest.lean), `readOnceWorld` uses a nonempty
display. At fuel 3 both orders exhaust before the drain. At 4 the transferred states both retain the display and
the candidate exports `x` and `y` both read `true`. This fixture queues no jobs.

In the linked fixture,
the seed starts uninitialized and the readers import it under different names.
An import cycle gives order `1 0 2`. The checker rejects that order on
either side before checking the guards. Running the cycle separately shows
that the machine throws `ReferenceError` before either destination changes.
Changing the right reader to `var y = y` in both programs preserves the
expected orders and passes alignment, but the source addresses now differ.

[SeededSchedule.certifyPair](../checker/Checker/SeededSchedule.lean) checks a larger
test-only case. After alignment, both orders must start with the supplied
literal prefix ending at the producer. No row crosses this boundary. The
checker computes the prefix's final state in order and requires the producer
cell to hold an initialized immutable value. It checks every remaining row
for a copy from that address to an initialized writable destination before
scanning the suffix for conflicts. A repeated destination is allowed only
if its writes retain their order.

This order of checks determines the first refusal. In the
[diagnostic test](../checker/Checker/Test/SeededScheduleDiagnosticTest.lean), swapping
writes 13 and 16 to the same binding gives a schedule conflict. If the
last copy also reads a different cell, the guard fails first, even though
both cells contain `true`.

Insufficient fuel stops at the common prefix. Otherwise
`post_linkState` shows that changing the world and display before running
the literal chain gives the same state as changing them afterward. Each
copy therefore sees both binding records checked at the start of the suffix.
The [startup test](../checker/Checker/Test/SeededScheduleTest.lean) keeps rows `7 4`
fixed, rotates `3 6 1` to `1 3 6`, and checks all three exports and a
nonempty display before and after the drain. It still needs a normal source
run: fuel 3 cannot supply one.

For example, suppose `mark` starts at 0 and an opaque call replaces
`f` with a function that throws 7. In `try { f(); mark = 1 } catch (e)
{ observe(e, mark) }`, moving the store ahead of `f()` changes the
observation from `(7, 0)` to `(7, 1)`. Both actions are still after
the opaque call. Keeping its rank does not preserve an old fact about
`f`. Even an identical thrown value can expose a different partial state.

Charge every guard dependency to `R`, including facts used to select
the summary and branches affecting only the fuel threshold. Charge every possible change to `W`. Use common keys for
aliases, conservatively overlapping sets for possible aliases, or a
barrier. For example, two lexical names for one object can mask a write
to a method. Treating a captured method as the entry intrinsic after
that write would change the call. The same issue arises if a proof uses
a numeric operand from one execution while another order could supply an
object with a conversion hook.

**Proof obligation.** Direct a dependency from earlier to later in `A`
for any write/read, read/write or write/write overlap and for every pair
involving a barrier. A cut `D` is a completed set closed under these
predecessors. A row outside `D` is enabled when all its predecessors
belong to `D`. Every ordering requirement must appear in those edges;
use a barrier if the footprint cannot express it. For each runner at
each required world, display and bound, prove:

- The aligned initial state satisfies `I(∅)`. For every cut and state
  satisfying `I(D)`, each enabled known row's guard holds. Each normal
  transition establishes `I(D ∪ {row})`. Record facts by their producer
  (setup or dominating write), kill on possible overwrite, and carry
  them only across proved frames. After a barrier, reestablish facts on
  every normal or resumed path or keep dependent actions opaque.
- For each known row, execution under its guard exhausts below a stable
  threshold and otherwise completes normally, updating only `W` and
  restoring the region. The guard, threshold and written values depend
  only on the declared inputs. Require this law of the actual executor
  with its bound convention; effect sets alone cannot prove it.

A source-only guard is insufficient. In `const b = 1; const a = b`,
moving the read before initialization loses the fact `b = 1` and throws.
Track initialization as a write and the guard as a read. Prove cut
invariance by induction on enabled steps, using conflict order on each
resource to recover its latest producer. This is a theorem about summaries;
the validator need not enumerate cuts.

**BigInt arithmetic.** [Operators](../EsmSplit/CoreJS/Runtime/Operators.lean)
limits result magnitudes to 1,048,576 bits, excluding the sign. A larger
result stops evaluation. A right shift past the magnitude returns the
sign extension directly. Products with a minimum width above the limit
stop before multiplication. Powers use the same checked products.

**Selector conflicts.** Each distinct group claiming the same source unit
gets the shared witness: ordered claimants, ordinal, statement index and
bindings. Register only noncolliding claims for duplicate ownership.
Report duplicate pins alongside other selector errors.

**Deferred anchors.** Partition pending selectors in order against one
snapshot of settled bindings. Replay the ready entries, settle the modified
entities once, then revisit only the waiting entries.

Before trying any candidate, [`makeRows`](../checker/Checker/Selector/Candidates.lean)
checks every fixed and floating pattern for unresolved anchors. This applies
both on initial generation and after replay binds the anchors. A mismatch
can hide a later guard, so validation must precede candidate filtering.
Whole declarations, split units and normalized windows reuse those checked
patterns. Normalization changes only gaps. Direct calls to
[`matchTree`](../selectors/Selector/Match.lean) still validate their input.

**Exact exchange startup.** [Exchange transfer](../checker/Checker/Exchange/Transfer.lean)
projects a family for all budgets from a machine or conditional exchange.
[Startup](../checker/Checker/Startup/Transfer.lean) uses that same family at reference
fuel and for publication. Observation-only exchanges do not have the required
strength. Ordered and initial schedules still check the first tick and entry
exports respectively.

**Selector rows.** Index modules by chunk in declaration order. Each matched
state yields at most one row. Deduplicate complete rows in discovery order;
projecting away free names before reference narrowing can merge distinct matches.

[The selector index](../checker/Checker/Selector/Candidates.lean) records
each feature once per statement and once per matching split unit. Append
positions in source order inside `HashMap.alter` so the map releases the
old array before `push`. Looking it up separately keeps the array shared
and copies the growing list on every append for a common feature.

**Anonymous claims.** [Candidate generation](../checker/Checker/Selector/Candidates.lean)
checks the projected top-level statements before deferring anchors or adding
the gaps that let a window match anywhere in the source. Both exact and
alpha-renamed patterns may have top-level gaps before the target. Reject
a trailing gap so that skipping the implicit trailing search gap always
leaves the target position. After alignment, `claimUnit` checks that this
statement is anonymous and occupies one unit. Only that unit enters the row.

**Prepared chunks.** Project source subjects and match structural templates once.
Private helper expansion extends the pins, reclassifies references and replays
guards against the saved source. Require the original targets, ordinals and
bindings after expansion.

**Incremental replay.** Classify each anchor once. A deferred entry subscribes to
one unresolved export, rereads every anchor when woken, and never replays
twice. Settle a whole wave together, then wake subscribers of all affected
projected components. Include dependencies in both directions: a binding can
constrain another row before itself becoming unresolved.

**Mutable intrinsic reads.** Build host events in linked order, retaining possible realm
receivers across alias copies and assignments. For a local host proof, remove
descriptors written before that row in either schedule. Computed stores can
invalidate every key on that receiver. For the schedule proof, remove the
read of a displaced capture across a potential effect, including grouped
observations. Transport the remaining proof to the original world contract.

**Statement evidence.** Derive each linked binding frame at its incoming facts.
Retain the advance law and a lazy isolation proof with each row.
[Choose the resource keys](../checker/Checker/StaticSegment.lean) before scanning
the permutation. Use cell keys for binding frames alone. In a mixed
interval, use the containing region for **every** read and write. A cell
access then conflicts with a write to its whole region. Keep unsupported
actions as barriers and restart the facts there. If a binding cannot be
lifted to its own region, retain the cell scan with allocation barriers.
Scan the ranks once. On failure compare the composed summaries of the whole
interval. If that refuses too, replay positions local to the interval, extending
a shared checkpoint through the current local prefix. Its facts hold on every
successful run. Calls require
a private reset or retained closure frame; a residual discarded read needs
completed-prefix evidence.

Hoisted function declarations have an ordinary two-transition row after declaration instantiation. RegExp supplies literal, constructor and factory rows; the oriented exchange certificates live in the test-only `Machine.Test.RegExpExchange` module. `Discard.statement` lifts an ordinary expression over a discarded primitive literal, adding three transitions per comma while retaining the exact outcome and continuation. Entry must be ordinary, since `await` can suspend first.

## Validation

`GraphState.replayInvariant` composes the installed baseline, source rows,
host assumptions and accumulated placement through one induction. Keep-going
uses it on the accepted subsequence.

Use distinct IDs and one-based ranks. Keep the ID attaining each maximum
for diagnostics. Default all maxima to zero.

```text
scan(A, B, effects):
    require distinct(A) and distinct(B) and sameIDs(A, B)
    pos = indexByID(B)
    for id in A:
        p = pos[id]
        require barrier < p
        if effects[id] is opaque:
            require prefixMax < p
            barrier = p
        else:
            R, W = effects[id].sets
            for k in R: require writer[k] < p
            for k in W: require writer[k] < p
            for k in W: require readers[k] < p
            for k in R: readers[k] = max(readers[k], p)
            for k in W: writer[k], readers[k] = p, 0
        prefixMax = max(prefixMax, p)
```

**Order lemma.** For every accepted permutation and every source pair
inverted by the target, both actions are known and neither writes what
the other reads or writes. Induct over the source prefix. For each key
the last writer bounds every preceding writer's rank. The maximum of
that writer and all reader ranks since it bounds every touch. A new write
must exceed both, so it can reset the readers. A read need only exceed
the writer. A read-modify-write checks the old state before either update.
The loops use access lists directly. A repeated access is harmless.
A barrier exceeds everything earlier and everything later must exceed it.

**Exchange proof ([E](PLAN.md#stage-e)).** The
[ScheduleFrontier](../checker/Checker/Schedule/Frontier.lean) stores the maximum
rank of any touch alongside the writer rank. On an accepted prefix the
last write outranks every earlier touch. The touch maximum therefore
equals the larger of the last writer rank and the maximum reader rank
since that write (zero for missing bounds). One comparison suffices for
each write, even without resetting the stored maximum.

`validate_sound` proves the order lemma for the supplied lists.
The reference wrapper `validate` checks distinct source IDs, a permutation
and strictly increasing ranks on the supplied target. Sparse positive
ranks suffice. These list checks can be quadratic. The scan alone checks
neither coverage nor rank order. The module checks the
[two-reader counterexample](#rejected-shortcuts), barriers against empty
actions, read-modify-write and duplicate IDs.

**Indexed experiment.** [ScheduleIndex](../checker/Checker/Schedule/Index.lean)
checks two supplied arrays between dense source and target slots. Check
sizes, bounds and both round trips. Separately require unique source
occurrence keys and compare the keys at matched slots. For example,
identity arrays pass the slot checks even when the target swaps the keys
of two identical statements. Sparse keys never size an array.

The source is `range n`, the target is the inverse array in list order
and the rank of source slot `i` is `forward[i] + 1`. The
[importing consumer](../checker/Checker/Schedule/Test/IndexTest.lean) passes permutation
and order proofs to `transferOfScan` without running the reference list
checks. The passes use a constant number of lookups per slot. Total cost
also depends on hashing, key equality and array construction. Tests compare
both wrappers on small permutations with the same ranks. Callers still
owe actual occurrence alignment, sound footprints and the legal exchange
rule below.

**Semantic lemma.** In a legal list, exchanging adjacent `i,j` requires
that `i` is not a predecessor of `j` under any rule. Then both are enabled
at the cut before `i`. Either order leaves the same completed set.
Each preserves the other's guard and inputs. For a common per-row
bound below either threshold both orders exhaust, provided exhaustion
carries no distinguishing state. Otherwise the two disjoint updates
commute on the full state. Require equal pair results at every relevant
bound, including entry costs. If the executor observes remaining fuel
or exposes partial effects, prove equality there or block the exchange.

For example, `MachineExchange.Framed.step` requires equality of the
whole incoming heap. It cannot transport a guard across another
allocation by itself. Keep those rows ordered without a stronger law.

**Composition.** Fix the next target ID, pull it left across its remaining
source predecessors, then recurse on the tail. Every crossing inverts
an original pair. Each intermediate list respects dependencies, so the
cut invariant applies. A common prefix that throws, stops or exhausts
returns the identical exit without executing the pair. Following a
normal prefix apply the semantic lemma and run the same suffix from
equal states, including callbacks and pending jobs. This also handles
an unchanged opaque suffix by congruence. For each runner prove that
every intermediate list is legal and produces the original result. Only
successful steps of the common prefix need to transport the cut
invariant for this swap. Compose with alignment to get
the pre-drain equation. The validator builds neither a swap list nor
the dependency graph.

[ProjectedSuffix](../checker/Checker/Projected/Suffix.lean) splits off consecutive
matching occurrence IDs from the end of the two aligned schedules. The
machine uses the original budget for both the prefix and the tail.
After equal prefix results, the same tail can enqueue a callback and
throw without needing a motion proof. The [test](../checker/Checker/Projected/Test/SuffixTest.lean)
keeps an unchanged enqueue in the prefix when a later pair swaps.
Changing a throw under the same ID still fails full row alignment.

`ScheduleFrontier.transfer` carries any property of the source list to
the target if each adjacent inverted independent pair preserves it at
its current prefix and suffix (`Closed`). The test-only
[ProjectedSchedule.common](../checker/Checker/Projected/Schedule.lean) carries
three facts: each list permutes the source occurrences, respects the
dependency edges and gives the source result. Permutation lets us use
laws restricted to source IDs. [SemanticCut.indexed](../checker/Checker/SemanticCut.lean)
derives enabledness at the current cut from legality and the absence of
an edge from the first row to the second.

The caller supplies a legal source, rules out such edges for inverted
independent pairs and establishes the initial invariant. Supply
[effect laws (E)](PLAN.md#stage-e) for successful prefix steps and equal
pair results at enabled cuts, separately for each runner and bound.
[Alignment (R)](PLAN.md#stage-r) must transport the two real runs to
the same occurrence map and start. Whole scopes need not be equal.

[The machine counterexample](../checker/Checker/Test/SemanticCutTest.lean) shows why
checking pairs only at the initial state is insufficient. In `var y = x & z; var x = 1; var z = 1;`,
the first row commutes with either write in isolation at that state.
After moving the write to `x` first, crossing the write to `z` changes
`y` from 0 to 1. Also, exchanging `throw 7` and `var x = 1 & 1` can
leave different stores on the same throw, or exhaust fuel instead of
throwing. Compare the full outcomes. Run `semantic_cut_test`,
`semantic_cut_axioms_test` and `projected_schedule_axioms_test`.
See also the [writer order tests](../checker/Checker/Test/WriterOrderTest.lean).

An in-module proof missed an import failure: callers could not unfold
`Closed` or `Independent`. Both definitions are now exposed.
[The importing proof](../checker/Checker/Schedule/Test/FrontierTest.lean) uses them
with `transfer` to show that the known writers of each cell retain their
order. `operations_schedule_frontier_axioms_test` audits both modules.

**Scalar caller (test only).** [ScalarSchedule.check](../checker/Checker/Scalar/Schedule.lean)
aligns both links, ranks source occurrences by their actual target order
and validates the literal writes. In full mode every other row is a barrier. Since
independent literal writes commute in every state, the cut invariant is
`True`. The witness supplies machine equality before jobs through
`checkpoint` and through FIFO drain via `exactLayout`. Startup still needs a
normal source run. The caller builds both slot arrays from the actual
occurrence IDs, then reuses the checked key permutation for alignment.
`Witness.project` proves that mapping slots back through their source
keys recovers both row lists selected for the scan. Treating slots
as IDs fails on the [sparse case](../checker/Checker/Scalar/Test/ScheduleTest.lean):
moving occurrence 41 before 1 in `1,41,0` swaps slots 0 and 1. The
wrong lookup sees two literal writes (IDs 0 and 1) and misses the read
of `a` in occurrence 41. The machine throws a reference error.

**Mixed mode (test only).** Start from the same full alignment, including
unique occurrence IDs, their permutation and every capture. Project out
only `Stmt.inert` rows: bare `var`, function declarations and
`.opaque _ [] _ _ (.closures [])`. Reuse the full index only if both
key lists are unchanged. Otherwise check both directions of the projected
index. Scan once using the same literal-write rule and cut proof. Every
remaining unclassified row is a barrier, including a call that queues work.

`Witness.runs` lifts the machine equality back to the full schedules. At zero
ticks the permutation preserves emptiness. At one machine tick compare
the original heads with `sameStart` even if the projection is empty.
A leading pause can give `unknown` where an inert declaration gives
`fuel`. Filtering requires the checked root state and at least two
machine ticks. The proof transports whole results
including abrupt exits and pending jobs. It cannot establish normal
startup without a successful source run and drain at the requested bound.

The [inert controls](../checker/Checker/Test/InertCrossingTest.lean) preserve a throw
of 7 in region 3 and transfer a pending resumption to a constructed
CoreJS target. In the [mixed controls](../checker/Checker/Test/MixedCrossingTest.lean)
two launches leave two jobs and a live value of 0. Reversing just the
launches changes 12 to 21 after drain and must fail the active scan.
Run `inert_crossing_test` and `mixed_crossing_test`.

**Choosing a view (test only).** [CommonValidator.checkView](../checker/Checker/Common/Validator.lean)
aligns the pair once. [LiteralView.choose](../checker/Checker/LiteralView.lean)
classifies the checked source keys and visits their slots in target order.
A nonliteral must stay after every earlier slot and before every later
slot. Try this condition first on the full order and then without inert
slots. Only if both fail does the caller build a guarded summary.

The chosen view gets one frontier scan. Literal views use
`ScalarSchedule.checkPrepared`, including the original-head check in
mixed mode. A guarded view uses the full index. Its producer must supply
machine cuts for the exact plan returned by
[GuardedPlan.scan](../checker/Checker/GuardedPlan.lean), at every fuel bound.
A conflict or a failed proof ends validation. Success gives exact layout
for any host promises and equality before jobs, still without a guarantee
of normal startup.

[CommonValidator.check](../checker/Checker/Common/Entry.lean) makes this choice
for an inspected linked pair. If literal motion cannot cover the
crossings, split off the common suffix of occurrence IDs. Search the
remaining source prefix for the first `const x = f()`, using dense slots
and the aligned lookup. That slot selects the reached-call check.
Otherwise use the arithmetic prefix. Both checks keep the full aligned
schedule. An unsupported call after an arithmetic swap can stay fixed;
changing its row or moving it across the swap still needs validation.

[CommonValidator.checkDetailed](../checker/Checker/Common/Entry.lean) retains the
first failing frontier bound from that scan. The checked inverse table
maps the bound (a one-based target rank) back to the earlier source slot.
Both occurrence keys come from the selected view's source array, even
when the mixed view filters out inert rows. The proof traces the maximum
to a processed row without searching prior rows at runtime.

A blocker certifies distinct keys in inverted target order. A prior writer
blocks a read of the same resource; a prior reader or writer blocks a
write. An opaque summary on either side is a conservative barrier, not
evidence of a change in behavior. The pair need not be the first inversion
in an enumeration or the units named in an earlier motion diagnostic.
Preparation, view selection and proof failures carry only a message.
Erasing the blocker recovers the string verdict and success evidence.

Within the scalar check, compare initial links and entry exports,
check source then target uniqueness and key coverage, compare source
and target rows, then scan conflicts. If another statement also changed
in the early-read case, the row mismatch must surface first.

Both validators provide [ProjectedSchedule.Plan](../checker/Checker/Projected/Schedule.lean)
with the same permutation, rank order and scan evidence. With checked
keys, `ScheduleIndex.agrees` proves their verdicts coincide for the same
footprints and ranks. The indexed path does not run the reference list
decisions. After key coverage succeeds, [alignment](../checker/Checker/AlignedScalarRows.lean)
builds one source row table. Both sides and the effect scan use the same
lookup. The scan still translates each slot through `sourceKeys`.
`indexedRow_eq` recovers the original first-match `rowAt` on every ID,
including duplicate keys and misses. Key coverage still rejects duplicates.

Using the cell index alone falsely rejected the interleaved split:
`b` and `c` both occupy slot 0, in regions 2 and 3 respectively. Use the
full address to derive the conflict key. Equal addresses must always give
equal keys. [The regression](../checker/Checker/Scalar/Test/ScheduleTest.lean) compares
both key choices on those same links. It also rejects a redirected import
during alignment and a read moved before initialization during validation.
Run `scalar_schedule_test` and `scalar_schedule_axioms_test`.

### Closed declarations crossing a guarded subtrace (proposal)

The [arithmetic differential](https://app.buildbuddy.io/invocation/2dc059b3-1913-4caf-8661-fa7e20af83da)
and [capture differential](https://app.buildbuddy.io/invocation/7532a274-698f-4924-adfa-d6d399ccf26a)
record six safe layouts under both supplied retention settings. For each
layout the legacy check gives `all-outcomes`;
the aligned scalar scan gives `conflicting schedule`. Its first missing
premise is a sound effect for a crossed row: `ScalarSchedule.effect` treats
the closed product and the call initializer as barriers. Distinct source
names or matching export samples cannot discharge that premise.

- In [arithmetic_order](fixtures/cli/arithmetic_order/entry.mjs), row 2 is
  `const area = 6 * 7`. From source order `0123456`, `cross.yaml` gives
  `2013456` (first blocked occurrence 2); `independent.yaml` gives
  `0134526` (first blocked 3). In [snapshot.mjs](fixtures/cli/arithmetic_order/snapshot.mjs),
  `snapshot.yaml` gives `012 → 120` (first blocked 1). All keep `before = 10`.
  Keep the read and write to `balance` ordered: `advance.yaml` gives 15
  and `early.yaml` throws. The imported assignment in `split.yaml` fails before motion.
- In [captures_startup](fixtures/cli/captures_startup/README.md), `safe.yaml`
  swaps only marker 3 and call 4 (`01234 → 01243`) for `constant.mjs`,
  `capture.mjs` and `write.mjs`. The writer still gives
  `(calls,snapshot,marker,answer) = (1,0,1,42)`. Moving call 4 across
  snapshot 2 as well (`unsafe.yaml`, `01423`) instead gives `(1,1,1,42)`.
  The literal-returning control can advance over both declarations.
  Resolve its hoisted function and compare the linked prefixes, including
  their budgets and final stores. A function that reads the captured
  `calls` cell does not qualify for this literal rule.

**Transitional exchange interface (two proof stacks).** After alignment, check one summary per
source slot against its linked row and environment. Return a conservative
footprint on full addresses (including cells read by the guard) and a
guarded execution law, or keep the row a barrier. Use these summaries
with the existing index, ranks and frontier once. The consumer builds
[one Plan and two Cuts](../checker/Checker/Projected/Schedule.lean): the same
accepted order, with a separate invariant and pair law for each runner.
For every inverted pair the footprints permit, require:

1. Each row preserves the other's guard in either order. For arithmetic,
   resolve operand and destination cells, initialization, write permissions
   and primitive operations. For a call, include dispatch, arguments,
   captured reads **and writes**, and the frame's allocation and return.
   An unknown callee, alias or effect supplies no such law.
2. From that cut, both orders have equal full results for
   `Machine.runUnits n` at every required world, display and bound.
   Account for the machine fuel thresholds,
   abrupt stores, allocation, restored region and queued jobs. A common
   prefix that fails never reaches the pair. Equal checkpoints suffice
   for the common drain; S still requires a normal source run.

For the first adapter, let the cut invariant identify a checked probe
state `s` such that the actual state is `linkState w d s`, including
mutable captures. Establish it after every enabled normal prefix step.
`Comparison.machine` supplies equality from that state; the existing
[checker](../checker/Checker/Arithmetic/Placement.lean) requires a nested assignment,
so it does not cover the snapshot segment. A product moved before an
uninitialized read or a write to a read-only binding can leave `area`
initialized to 42 instead of uninitialized on the same throw, even when
the addresses are disjoint.

**Arithmetic order and cuts (test only).** [ArithmeticScan](../checker/Checker/Arithmetic/Scan.lean)
classifies each dense source slot once. The caller projects slots through
the source keys to the indexed linked rows. A lexical declaration can read
numbers and linked variables with addition and multiplication. An assignment
at the root of its initializer also writes the inner destination. Calls,
unresolved bindings and other unsupported rows remain barriers. The existing
frontier checks the proposed order. [Both runners](../checker/Checker/Arithmetic/Test/ScanTest.lean)
show why passing this check alone cannot justify a swap on an abrupt exit.

[ArithmeticCuts](../checker/Checker/Arithmetic/Cuts.lean) derives predecessors from
source order, ranks and conflicts in the proof. The checker never enumerates
pairs. At a closed cut enabling a read, earlier writers of its cell have
run and later writers have not. The caller still supplies the initial
invariant, preservation on normal steps and equal results for enabled
inversions. The [two-slot test](../checker/Checker/Arithmetic/Test/CutsTest.lean) discharges
these obligations for occurrences 2 and 5 after the prefix `0134`. The
[staging test](../checker/Checker/Test/PreferredStageTest.lean) exercises whole layouts.

**RegExp factories.** [Placement](../checker/Checker/JointDecision.lean) checks
the call and its peer on the [machine](../checker/Checker/Machine/RegExp.lean).
For a RegExp, number or object literal moving across a stored reader
and a factory call, resolve the live closure after the reader and again
after the move. [The factory test](../checker/Checker/Test/RegExpFactoryAuditTest.lean)
shows why equal budgets alone do not suffice: a missing destination
can alias the parameter allocated during the call.

**Promised reads.** [Composition](../checker/Checker/Machine/Compose.lean)
resolves each descriptor at the reached state in both orders and compares
the final states and thresholds.
[The constructor test](../checker/Checker/Test/RegExpAuditTest.lean)
rejects a target that replaces the constructor with its padded literal even
when the requested swap is valid.

**Computed RegExp patterns.** The direct constructor exchange certifies a
string literal argument and a narrow concatenation of two primitive string
literals, such as `new RegExp("^" + "x$")`. The concatenation proof evaluates
both literals and applies string addition in the current state; the constructor
still needs its explicit effective `RegExp` read. The linked-unit
`RegExpAuditTest` checks the exchange under that premise with a literal marker and
keeps a throwing function-call argument refused. Template substitutions and
identifier reads remain unsupported: adding those shapes needs an argument
evaluation proof at each reached state and must not infer stable globals or
substitute equal allocation budgets for that proof.

**Reached calls (test only).** At a checked cut, [call effects](../checker/Checker/Reached/CallEffects.lean)
turn frontier independence into a pair exchange for a nullary reader
and a lexical peer, or a captured counter writer and a literal marker.
[ReachedCallCut](../checker/Checker/Reached/CallCut.lean) proves machine equality
at every budget. Below two ticks the machine proof checks emptiness
at zero and both original starts at one, before filtering inert rows.

The [guard](../checker/Checker/Reached/CallGuard.lean) survives a lexical write
that preserves the dispatch cell, callee object and captured inputs.
For example, `snapshot = calls` leaves the writer ready to run, but the
writer cannot cross it: the snapshot reads the very cell the call writes.

**One earlier move (test only).** [EarlierMove](../checker/Checker/EarlierMove.lean)
finds the first displaced slot in the accepted index. Its inverse gives the
source slot that arrived there. Checking the remaining ranks rules out an
unrelated swap later, without rescanning effects. Moving slot 5 to slot 2
crosses precisely slots 2, 3 and 4, regardless of their occurrence IDs.

[CallInterval](../checker/Checker/CallInterval.lean) lifts an invariant on successful
prefix steps and equality at enabled crossings to machine equality at the
original budget. After the moved
row runs or the last peer passes, no inversion remains. The tail may throw:
in the [writer test](../checker/Checker/Test/CallIntervalTest.lean), moving the writer
across a snapshot changes its value from 0 to 1 despite the same throw.

[ReachedCallInterval.prepareAt](../checker/Checker/Reached/CallInterval.lean)
takes the dense source slot of a nullary call. It uses the prepared lookup
to save each prefix step and its effects. After the common scan, it checks
that this call moved earlier. At each crossed peer it checks the call in
that peer's input state and compares its effects with the scheduled ones.
[ReachedPeers](../checker/Checker/Reached/Peers.lean) supplies the machine steps
and pair equalities at each reached cut. The
[sparse test](../checker/Checker/Reached/Test/CallIntervalTest.lean) moves occurrence
105 from slot 5 past two markers. Only the reader can also cross the snapshot.

#### Choosing one scan

[CommonEntry](../checker/Checker/Common/Entry.lean) aligns the linked rows, then
classifies inversions **before** the frontier scan. Choosing a guarded
proof first lost [three scalar controls](ENGINEERING_LOG.md#2026-12-18-three-scalar-controls-lost-and-recovered):
even a fixed call could require an arithmetic budget.

1. If only literal writes cross, use the full scalar order. Opaque rows
   must separate the same slots on both sides, even if their positions match.
2. If removing inert rows makes that condition hold, check the original
   machine starts and validate the active order. Lift the result back to
   the full programs, including zero and one tick.
3. Otherwise use the full order. In the prefix before the common suffix,
   the first named nullary call initializer selects the call proof.
   If there is none, use the arithmetic proof.

The chosen proof must finish on that scan. A failure ends the attempt.
Neither a different view nor a retained-request plan is tried.

**Diagnostic order in compatibility tests.** Record the first failure.
In the [legacy check](#one-layout-attempt), motion can fail before
the remaining original modules' exports are checked. An earlier export
comparison in the proposed validator must not mask that refusal. Keep
the first failing scan occurrence in the differential report. A missing
summary keeps the barrier. Compare both validators on the same
authored requests and linked pair.

The schedule scan asks whether either the advancing unit or a crossed unit
can be a pivot. Its local-declaration arm used to import the recursive
evaluator to test whether a locality proof existed. It now shares the
[recognizer](../EsmSplit/CoreJS/LocalPivotShape.lean) that produces the
locality checker's input. For example, a closed string concatenation
needs no host promise; reading `Math.PI` requires the selected
descriptor and a write local to the pivot. An operator expression over
such reads is nominated by [the derivation that proves its
crossing](../checker/Checker/Machine/ClosedExpression.lean). An ordinary enum
can still need a separate promise about each inherited key. The
[run-ahead tests](../EsmSplit/CoreJS/Test/RunAheadTest.lean) exercise these
distinctions. Nomination does not establish completion, safety across
the intervening units, or permission to publish the staged layout.

## Publication

The CLI reports the saved schedule route independently of the layout level.
Only a physical strict completion reports all-budget checkpoint agreement;
an AST completion reports the reference checkpoint. The common display
can change names relative to the original spelling.

Strict physical outputs carry `CertifiedPublication` for the same staged tree and decoder result.
Raw logs retain the initialized graph and replay the accepted subsequence before checking physical
sites. The selector path adds roster, request and spelling proofs. An opaque preview cannot
supply the full realization witness. See the [proof map](../PROOF_MAP.md).

[`OutputLayout.publish`](Cli/Application/Publish.lean) checks host
import depth and runs the caller's readback proof before publication.

**One execution semantics (target).** Use [Machine](../EsmSplit/CoreJS/Machine/Machine.lean)
for the rows, suspended activations, resumption and jobs. Each statement
gets `n`; nested calls use the remaining bound. Prove alignment and
reached exchanges once on these rows, with one set of cuts for the
selected plan. [MachineFamily.CheckedFor](../checker/Checker/Machine/Schedule.lean)
pairs entry exports with the required pre-drain equality.
[MachineCheckpoint.finish and transfer](../checker/Checker/Machine/Checkpoint.lean)
derive complete machine equality: bind that same result to
`Machine.drainJobs n n`. Only a normal return drains. A synchronous
throw retains its pending queue; a stop, violation or fuel exhaustion
also bypasses the drain. The converse would lose the pre-drain state.
[Startup tracing](../checker/Checker/Machine/Trace.lean) recovers this run by
`machineTrace_program`. A second traversal for site checks duplicated
the rules for which unit stopped and which state to retain. To inspect
a site, trace its preceding units with `machineTrace` and check the site
in the resulting pre-drain state only if that prefix returned normally.

**Preview (target).** Select the observation explicitly before checking
this same graph. [Suspending equivalence](../EsmSplit/CoreJS/Equivalence/SuspendingEquivalence.lean)
compares full normal states and user-throw observations at sufficient
bounds for `endings`; `upToStop` also compares model stops and uncaught
engine errors. Preserve visible effects and the heap retained by queued
jobs, without promising equal diagnostic text. Prove the requested
relation directly or project exact equality. Never catch a strict
failure to run a weaker check. Label preview output separately.

The [scan](../checker/Checker/Machine/Compose.lean) stops at the first action
without a normal step. For a literal throw, the
[terminal law](../checker/Checker/Projected/Stop.lean) checks the exit and the
visible frame of the two reached states, including queued roots and
callback errors. The completed prefixes can differ in length and cost.
Normal results would feed the identical store to the FIFO drain; throws
skip it. Export identity does not imply equal contents after a throw:
`throw 17; const hidden = true; export {hidden as live}` leaves the
shared cell uninitialized in only one order. Replacing `true` with `[null]`
also separates the two orders at four ticks (throw versus exhaustion).
The [fixture](../checker/Checker/Test/PrivateThrowPivotTest.lean) checks both limits.
A projected evaluator result or script alone supplies no machine witness.

A model stop is not terminal. An engine may resolve an import that the
model cannot, and then run the following statements. So the rows after a
stop must be compared like any others. The [test](../checker/Checker/Projected/Test/StopTest.lean)
checks that an unresolved import gives no terminal law. For a throw it uses
the same linked rows for both obligations and keeps export identity from
the linked verdict. Moving a write before the throw can change a private
cell without changing the snapshot. This rules out exact agreement.

For startup, require a normal source execution and a transfer proof
for the [machine checkpoint](../checker/Checker/Startup/Transfer.lean) at that
same world, display and budget. Reuse the order witness only with the
machine's own transport and exchange laws. Include pending activations,
closure environments and the job queue. From identical checkpoints
prove identical FIFO drains to a normal final state. Evaluator equality
alone supplies neither machine equality nor a normal run.

**[Stage S](PLAN.md#stage-s) · Test-only witness.** [ScalarStartup](../checker/Checker/Scalar/Startup.lean)
obtains normal source execution in an admitted ECMAScript world. Equal
pre-drain checkpoints at the same display and budget transfer that
execution and its FIFO drain. The [scalar test](../checker/Checker/Scalar/Test/StartupTest.lean)
parses the source and applies the interleaved batch with renames off.
The order changes from `[0,1,2,3]` to `[0,2,1,3]`. Require the saved
schedule's [machine proof](../checker/Checker/Startup/Transfer.lean) at **every**
bound. The `allOutcomes` tag alone cannot supply it.

At 128 ticks and the final startup display, carry the source checkpoint
and drain to the target link. Resolve `result` through each link and
read 14 in the transferred final state. Both orders exhaust fuel at one
tick. The staging control below still checks synchronous outcomes
separately.

That scalar split queues no jobs. A separate control compares an async
program with itself. Two suspended calls append digits in FIFO order,
changing 0 to 12. A one-job budget exhausts before completion. This
checks the drain without moving async code.

Stage into a fresh tree. Check the exact paths and bytes; reuse a parse
only for byte-identical files. Reparse changes, resolve imports relative
to actual files, and reconstruct declarations, scopes and uses. Check
freshness before restoring identities. Compare physical implementation
slots, spellings, ordered requests, public aliases and generated glue
against the frozen layout. Check both directions: every expected site
with its multiplicity and every extra item against a closed set of
glue rules. Reinstall templates and require the restored
program to realize `Q`. Transfer both proofs to that installation before
renaming the directory into place.

**Authored control (test only).** [ScalarAuthored](../checker/Checker/Scalar/Authored.lean)
loads the config and module YAML with [`AuthoredSpec.loadTree`](../checker/Checker/Selector/SpecTree.lean).
It requires root `.`, list `js-files.txt` and no embedded loaders. The
capture reads the JS list and requires one entry
whose load path and original source path are both [main.js](fixtures/cli/scalar_authored/main.js).
Unlisted siblings are outside the inventory.

The selector and graph share one parse of the captured UTF-8 text under
the model entry name `main.mjs`. This name is fixed for this scalar body,
which has no imports or path-dependent expressions. The adapter neither
loads an input `main.mjs` nor establishes that changing extensions preserves
module resolution in general. In the [decoy test](tests/selectors/scalar_authored_test.mjs),
changing only the listed `main.js` from `a = 2` to `a = 5` changes the emitted
entry's result from 14 to 17 even with the old text in an unlisted `main.mjs`.

The executable inventory must be exactly 0–3. The selectors place 0 and 2
in `pair` and 1 in `middle`, preserving the source and readable spellings
`a`, `c` and `b` respectively. Only 3 stays unclaimed in the entry.
The resolved steps must form one checked batch with exactly those moves
and empty declared requests for both leaves. The entry requests `pair`
then `middle`. This checks the effective lists after conversion, not every
intermediate request or whether the author supplied each list explicitly.

The [generic authored callback](../checker/Checker/Scalar/Test/AuthoredTest.lean) uses
`Handoff.realized` and [`Realized.output`](../checker/Checker/Graph/Realization.lean)
to check that reinstallation yields the accepted layout. The following
receipt adds startup and a specific live result to that staging path.

**Authored receipt (test only).** The [receipt](../checker/Checker/Scalar/AuthoredReceipt.lean)
compares the captured text's UTF-8 bytes with a reference supplied by the
caller. The [test](tests/selectors/scalar_authored_receipt_test.mjs) also computes the listed
file's SHA-256 independently and checks it against the selector snapshot.
Neither check authenticates the reference or establishes what was on disk
at an earlier time. Swapping `a` and `b` from 2 and 3 to 3 and 2 keeps the
result at 14. The old reference fails; a fresh reference succeeds and
Node reads the new values from the emitted helpers.

`h.parsed` ties the graph input and selectors to that same capture.
`h.prepare` runs the single resolved log `[Resolved.Step.batch h.steps]`.
The legacy graph checks must still succeed: `p.initialized` witnesses
initialization and `p.applied` witnesses strict `applyAll` for that log.
The [staging callback](../checker/Checker/Scalar/Test/AuthoredReceiptTest.lean) uses
both witnesses and the same checked tree for placement, reinstallation
and startup. It retains the log in `physical`, checks that unit 3 stays
inline, locates unit 2 at executable rank 1 in the pair's actual slots
and preserves the resolved exports of every original module in the
reinstalled program.

`ScalarJoined.verify` checks the installed pair as described below.
`Receipt.normalResult` resolves the reinstalled entry's live `result`
binding and reads 14 from its cell in the same normal state after draining
jobs. The test uses `ScalarStartup.world`, the empty final display and
128 ticks. One tick exhausts startup. Changing only `a` to 5 gives 17 in
the generic authored test; even with matching bytes the receipt refuses it.
The directory is renamed only after the callback succeeds.

**Shared output preparation.** The scalar fixture used to reconstruct
only the emitted ASTs, bypassing the CLI's byte-for-byte handling of
unchanged modules and dropping constructor offsets and import-write reports.
Both [publication](Cli/Main.lean) and [fixture staging](../checker/Checker/Scalar/Tree.lean)
now use [graphOutputParts](../checker/Checker/Graph/Output.lean). It prepares the checked
program with the source paths and ordinals, preserves the parser metadata,
and validates comment positions when the CLI supplies authored comments.
Both paths use the final owner's renames to restore the reread names.
Preparing these parts proves no fact about the files on disk.
[`OutputLayout.stage`](../checker/Checker/Graph/Output.lean) runs the same
decode and writer check before the CLI, scalar fixture or
[held reader](../checker/Checker/Test/Fixtures/LiveThrowFixture.lean) can promote
the tree. Full fixtures require site checks without stand-ins.
`Realized.outputFrom` reinstalls the verified program, with equality to
the decode of that very tree. Recheck `scalar_tree_test` for a redirected
read, `corpus_exports_test` for both throws, and
`live_throw_fixture_axioms_test` for the caller proof.

**One decode for full selector publication.** Selector realization used to
decode the staged files and account for import writes a second time.
[`verifyDecode`](../checker/Checker/Graph/Realization.lean) ties the parser reports
and physical program to one reread tree. It checks the finished program
against the requested graph and returns that value with both proofs.
The CLI uses the original input's nodes, paths, profile and import premises
so that on fully lowered input [selector staging](../checker/Checker/Selector/Realization.lean)
can reuse this evidence. It still checks physical and restored slots,
spelling, freshness and routes. Reinstalling the template provider is a
separate obligation. With stand-ins the CLI checks installation separately
and makes no full physical placement claim.

**Staging control.** The standalone [ScalarTree](../checker/Checker/Scalar/Tree.lean)
test uses two hardcoded batches without renames. The full scan checks
independent literal initializations. The mixed fixture adds `var idle`:
in order `0 3 1 2 4`, `c` crosses both `b` and `idle`. The legacy `applyAll` checker still has to accept
the batch for placement, installation and original module exports.

Before rename, [ScalarJoined.verify](../checker/Checker/Scalar/Joined.lean) reinstalls
the checked readback and runs `ScalarSchedule.check` on the installed
source and that candidate in the selected mode. `Verified.ofSchedule` uses the witness for
that linked pair and the reinstallation equality for that tree.
[`InstalledStartup.Receipt.ofMachine`](../checker/Checker/Installed/Startup.lean)
uses the machine family to transfer the normal source run to that candidate.
The receipt also gives equality before and after draining jobs for every
admitted world, common display and fuel budget. The pre-drain checkpoint and normal post-drain state
match at the same world, startup display and fuel. The scalar caller
specializes this receipt to `ScalarStartup.world`.
The caller still checks the staged files and proves placement with
`GraphRealization.Checked.strict`.

At 128 ticks the [test](../checker/Checker/Scalar/Test/TreeTest.lean) independently
reads 14 in the probe world and promotes the entry. At one tick the
same schedule passes, but source startup exhausts fuel and the destination
stays absent.
For the negative control it changes the emitter input **before writing**:
import `c as a` instead of `a`. The files reparse consistently with that
input. Owners and request order still match, but the result is 21.
`GraphRealization.check` compares the decoded program with the unchanged
`p.final` and refuses promotion, leaving no destination.

The [prepared readback test](../checker/Checker/Test/PreparedReadbackTest.lean) instead
gets the installation equality from `PreparedReadback.Evidence.installed`
and checks the schedule on the inspected pair. It reads 11 from the
reinstalled entry's live `result` after startup. Redirecting the import
of `a` to `b` keeps placement intact but fails readback. Neither inspection
selects or publishes a batch.

**Queued startup.** In the [joined queue test](../checker/Checker/Scalar/Test/JoinedQueueTest.lean),
the staged split changes the linked prefix from `0,1,2,3` to `0,2,1,3`.
Only literal initializations cross. The checker treats the unchanged
suffix in `main.mjs` as opaque. Its calls to `append(1)` and `append(seed)`
leave two reactions queued and the live export `digits` at 0 on the
reinstalled program.

At 128 ticks the first reaction exhausts its execution fuel. The source
drain fails too, so verification leaves the destination absent. At 2048
ticks a one-job limit still stops the drain. With the full budget, FIFO
execution leaves the queue empty and `digits` at 12, and staging promotes
the entry. This exercises the existing startup proof for this split;
it does not justify moving async code.

Neither staging fixture binds an operator's YAML or certifies a deployment.
The operator still needs to fix the input and requested moves, check
the actual staged paths and bytes and justify the host premises for
the deployment. The [CLI publication gates](PLAN.md#publication-gates)
remain in force.

On failure leave the destination untouched. Distinguish invalid intent
or linkage, an unproved order (show both spans, ranks and resource or
barrier), missing semantic evidence, failed startup and artifact mismatch.
A conservative refusal need not exhibit different behavior. No weaker
verdict, timeout or missing host reply discharges strict publication.

## Worked layouts

Follow the [arithmetic corpus](tests/corpus/corpus_arithmetic_test.mjs) on
[one source](fixtures/cli/arithmetic_order/entry.mjs). The orders below
project to initializers for explanation. The new proof is prospective.

```text
source       base fee area balance before posted after
independent  base fee balance before posted area after
advance      base fee area balance posted before after
```

- [Independent](fixtures/cli/arithmetic_order/modules/independent/values.yaml):
  the dependency owns five initializers. The entry retains `area` and
  `after`. The product `6 * 7` writes only `area`. It can cross the
  balance rows given the scalar laws. The snapshot reads `balance`
  at rank 4 after initialization at 3. The update reads `fee` and
  `balance`, then writes `balance` at 5, after that reader. Both
  schedules expose `area = 42`, `before = 10` and `after = 15`.
- [Advance](fixtures/cli/arithmetic_order/modules/advance/values.yaml):
  the same snapshot stays in the entry. Its rank 6 exceeds the write's
  rank 5. The write fails the reader check: the snapshot would see 15.
- [Split](fixtures/cli/arithmetic_order/split.yaml): leaving a writer
  behind would assign to an import. Reject at linking even if the ranks
  look safe.

## Rejected shortcuts

- **Disproved:** checking each pair only in the initial state. Take
  `var y = x & z; var x = 1; var z = 1`. From hoisted `undefined`
  values, either assignment alone still leaves the other operand
  converting to zero. Both pair checks with the read can pass. After
  advancing `x`, advancing `z` changes `y` from 0 to 1. Include both
  reads and prove each exchange at its actual cut.
- **Disproved:** storing only the last source reader. For `R1 R2 W`
  reordered to `R2 W R1` the ranks are `3 1 2`. Testing `1 < 2` loses
  the first reader. Keep the maximum, 3.
- **Disproved:** comparing active rows suffices for exact machine
  behavior. [A declaration and an await](ENGINEERING_LOG.md#2026-12-17-the-first-machine-tick)
  distinguish a stop from exhaustion at one tick.
- **Insufficient:** topologically sorting imports leaves cycle entry and
  sibling order unspecified. Certifying moves separately misses their
  joint traversal. Testing final exports misses intermediate effects.

## Cost

For `n` rows, `k` resource keys and `a` total set entries, dense checked
indices give `O(n + a)` scan time and `O(n + k)` auxiliary space, plus
`O(n + a)` stored summaries. Balanced maps add logarithmic access cost.
There can be quadratic inversions even with linear input. Dense alias
sets can themselves cost `Θ(nk)`. Block a row if expansion exceeds budget.

Intern keys densely, build ranks once and reject missing or duplicate
entries. Do not size arrays by raw IDs. Assume constant-time lookups and
in-place updates. Hash maps give expected bounds; collisions or copying
a whole table per step can make a linear-size scan quadratic.

The scalar checker used to rebuild the source rows inside the alignment
lookup and search that list for each occurrence. Its table now uses one
insertion per source row and one lookup per row on each side and in the
scan. This costs additional space proportional to the number of rows.
Expected constant-time probes do not bound the cost of comparing linked
statements, checking scopes or running startup.

These bounds exclude selector matching, linking and proof discovery.
With indexed adjacency, one traversal costs linear time and space in
modules plus requests. Repeated resolution through long re-export chains
can be quadratic. Today's list-based traversal alone can be quadratic
on a chain. Build scope indices in each side's own module order before
matching. Charge syntax comparisons, free-use extraction and resolution
per layout attempt. Naive path splitting can grow exponentially; join
conservatively. Charge both frontend passes, staging bytes and bounded
execution separately. JavaScript startup has no general completion bound.

## Migration

### One layout attempt

**Projected record reads.** The [declaration crossing](../checker/Checker/RecordRotation.lean)
and the row budgets share one [expression fold](../checker/Checker/Machine/Projection.lean).
They depend on the [reached receiver](../checker/Checker/Reached/Record.lean), not just
the value at the property. The [machine projection](../checker/Checker/Machine/Projection.lean)
keeps the original operands and their transition costs. Matching values
at a large budget cannot justify a substitution at smaller budgets.
[The budget test](../EsmSplitTest/ProjectionBudgetTest.lean) folds a string addition:
at four ticks the literal finishes and the addition runs out of fuel.
At 32 ticks both initialize the same linked export.

**Graph validation.** The graph checks a single request order. The
[selector](#request-order-at-the-two-boundaries) requires explicit rows,
including empty ones. The [target](#representation) fixes all requests up front.

[GraphState.check](../checker/Checker/Graph.lean) checks one settled set of
parts at a time. The first failing guard determines the diagnostic.

1. For a batch requesting preserved order, compare the proposed startup
   sequence with the **current** layout before checking the candidate.
2. The private `beforeMotion` checks graph reachability and literal routes, replays
   placement for the accumulated moves against the original input,
   installs templates and links the candidate with the cached original
   link. Keep the programs, requests, parts and links from this attempt
   together. A prepared layout carries no permission to publish.
3. `PreparedLayout.finish` calls `checkMoveNaming` on that pair. Only
   after it succeeds does `checkExports` use its entry comparison and
   check the remaining original modules. A schedule refusal can therefore
   come first even when an export also changed.
4. [Graph application](../checker/Checker/Graph.lean) checks one plan for a move
   or batch. A refusal ends that operation. Only an accepted transition
   advances the log. Startup and readback still check the final layout.

### Request order at the two boundaries

An earlier graph check could retry with retained requests and choose by
strength. The graph no longer does so. To preserve a bare dependency,
list it explicitly even after its last named use moves.

**Selector execution.** [execute](../checker/Checker/Selector/Readback.lean)
checks the converted batch once. A second proposal used to replace
inferred rows after a refusal or a change of startup order. That could
hide a reversed request order. The [mixed case](../checker/Checker/Test/PreferredAttemptTest.lean)
now declares both empty owner lists and the complete entry row
`[side,a,b]` even with owner order `[b,a]`. Reversing the entry row to
`[side,b,a]` reports the scheduling conflict. Previously, `--keep-going`
could replay a rejected batch sequentially and split a refused cycle into
singleton attempts. Both changed the requested transitions. The [receipt
tests](tests/reporting/operation_receipt_test.mjs) now require terminal refusal in both
cases. Only explicit sequential execution can proceed after an owner fails,
with the singleton refusal evidence required by
[SelectorCoverage](../checker/Checker/Selector/Coverage.lean).
Conversion can still supply omitted rows.

### Inspecting a fixed batch

A fully declared batch used to discard a construction failure and replay its
moves serially. This could diagnose a temporary layout even though the authored
imports describe the final one. The graph planner now validates selections in
creation order against the current owner of each original file ordinal. It builds
each touched file once, then checks the declared providers on that graph.
[The batch regression](tests/scheduling/batch_move_test.mjs) forwards a unit through a new owner
and checks the stale owner, duplicate target and omitted provider refusals.

[Import planning](../EsmSplit/Split.lean) passes its summary array to
`finishPlan` to derive glue exports. [Graph construction](../checker/Checker/Graph/Plan.lean)
uses one array per file for the assignment check, each module's exports and
each import's provider names. Both arrays include the final synthetic row
that publishes the entry's public names. Only executable rows contribute
statements, each with its original file ordinal.

[GraphPart.build](../checker/Checker/Graph/Plan.lean) indexes the original
file's [import bindings](../checker/Checker/ImportProviders.lean) once per
plan. Each generated module looks up its free names by their local spelling.
The planner sorts just the matches by the provider's first request and
then by the binding's position in the file. A bare request fixes provider order
even when a later request supplies the selected name. Generated modules
get one request per used provider. The original module keeps its requests,
and `GraphState.settle` still checks each declared import list.

In a synthetic split of 6,144 statements, 768 generated modules each
read one of 768 aliased imports. With 1, 64 and 192 providers, the
[per-module scans](https://app.buildbuddy.io/invocation/8c802984-98bf-46a5-a5e8-22e9e9a54b37)
took 24, 86 and 631 ms in total. [Building and querying the index](https://app.buildbuddy.io/invocation/09396575-6b0d-41e8-9f0b-690cefbe203d)
took under 1 ms in each case. When one module read all 768 bindings
from one provider, sorting the matches raised the cost from 0.08 to 0.37 ms.

For a paired comparison, call [`GraphState.observeBeforeMotion`](../checker/Checker/Graph.lean)
once with the current graph, existing paths, moves, import declarations
and order policy. Planning, order or preparation failures return
the original refusal without a pair. Otherwise run the comparison on
`attempt.pair` and force `attempt.resume.get` for the ordinary verdict.
`observeBeforeMotion_erase` proves that this gives exactly `batchVerdict`
for those declarations, including the entire refusal on every failure path.

In the [boundary test](../checker/Checker/Test/MotionBoundaryTest.lean), reversing
two reads changes which one can throw first. Moving a helper can also
expose the library's private `hidden` binding. The observer sees the extra
export on the same links even when resuming reports the motion failure
first. No second plan is needed.

The [paired test](../checker/Checker/Test/PairedComparisonTest.lean) varies the authored
request order and the visibility of `hidden`. [`PairedComparison.certify`](../checker/Checker/PairedComparison.lean) runs
the common schedule check on the observed pair before forcing the export
check from the same preparation. With the reads in order, the schedule
passes but the extra `hidden` export still blocks certification. With both
faults the common checker reports `conflicting schedule` first.

The certificate compares `s.installed` with `a.candidate` for the entry
and the original modules in `s.before.modules`. `observeBeforeMotion_parts`
identifies the plan for these requests. `observeBeforeMotion_placement` proves
that installing `s.templates` on `a.program` yields that candidate and that
the program realizes `s.layout.moves ++ moves`. This compares against the
installed baseline; it does not prove a transition from the current layout.

Use `GraphState.inspectBatch` when exports should be checked first.
It shares the same preparation and checks the entry cells on the resulting linked
pair and then the other original exports independently of motion. If both
exports and motion fail, inspection can report an export mismatch while
production reports the motion refusal first. Only successful inspection
guarantees that resuming gives the same verdict as the ordinary check.

Use `BatchAttempt.parts` to inspect owners, renames and effective import
declarations before resuming. `inspectBatch_parts` proves that these parts
produce the inspected program and came from the same batch plan. A new
declaration may replace an earlier list with an empty one. Duplicate
rows within the same batch are refused.

[BatchAttemptTest](../checker/Checker/Test/BatchAttemptTest.lean) changes just the order
of two requests. Both layouts reach inspection; only one keeps the first
potentially throwing read in place. An explicit empty list fails earlier.
`inspectBatch_checked` proves installation and placement for the accumulated
moves. Resuming the same pair yields the exact refusal or strength of
`batchVerdict` for that plan. Inspection does not establish that a
selector ran, startup succeeded or bytes were published.

[BatchSelection](../checker/Checker/BatchSelection.lean) tags the single graph
application for the outer selector. Erasing the tag recovers its full
result. For an inspected `allOutcomes` success,
[selectedReceipt](../checker/Checker/SelectedReceipt.lean) connects the checked
parts to the callback's installed program.

`GraphState.apply_batch_installation` uses the original entry and templates
with the accepted parts. Rewriting those parts and using the inspection's
program equality identifies the winning installation with the candidate.
`PreparedReadback.Evidence.installed` gives the same candidate for the
reread tree. The [authored test](../checker/Checker/Test/SelectedReceiptTest.lean)
inspects the resolved moves and effective import rows once, resumes once,
and uses the inspected pair for the schedule and startup receipt. The
callback uses the display of the prepared parts; the accepted graph stays
in the proof. A weaker plain success cannot use this shortcut.

The [staging proof](../checker/Checker/StageChoiceProof.lean) uses
`execute_picked` to identify the single nonempty selector batch and
its original steps directly from the tagged winner.
Its installed program and display are the receipt's. The checkpoint
equality holds at every fuel in that world; normal startup through
drain uses the source run at the receipt bound.

The [WeakMap control](../checker/Checker/Test/ExplicitBatchOrderTest.lean) checks two
different inputs. Requesting `key` then `alias` runs the key initializer
before the table. The [machine proof](../checker/Checker/Machine/Collection.lean)
gives `upToStop` under `[.ecmascript]` for that installed pair, without
requiring equal exhaustion at every small bound. This is preview only.
Listing `table` first instead gives the exact order and normal startup.

With a barrier on the same source, the [CLI](tests/bindings/retained_requests_test.mjs)
refuses both orders at operation 3. Key first exposes units 0 and 1.
Table first exposes 2 and 3. Each input has its own primary diagnostic
and neither publishes files.

To explain exposure of a moved region, [walk the linked heap](../EsmSplit/CoreJS/WindowEnvelope.lean)
from the prefix and crossed units' captures and allocations, handed
objects and global records. Keep the first path into the region,
including the capturing binding and the unit that owns it.
[The exposure controls](tests/scheduling/effect_exchange_test.mjs) check the reported
path. This traversal needs no execution; proving a move still requires
checking the proposed set of reachable records.

**Promise domain.** [CommonValidator.Result](../checker/Checker/Common/Validator.lean)
requires exactness for every promise list and checkpoints in every world.
Moving `const key = true` ahead of a read of `Object.defineProperty`
initializes `key` before an unanswered lookup on the probe host. That
rules out the universal result. The [same plain attempt](ENGINEERING_LOG.md#2026-12-18-retry-selection)
already has an exact legacy proof under `[.ecmascript]`.

Use the pair's write-filtered promises for both current cuts: prove evaluator
`allOutcomes` and machine checkpoint equality for every admitted world,
display and fuel. Discharge each host read from those promises. Keep a
barrier when a premise is missing. Restricting a universal certificate
after the scan cannot recover a plain attempt the scan already refused.

### Checking each exchange against its prefix

After `var seed = 32`, a later `const alias = seed` can cross an independent
literal declaration. The literal-only checker could not justify the read.
[Schedule](../checker/Checker/Schedule.lean) now follows the fixed script once,
using [composed summaries](#statement-footprints) for literal and alias steps.
A linked binding that starts out initialized and mutable stays so, even
after an opaque row. The copy then carries a symbol for its value. The two
declarations must write different cells and neither may read the other's
destination.
A prefix that stops before the pair has the same outcome in both schedules.
The [alias pair](tests/publication/alias_pair_test.mjs) checks that the two exported
bindings refer to one object in either order. A read of the other
alias before its initialization would instead copy `undefined`.
The linked machine reports the first refused pair. Keep later positions
as a lazy inventory, so a caller that only needs the failure does not
construct the list of untested pairs.

[LinkedExchange.step?](../checker/Checker/LinkedExchange.lean) checks each pair on
the supplied script. [Composed summaries](#statement-footprints) decide
pairs that cannot reach the host, such as a discarded read beside an
allocation (`linked_class_pivot_test` and `linked_pivot_placement_test`). They
also cover a copy whose value the prefix does not establish. A call that may
reach the host needs a private reset. The
[frame](../checker/Checker/Machine/LiveBindings.lean) supplies the interval
checks for a literal or binding copy. Resolve reads before recording
the destination. A lexical source needs a writer in the checked prefix;
an initialized mutable cell can also be justified by the linked store.
Recheck `linked_exchange_test` for missing and aliased writers.

For example, a string append can cross
a boolean initializer, but not one that copies the string. Likewise,
`reached_fields_test` requires all-outcomes evidence when `FONT.code`
crosses an independent array allocation and rejects moving `SIZES.length`
before that allocation. Recheck
`operations_string_append_fallback_test` in both directions and
`operations_machine_exchange_axioms_test`.

Three cases use the same traversal after a possibly suspending call:

- Literal allocation, by [equal summaries](#statement-footprints). An opaque
  row preserves the size of every other row, which fixes the addresses of
  both allocations. For `const b = [seed]` the array holds the value of `seed`
  or a symbol for it. Both arrays
  can read the same earlier cell. The peer may allocate `a = [1]`,
  but `b = [a]` cannot move ahead of that initialization.
  A single literal data property on a fresh record always completes
  with enough ticks. After two unknown constructor calls, this lets the
  [diagnostic](tests/runtime/certified_startup_test.mjs) count the record crossing a
  number before it reports the refused crossing with the second call.
- [Private reset](../checker/Checker/Machine/PrivateReset.lean). Moving
  `var flag = undefined` across `saved(reader)` requires a mutable
  binding already holding `undefined` that the prefix and call cannot
  reach. A callback writing `flag` breaks this proof. The reset takes
  four ticks. With no preceding write to establish that lower bound,
  check that the linked nullary call also exhausts at two and three ticks.
  A global call at either budget cannot yet consult the host. The
  [callback test](../checker/Checker/Graph/Test/VarUndefinedCallTest.lean) covers
  this case at the first crossing and inside the common prefix.
  For a [sequence of three calls](tests/bindings/var_call_sequence_test.mjs), check
  the reset at each adjacent position. A throw from the middle call
  still leaves the earlier effects visible. Reading the reset binding
  from inside a callback prevents the crossing.
- [Equal summaries](../checker/Checker/Machine/Footprint/Trace.lean). Two
  statements with [summaries](#statement-footprints) can swap when both
  orders compose to the same result. To move
  `answer = make()` before `marker = "ready"`, the callee binding, function
  object and captured reads must survive the prefix, including its
  [initial call](../checker/Checker/IsolatedInitializer.lean). If `make`
  becomes a number, the two orders throw with different states of `marker`. The
  [placement check](../checker/Checker/ConstantCallPlacement.lean) also
  follows a saved callee. Both checks use the reached machine state
  and preserve the call's budget without recursive replay.

Each crossing can scan its own prefix. After the last crossing the checker
still compares the resulting rows, including captures, with the actual
target. A truncated script cannot certify a different target.

For `report(0); var sizes = { small: 1, large: 2 }; var chosen = sizes.large;`,
the [statement frame](../checker/Checker/Machine/PrivateReset.lean) uses the
captured free names of the call and checks that it allocates outside the
private declaration's region. A normal swap with a local declaration
preserves the full store. On an abrupt exit, replacing the private row
preserves observations only with a closure proof for host handles, pending
jobs and microtask errors. The [record check](../checker/Checker/Reached/Test/FieldsTest.lean)
recognizes the allocating row. The [dependent read](../checker/Checker/RecordRotation.lean)
derives the initializer once with the shared [expression fold](../checker/Checker/Machine/Projection.lean).
The derivation records every binding it read and requires each object it
read to be in a region the call preserves. If the call also preserves
those bindings, the derivation replays after the return with the same
value and cost. The rule does not depend on the operators or path depth
in the initializer. Nor does it depend on the declaration keyword:
a `var` needs a live writable cell for PutValue, while `const` and `let`
initialize theirs. Writing `chosen` takes three more ticks. With a
destination isolated from the call, replaying just that write before the
call gives the same full return state as writing after the call. This
allows changes in other regions and preserves jobs queued by the call.
For `var threshold = 2 * spacing`, the same check needs only the numeric
binding of `spacing` to survive. Both cases reject reads captured by the
call and frozen destinations. The [crossing controls](../checker/Checker/Reached/Test/FieldsTest.lean)
try each initializer under all three keywords. They refuse the move when
the call receives the object, an alias or a closure that writes the
binding. An intrinsic read such as `Math.PI * width` also needs a promise
that no earlier source write invalidates.

In the [authored layout](fixtures/resolved/source/main.js), the hoisted
`describe` closes over `label` before `record("start")` runs. The
[window check](../checker/Checker/RotationObservation.lean) first
tries an envelope containing the calls' regions, captures and reachable
objects. The private fallback follows incoming edges to find closures
to hide alongside `label`. It checks the remaining regions for edges into
that set. Every crossed statement must allocate outside the hidden regions
and capture only allowed names.
A call through `describe` or another hoist that captures it fails this
check. The root region must remain available for intrinsics.

For [HasProperty](https://tc39.es/ecma262/#sec-hasproperty), any own
descriptor on an ordinary receiver counts as present. This includes a
property holding `undefined` and an accessor, whose getter does not run.
A miss requires a checked ordinary receiver and a matching
`object-prototype-own-absent` promise. The [statement frame](../checker/Checker/Machine/PrivateReset.lean)
preserves absence of this particular key on the root. Check the
[receiver and root](../EsmSplit/CoreJS/Footprint/PropertyReadFootprint.lean) both
before and after the call. The lookup gives `undefined` and the membership
test gives `false`. These lookups are leaves of the shared
[expression fold](../checker/Checker/Machine/Projection.lean), so they compose
with nested receivers, operators and conditionals. Only the selected
branch is evaluated or needs preserved reads.

A private literal declaration can [cross a sequence of statements](../checker/Checker/RotationObservation.lean).
For `hook("x"); const tag = "y"`, first check that the entire linked
window stays outside the binding's region. Replay each returning
statement with that region initialized, carrying the reachable heap,
queued jobs and job errors into the next check. At a throw or stop,
compare the visible snapshot there. When the window returns normally,
the delayed declaration restores equality of the complete state.
The [literal crossing tests](tests/scheduling/literal_host_crossing_test.mjs) include
a call that records an event and the unsafe `hook(() => tag)` case.

The same check covers [creating a closure](tests/bindings/closure_test.mjs).
Allocation saves the captured bindings without running the body.
Check the destination's ownership and use the declaration budget for
either a lexical initialization or a live `var` write. An intervening
call that can reach the destination blocks this proof.

Check the [rotation](../checker/Checker/RotationObservation.lean) in either
direction. For example, moving a class ahead of a literal declaration
also delays the literal past the class. Check the literal as the private
declaration and the class as the intervening statement. Keep the source
and candidate links, written host reads and common suffix in their
original order. Reverse only the equivalences of normal returns and
visible exits of the checked slices. The same argument applies to a
block of literals crossing an [enum initializer](tests/scheduling/adjacent_exchange_test.mjs)
whose first assignment may invoke a setter.

For a declaration inserted after a common prefix, compare the two
schedules to the same run with the declaration first. This requires the
prefix to pass the frame check too. In the [class examples](tests/bindings/class_definitions_test.mjs),
a method can capture `note` without calling it at class definition time.
The [machine proof](../checker/Checker/Machine/BaseClass.lean) checks each member
and the final binding write. A `var` binding must be live and writable
after class construction. A computed key calling `note` or an effectful
static block fails the local operand check. The [certificate test](../checker/Checker/Reached/Test/FieldsTest.lean)
checks the stored observation for a declaration and three expression forms.

For `class Box { [key]() {} }`, resolve `key` in the class scope at the
point of [member evaluation](../checker/Checker/Machine/ClassMembers.lean).
The class name can shadow an initialized outer binding. Its own cell is
still uninitialized while keys run. A live string or supported symbol
takes one transition to read. The [exchange check](../checker/Checker/Machine/Exchange.lean)
excludes key cells in the crossed region. A field saves the resulting
key even when its initializer will run later on each instance. A subclass
uses the same key and static field checks after resolving its parent.
For `class Child extends Alias { [key]() {} }`, preserve the alias cell,
the constructor it names and the cell holding `key`. Copying a string or
symbol into `key` creates no further dependency on the original cell.

The ordinary check rejects keys that need object coercion or host access.
Methods and accessors also need a [function name](../EsmSplit/CoreJS/Runtime/EvalOps.lean).
The runtime can name them from strings and well-known symbols. Fresh and
registered symbols can key fields, which need no method name.

For a [computed iterator key](tests/runtime/symbol_keys_test.mjs), first check that
the global `Symbol` binding is stable after filtering writes. A shadowed
binding fails this check. The [key evaluation](../checker/Checker/Machine/IteratorKey.lean)
takes seven transitions and returns the well-known iterator symbol.
A literal name takes one transition. For each [member](../checker/Checker/Machine/ClassMembers.lean),
count a transition to enter the key, one to install the result and one
to return from the rest of the list. Each member starts in the state
left by its predecessor. Inlining `prepend` lets the recursive call take
ownership of that state. Only the tick count and optional field key are
needed on return. Keeping the state alive there would copy the outer
heap array for each method. The checker also proves that every shorter
budget stops before completing the class.

[Host rotation](../checker/Checker/Host/Rotation.lean) starts at the linked state.
At budgets covering both declarations, a returning call gives equal
results for every common suffix in the two orders. For an abrupt call
both schedules skip the suffix. The linked state has an empty checkpoint.
The [request frame](../EsmSplit/CoreJS/Request/Frame.lean) keeps all
queued jobs and microtask errors outside the private region, including
reactions and callbacks added by a reentrant call. Applying that rule
once per declaration proves equal observations at the abrupt exit.

The [rotation check](../checker/Checker/RotationObservation.lean) compares the
target scopes with the reordered source rows and checks the common suffix.
Every completed run can be replayed above the budget for both declarations.
This gives `upToStop` through the job drain. The scheduler checks the export
cells and uses this proof before trying the batch checker. It
retains the original exact-exchange failure and startup script.

For a [mixed record](../checker/Checker/Machine/Object.lean), use the reached
object budget for both allocation and the proof that its effects are
local. Obtain the receiver address from the published binding. A nested
record or closure beside an own data field need not be evaluated again
when reading that field. The selected value must still be primitive.
The [extraction test](../checker/Checker/Reached/Test/FieldsTest.lean)
checks this with a closure that captures the record itself.

For a sequence such as `sizes`, `weights`, `pick = key => sizes[key]`,
`scale`, `chosen = sizes.large` and another record with four reads,
compose these crossings at the state reached after each declaration.
The ten-declaration test checks each prefix and the final script.
The reference from `pick` to `sizes` crosses regions, but neither is
visible to `report`. [The frame proof](../checker/Checker/Machine/PrivateReset.lean)
checks the call's captured bindings and all outgoing edges from the
global and call regions. If these stay within those regions, the call
preserves both the private binding and the object used by Get. A call
that captures the moved record fails this check.

For `const first = () => second(); const second = () => "v";`,
creating the first function captures the second binding without reading
its value. After that allocation the rest of the heap is no longer
disjoint from the second region. Check whether the earlier call stays
within the global and call regions, using its captured environment and
actual heap edges. The [crossing](../checker/Checker/Host/Rotation.lean) uses
this smaller set for both the returning and abrupt cases.
[Capture controls](tests/bindings/capture_group_test.mjs) distinguish an independent
effect from a call that reads or writes the captured binding early.

If `middle = [1]` stays behind between the functions, first move
`first` over the effect. In that reached state check all statements
left behind, including the effect, for access to **either** private
binding. [The sequence proof](../checker/Checker/Host/Crossing.lean)
then advances `second` over the whole window. Each returning statement
carries the same accessibility and checkpoint conditions forward; a
throw or stop ends the comparison at its own visible snapshot. The
[certificate test](../checker/Checker/Reached/Test/FieldsTest.lean) covers both
`const` and `var`, with and without the intervening declaration.

For [a helper moving alone](tests/bindings/closure_test.mjs), compare both orders
to the one with the reader and helper first. In the source, move the
reader past the initial call, then advance the helper as above. In the
target, move the reader over both the call and the helper. This last
step checks that neither can access the reader's binding. The common
suffix, including any use of the helper, runs in the same store.

When `var alias = observer;` follows the reader, gather the two
declarations together on each side. The alias reads a binding outside
the regions of the statements it crosses. Check that the global region
and those statements' regions form a closed set in the current store.
Each statement may use only captures in that set. This also protects
the helper from calls after the alias has been published. Calling
`alias` early or passing it to the host fails the capture check.

For [two readers of the same value](tests/bindings/capture_group_test.mjs), the
first reader can stay behind with a `WeakSet` construction. Move that
reader to the front of the candidate order. Execute it in both orders
and check the other reader and the captured value against the remaining
statements. An early call of the first reader exposes the captured
value and fails this check.

If the reader is already first in both orders, run it once and
apply the same two-region check in the resulting store. For example,
`class Reader { make() { return new Item(); } }` captures `Item`.
An intervening effect must have no access to either class before
`Item` can move across it. Constructing a reader and invoking its
method early would fail this check.

An independent record such as `const empty = {};` can cross
[a class with computed keys](tests/runtime/symbol_keys_test.mjs) using the ordinary
private window. Check the record's allocation and publication, then
check that the prefix and class cannot reach its region. The computed
keys and static fields still execute in their original order.

An initial ambient log of primitive literals (including a closed synchronous
wrapper) can use the deployment's throughout-initialization read promise.
The call may still stop. Any earlier effect can replace the logger; a later
log or one receiving nonliteral arguments remains a capture barrier.

For `var MIN = Math.min` crossing the prologue, first
[scan writes](../EsmSplit/CoreJS/Host/HostWriteFilter.lean) to the promised
bindings and properties, including aliases identified by their linked
cells. With the remaining promises, check the same direct descriptor
both at the start and after any normal return from the prologue.
The [method move](../checker/Checker/Host/Crossing.lean) saves an
up-to-stop observation, including when the prologue stops at the
first log call. [The controls](tests/runtime/math_member_test.mjs) require the
matching method promise and reject a shadowed receiver and a write
through an alias. No call of the saved method is assumed safe.

For [empty collection constructors](../checker/Checker/Machine/Collection.lean),
check that the effective promises include the global binding; other
promises do not matter. Construct uses the resolved constructor as
newTarget, after ArgumentListEvaluation. With no iterable, `null` or
`undefined`, the constructor reads nothing but that binding, so it may
cross another row's writes. A fresh `[]` makes it read the adder and
acquire an array iterator. Check both on the reached heap. That proves
normal completion at the current checkpoint, but not a crossing.
Then allocate and check publication of the resulting object: a lexical
declaration initializes its cell, while `var` needs a live writable one. In
`{ pointers: new Map(), center: null, distance: null }` the outer record
already exists during construction. Resume the remaining property
definitions on the store containing the first property write.
The [collection tests](tests/runtime/intrinsic_collection_test.mjs) exercise all four
constructors and reject missing promises and iterable arguments. The
[completion test](../checker/Checker/Machine/Test/CollectionTest.lean) varies
the declaration, promise list, heap and destination cell. The
[initialization fixtures](tests/corpus/corpus_initialization_test.mjs) read such
collections ahead of an opaque prologue and refuse a
shadowed constructor and a replaced adder that read the moved record.
[The certificate test](../checker/Checker/Reached/Test/FieldsTest.lean) checks the
machine observation for both standalone and nested construction.

For [arrays of private field reads](../checker/Checker/Machine/PathArray.lean),
move the record first, then check each array element at the resulting
store. For example, `[catalog.active.label]` needs a live binding and
two own data properties. Check every receiver along the path, not only
the first object. Each must lie outside the root and call regions.
A returning call that cannot reach these regions preserves the cells
and descriptors, so the array allocation and binding write use the
same values in either order. A throw or stop uses the existing visible
exit comparison. The [certificate tests](../checker/Checker/Reached/Test/FieldsTest.lean)
cover both the two-hop read and a pair of reads in a var initializer.

For [records reading private fields](../checker/Checker/Machine/NestedArray.lean),
allocate the record before checking its values. For each string key,
evaluate the operand or nested allocation, then run the own data property
definition. Transport each successful write to the corresponding state
after the call. Agreement on private regions holds again at that point,
so the next field sees the actual earlier writes. In
`{ pick: sizes.small, pick: sizes.large }`, the second definition
replaces the first. Publish the record only after the last field.

The [nested read fixture](fixtures/nested_member_read/entry.mjs)
moves five declarations ahead of `report("props")`. The two source
records and the closure run first. Check the derived record against
their store, then check the array against the store containing the
derived record. Each step checks reachability from the call anew.
Compose the individual moves only after comparing both linked orders.

For a [nested array](../checker/Checker/Machine/NestedArray.lean), check elements
from left to right. An inner array allocates after all its elements,
including any nested arrays, have run. Replay those allocations in the
declaration's private region and show that each yields the same address
before and after the call. Use the resulting heap for the next path
read. Write the outer array to the binding only after the last allocation.

An [array of records](fixtures/effect_exchange/entry.mjs) also contains
allocations before its element expressions finish. Allocate each record
first, evaluate each field value, then write the result to the fresh
record. For `{ items: ["a", "b"] }` the array allocation therefore falls
between the record allocation and the write to `items`. Check the next
field against the store containing that write.

The [third extraction](tests/scheduling/effect_exchange_test.mjs) moves a class
after this table and a function. Check the whole series against the
original prologue. At the store reached by both earlier declarations,
allocate the class and its prototype, install the literal method keys,
then publish the class. The constructor body and the method that
creates another instance run only on subsequent calls.

For [a member read moving past another declaration](tests/scheduling/const_initializer_test.mjs),
compare both orders from the same linked state. For example, after
`var FONT = { code: 2 };`, evaluate `const DEFAULT = FONT.code;`
before and after allocating `SIZES`. Require equal final stores and
equal fuel thresholds for the entire prefix. Save the machine proof
with the checked suffix and retain the original exchange refusal for
the placement report.

When [private declarations intervene](tests/runtime/nested_member_read_test.mjs)
between suppliers and the array or record that reads them, check two
moves. For example, change `call; suppliers; gap; reader` first to
`suppliers; gap; reader; call`. Run the suppliers to obtain the store
for the second move. Check that each declaration in the gap can cross
both the reader and the call, giving `suppliers; reader; call; gap`.
A write to a supplier's field fails this private declaration check.

A supplier can also stay in a common prefix. In
`const table = { first: 'one' }; report(0); const rows = [table.first];`,
check the prefix against both schedules, including captured environments,
and run it to obtain the store for the crossing. The required budget
covers both the shared prefix and the moved declarations. If the call
can reach the table, the private read proof fails.

A [retained class](tests/runtime/nested_member_read_test.mjs) can capture the table
in a method before the call. Run the table and class declarations,
then check the array crossing against the resulting store. After this
move the array is adjacent to the class. Check the reverse move of the
class past the array starting from the store containing just the table.
An eager static write to the table fails the private class check.

A computed key such as `[table.first]` can itself be a path to an
own data property. Resolve it against the store at that field and
check its conversion to a property key. When the record and the array
both read the table, run both declaration orders from the shared store.
Require equal final heaps and bindings above both orders' thresholds.
This covers a computed `"__proto__"` data key; the special prototype
initializer uses a different syntax.

For [computed keys](tests/runtime/computed_keys_test.mjs) such as `[small]` and
`[large]`, first run the shared prefix that initializes the two bindings.
Check key evaluation, conversion and the property writes on the reached
store. The table can read private cells that the intervening call cannot
reach. Check the call's captures and close its reachable heap under
references, including the roots. An overlap with either key supplier
prevents this crossing. The same frame protects the new table and the
checkpoint roots on a throw or stop.

For [assignment on a fresh receiver](../checker/Checker/Machine/NullReceiver.lean),
the literal `{ __proto__: null }` allocates an empty object and clears
its prototype in seven transitions. Retain its address, decode the
string key and check the [first write](../EsmSplit/CoreJS/FreshReceiver.lean).
The ordinary lookup sees no proxy, own property or prototype, so it
cannot call an inherited setter. A string right operand gives fifteen
transitions for the assignment. Replay the write in the declaration's
private region and publish the assigned string. The [ordinary object
control](tests/scheduling/adjacent_exchange_test.mjs) keeps its prototype and fails this
check.

For an [enum initializer](../checker/Checker/Machine/FreshEnum.lean) of the form
`(e => (e.k = "label", e))({ __proto__: null })`, allocate the closure
before the argument. A fallback `Kind || { __proto__: null }` requires
the original binding to be private and still hold `undefined`. Check
the actual callee, allocate the parameter cell, write the property,
then read the parameter again. The arrow must return the same receiver.
Replay the closure, receiver and parameter allocations and the write in
that order. Reserve eighteen steps for the nested call; it does not
consume those steps in the caller.

For [ordinary enums](../EsmSplit/CoreJS/Machine/MachineEnumBody.lean),
the fallback object inherits from `Object.prototype`. Check the
initial absence of each key and require an absence promise for that
key across every crossed statement. A numeric member like
`e[e.low = 0] = "low"` needs both `low` and `"0"`. Check the inner
write before using its result as the outer key. Each first write must
leave all subsequent keys absent. Unrelated prototype properties can
change. The [declaration proof](../checker/Checker/Machine/EnumDeclaration.lean)
replays the closure, receiver, parameter binding, writes and publication
in the original region. It applies only while the binding holds
`undefined` and the crossed statements cannot reach that region.

For an [operator expression that reads no cell](../checker/Checker/Machine/ClosedExpression.lean),
reuse the [projection's derivation](../checker/Checker/Machine/Projection.lean).
Its leaves are primitive literals and direct reads such as `Math.PI`, each
backed by a host promise that survives write filtering. A binary operator
finishes its left operand before the right, applies the model's own `binop`
to the two values and adds three transitions to the operands' costs. The
derivation refuses an operand that needs ToPrimitive, an operator that throws
or stops, and every comparison, which can consult the host's object
classifier. The result has the same value and cost in every store, so fuel
monotonicity proves [locality](../checker/Checker/Machine/Region.lean) without
inspecting the intermediate steps. The [schedule check](../checker/Checker/Schedule.lean)
nominates these declarations with the same derivation. The
[controls](tests/runtime/host_profile_test.mjs) move `2 * Math.PI` across a
host call and refuse a missing promise, a method operand, an object with
`valueOf` and a BigInt mixed with a Number.

The [symbol rule](../checker/Checker/Machine/Symbol.lean) distinguishes two calls
with a literal string argument. Each [Symbol](tests/bindings/fresh_symbol_test.mjs) call
allocates a distinct identity in its declaration's region. A
[Symbol.for](tests/runtime/symbol_registry_test.mjs) call returns the registered identity
for that string, without a fresh allocation. Both checks require the
corresponding host promise after filtering writes.

For a block of declarations moving to the front, split the source before
the first moved declaration. Check both lists of linked units against the
rotation. Prove the crossing of the first declaration over all the preceding
statements, then repeat from the state left by that declaration. Check
reachability again at every step: an earlier initializer may have stored a
reference to the next declaration. The required budget is the maximum of
the individual declaration budgets.

For [Object.freeze](../checker/Checker/Machine/Freeze.lean), resolve the promised
method before evaluating the argument. Retain the receiver on the call
stack and the address from the record allocation through the last field
write. Check the actual freeze operation on this record, including the
descriptor changes and the return of the original address. A non-root
address lets the checker transport this write to every admitted world.
The [controls](tests/runtime/object_freeze_test.mjs) distinguish this case from an
existing receiver, an effectful argument, a shadowed binding and a method
that could have been replaced.

The same [single crossing](../checker/Checker/Host/Rotation.lean) also handles
a fresh record moved ahead of `var saved = Object.defineProperty`.
It checks the lookup's captures against the private region. A successful
lookup keeps the full post-state; an abrupt lookup keeps its observable
heap and queued roots. No assumption about the method's stability is
needed. The [extraction test](../checker/Checker/Reached/Test/FieldsTest.lean) checks
the saved observation and rejects a peer that reads the record itself.

For a [sequence of string declarations](../checker/Checker/Host/Crossing.lean),
check each expression in the state left by its predecessors. Every binding
it reads must be initialized and preserved by the call; it may be mutable.
The [expression proof](../checker/Checker/Machine/Projection.lean) uses ToString
on a primitive string and ApplyStringOrNumericBinaryOperator on primitives. Each adjacent
move preserves the call's visible exits and its entire normal result.
Compose those moves before checking the common suffix. The
[template fixture](../checker/Checker/Reached/Test/FieldsTest.lean) computes
`[item]:item` and rejects reading the prefix before initialization.

### Existing proof routes

[Schedule](../checker/Checker/Schedule.lean) aligns both installed orders. The
[comparison](../checker/Checker/JointDecision.lean) derives one prefix equation.
It checks identity, captures and multiplicity on the actual orders,
including the unchanged suffix. [Spread alignment](../checker/Checker/DenseDecision.lean)
can permit a redirected operand under native iteration. That permission
alone proves no equality. Both orders resolve the operand at its use,
and the arrays they allocate must agree. The [record control](../checker/Checker/Test/RecordRotationTest.lean)
rejects redirecting an ordinary record read even to an equally labelled object.

[Compose.scan](../checker/Checker/Machine/Compose.lean) stops at the first row
without an exact transition. Compare the maximum threshold and the complete
successor state of the two explained prefixes. Require the remaining rows
to commute from any incoming state, keeping unknown actions in order.
The [mixed cut](../checker/Checker/Test/RecordPrefixTest.lean) exchanges an allocation
and a property read with an independent marker, then crosses two scalar
writes beyond an opaque conditional. Reading the object too early fails.
Where a uniform frame is insufficient, the [crossing proof](../checker/Checker/LinkedExchange.lean)
has to establish equality at every relevant state reached by the prefix.
The same lift checks exports, restores the suffix, and handles fuel zero and one.

Discarded reads, allocations, classes and declarations use these same row
laws in either order. [Comma expressions](../checker/Checker/Test/MixedSeedPivotTest.lean)
can nest: each leading number adds three transitions before entering the
right operand. Check that entering the operand as a statement would use the
ordinary discard frame. Reuse its proved post-state. A changed read of an
uninitialized binding fails. [A single bound](../checker/Checker/Machine/Test/LiteralScriptTest.lean)
can miss the six-tick difference between exhausting fuel and throwing.
The comparison reports `all-outcomes` when it establishes the full family.

The [host frame laws](../checker/Checker/Host/Preservation.lean) compare results
above a sufficient bound. [Composition](../checker/Checker/Machine/Batch.lean)
restores the checked suffix once. This evidence supports an observation.
For example, a script moving a private declaration past a throw
must account for the thrown value and any visible effects. After exact exchange fails, compare the installed
schedules using the machine. Check exports and the link boundary before
saving an observation. Use the structural checks only to diagnose an
unproved exchange. The [same traversal](../checker/Checker/Machine/Compose.lean)
accumulates either exact thresholds or sufficient bounds. A normal
completion feeds the entire state to the continuation. A throw stops
both runs at their respective frontiers.
Compare the actual target rows and their captures, the suffix and export cells.
This matters even when the machine cannot reach the suffix. Store the
resulting observation with the verdict. [Preview](../checker/Checker/PreviewReceipt.lean) can reuse
that observation, but only a family can transfer a startup checkpoint.
Without one, [window replay](../checker/Checker/Deployment/Startup.lean) runs
the candidate. [Publication](Cli/Main.lean)
combines [file checks](../EsmSplit/ModuleFiles.lean),
[selector realization](../checker/Checker/Selector/Realization.lean) and
[readback](../checker/Checker/Graph/Readback/Trace.lean). These are separate
pieces of evidence. The proposed scan and its composition proof are
not established by these routes.

For one inspected batch, index the [installed receipt](../checker/Checker/Installed/Exact.lean)
by the **installed baseline and candidate**. Require entry export identity,
machine equality before jobs for every admitted world, display and fuel,
and preservation of all original modules' public bindings. An ordered witness
must cover the full schedules at fuel one, even if their active rows agree.
With these facts, transfer a completed source startup or an original
module's live-cell observation. [Strict readback](../checker/Checker/Installed/Readback.lean)
also requires an independent decode and reinstallation of that exact target.

A [missed reply](../checker/Checker/Machine/MissedReplyCheck.lean)
that yields different observed values after the drain at `n + 8` rules out
the family if the distinguishing world is admitted. Refuting structural
order also requires compatible active scopes.

The [inspected receipt](../checker/Checker/Installed/Readback.lean) uses the installed
pair and its export gates. [CommonNext](../checker/Checker/Common/Next.lean) stores
the machine checkpoint directly. Graph construction still requires recursive
row equality in `MoveProof.behavioral`.

The [moved-write control](../checker/Checker/Machine/FuelBoundary.lean)
executes the branch before the write in the source and after it in the candidate.
Both arms cost the same number of machine ticks. Below budget 16 both schedules
exhaust their fuel; from 16 onward both reach the same state with the exported
cell `live` set to `true`. Equality before jobs gives equality through FIFO drain
at each budget. A separate source run proves normal startup at reference fuel.

**Promised worlds (test only).** Reading `Object.defineProperty` before
`const key = true` can stop on an unanswered host reference. Swapping the
rows leaves `key` initialized at that stop, so the unconditional checkpoint
cannot hold. [ResultFor](../checker/Checker/Common/Validator.lean) fixes the batch's
promises before validation. It certifies the same entry exports and equal
machine checkpoints at every display and budget in each admitted world.
An unconditional result restricts to any such family.

Pass the effective promises after write filtering to
[CommonValidator.checkFor](../checker/Checker/Common/Entry.lean). It recognizes a
swap of the first two slots with an unchanged tail. If both captures are
available, it selects their guarded view. Other schedules and unsupported
captures use the same chooser as the unconditional check. The selection
precedes the scan; a refusal never restarts classification.

The [leading capture check](../checker/Checker/AdmittedCaptureCut.lean) reads the
first two source slots through the aligned occurrence map. Each declaration
must pass its descriptor and destination checks in the linked ready state.
The selected view scans their footprints once, with every later row a
barrier. While both declarations are enabled, no row has run. Their pair
law therefore applies at the original start. Failure ends this check.

Pass the admitted machine checkpoint to `BatchAttempt.installedExact`; the
inspected attempt already identifies the entry and original public exports. The
deployment must still admit the promises and complete source startup at
the requested display and bound. This proof supplies neither an
unconditional saved machine route nor a decision to retain requests.

Keep the selection and publication gates separate. A fixed plan's receipt
does not choose a retry or produce a new graph. The raw placement concerns
the original graph and the accumulated requests; reinstallation must identify
its candidate. Strict readback still needs the independently decoded program,
that installation equality, and a normal source run at the final display.
Two equal throws satisfy exactness but cannot certify normal startup.

A primitive literal takes one transition to put its value on the pending
frames. [Ordered declarations](../checker/Checker/Ordered/Execution.lean),
[projections](../checker/Checker/Machine/Projection.lean) and
[static fields](../checker/Checker/Machine/ClassStatic.lean) use the same
[machine law](../EsmSplit/CoreJS/Machine/MachineExpression.lean). An empty expression
stack still needs a tick to return the value. For a throw, use the throw frame:
[the private-write check](../checker/Checker/Projected/Stop.lean) compares the
thrown value and reachable state, including queued callbacks. A callback
that captures the changed cell defeats that frame. The check proves a common
observation, not equality of private cells or a successful startup.

[ReadEval](../EsmSplit/CoreJS/Machine/ReadEval.lean) records the live cells
an expression reads in a fixed environment. Replay needs agreement on those
bindings, including initialization and mutability. Each run keeps its own
state and takes the same number of transitions, even across host worlds.
Copying an object reference needs no heap lookup. Adding that object could
call user code, so the direct binary rule rejects it.

For an allocating initializer, use its checked machine budget and compare
the two throws at sufficient fuel. In the [array fixture](../checker/Checker/Test/PrivateThrowPivotTest.lean),
`throw true` completes at four ticks while `const hidden = [null]` still
exhausts that budget. Both executions throw at the larger bound. Uniqueness
of machine endings and a frame over the actual heaps give the same preview
observation without implying a common four-tick result.

**Evidence gates.** All changes of order use the same prepared schedules.
An exact judgment requires all-budget agreement. A preview can retain
a sufficient-bound proof and the failed exact obligation. It cannot
supply the missing machine family to strict publication.

Spreads and ordinary aggregates use the same
[state and cost comparison](../checker/Checker/Machine/Compose.lean). The resulting checkpoint covers
every machine budget through the common suffix and FIFO drain. The
[placement fixture](../checker/Checker/Test/DensePlacementTest.lean) uses it to transfer
normal startup at 128 ticks. In the [two-table fixture](../checker/Checker/Test/DenseDecisionTest.lean),
the reached exchange exhausts at 18 ticks and completes at 19.
A spread checks the current object and its native iterator at the point
of use. The [redirect fixture](../checker/Checker/Test/DenseRedirectTest.lean) accepts
two equal empty arrays as suppliers for a second spread and rejects an
empty array paired with a nonempty one in either direction.
The schedule retains this machine proof for every admitted world.
Ensure the [production and fixture paths](PLAN.md#stage-a) use the same
checked artifact.

The [residual scan](../checker/Checker/RotationObservation.lean) retains opaque
actions in order. To advance a later declaration, prove that it commutes
with **every** pending action, including the effects visible on abrupt
exit. Otherwise keep the declaration pending too. Use the reached heap
to check which closures and aliases can observe the declaration. Compare
the final stores and the complete residual words, including scopes.

For [subclasses between calls](tests/runtime/nested_member_read_test.mjs),
resolve the parent after creating the child's name binding. The
[heritage check](../checker/Checker/Machine/Derived.lean) requires an ordinary
class constructor with its own data `prototype` holding an object.
Run the intervening class declarations before the first call in both
orders, checking that the call cannot reach the parent or children.
Compare the array of field reads across all pending calls together. Each
call must preserve the source table, the resulting array stays private
and the calls keep their order. Deferred fields on a parent run only
when an instance is initialized.

For [linked factories that store callbacks](tests/runtime/nested_member_read_test.mjs),
resolve the callee binding before evaluating the arguments and check the
function object at dispatch. The [machine proof](../checker/Checker/Machine/Factory.lean)
replays argument allocation, function entry and the allocation-only
return. It charges for hoists but leaves their bodies for later calls.
Move the field reads past the intervening report in the state reached by
the factory. Then compare both orders around the factory, including
the returned object and all captured cells. A factory that runs a
callback while building its result does not pass this check.

For [a constructor receiving an array of fields](tests/runtime/nested_member_read_test.mjs),
the [machine reduction](../checker/Checker/Machine/ArrayArgument.lean) resolves
the global reference first. A returning lookup preserves the private
bindings and their heap objects. Check every argument read in that store,
excluding the moved declaration's region. After the array allocation
the constructor receives only the resulting values. Require them to
stay inside the constructor's accessible regions. A private table
supplying strings can remain hidden even when a hoist captures it.
An exported callback that exposes the table through an earlier call
invalidates the isolation check.

For [a dense spread crossing a hook](fixtures/array_spread/reacquired.mjs),
check each source array in the store reached by the earlier declarations.
The hook must be unable to reach the source binding or the array.
For a local hook that appends to `events`, protect the destination and
the regions of the names captured by the array expression. Check each
read against this set and the hook's capabilities against its complement.
The hook can change `events` if it has no path from there into a protected
region.
Check the native iterator and its `next` method, and require the
native array iteration promise to seal both prototype descriptors
across the hook. A crossed store to `next` through an unresolved
receiver can replace the iterator method even when it cannot reach
the source array. Decline that frame for a matching or unknown key.
The [iterator controls](tests/scheduling/initializer_effects_test.mjs) replace the
descriptor through an alias and require a schedule refusal before
startup. Reserve enough machine steps for every index and
the final iterator result. A returning call therefore gives the same
array contents; a stop can omit the private allocation.

A stable property read and a call through that property have different
machine costs. For example, reading the promised `Symbol.for` costs seven
transitions; calling it with one string literal costs thirteen. The
[machine law](../EsmSplit/CoreJS/Machine/MachineStableIntrinsic.lean) accounts for
the receiver, observed property, argument and saved continuation. The
[projection checker](../checker/Checker/Machine/Projection.lean) uses the selected
descriptor from the effective promises; a written binding, a written
method or a key needing conversion cannot justify this call.
[Registry declarations](../checker/Checker/Machine/Test/RegistryTest.lean) exercise
the live destination and the completion boundary in either order.

In `const seed=7; const marker=true; var saved=Object.defineProperty;`,
moving `saved` first needs no list of positions. The
[composition check](../checker/Checker/Machine/Compose.lean) runs each order from
the link state and answers the read from the effective promises. Both orders
must reach the same state at the same threshold. Filtering either the
Object binding or its defineProperty observation leaves the read unanswered,
so the check fails. The rotation to `marker, saved, seed` works the same way.
The [test](../checker/Checker/Test/PropertyReadTest.lean) covers both rotations in
both directions, with and without the promise.

For arrays reading numeric bindings or own properties, the
[linked checker](../checker/Checker/LinkedExchange.lean) compares both
actual prefixes, including allocation and every element read. [The move test](../checker/Checker/Test/MoveTest.lean) exchanges
`[n, n]` with a number and `[box.item.n]` with a literal array.
Removing the supplier or redirecting the destination to the peer's
cell fails the comparison in the linked state.

[Conditional assignment](tests/publication/static_graph_test.mjs) uses the actual
`if (true) state = 1` row. The machine charges three transitions before
the assignment and checks the writable destination at the reached state.
A separate constant can cross it. Moving `const snapshot = state`
before the assignment changes the result and fails the check.

For `7; const box = {};`, the [move test](../checker/Checker/Test/MoveTest.lean)
requires the first completion at six ticks. The discarded number and
allocation cross only after comparing both machine prefixes. Replacing
the number with `throw 7` exposes the different heaps.

[Local catch](../checker/Checker/Test/CaughtAllocationTest.lean) moves a call that
catches and returns its own value past `catalog` and the array
`[catalog.active.label]`. Compare the original prefixes including the
call, record and nested read in the order actually reached. The
[linked checker](../checker/Checker/LinkedExchange.lean) compares the machine
threshold and final store in both orders. The linked programs exhaust
at 28 and finish at 29. Rethrowing instead leaves two extra objects in
the record region in the moved order and fails the check. The ordinary
allocation rule disables native spread. Applying it with iteration
enabled let a discarded array cross `[...empty]` without the native
iteration promise. [The installed spread control](../checker/Checker/Test/MoveTest.lean)
requires that promise.

[Lexical crossings](../checker/Checker/LinkedExchange.lean) resolve reads and
writes to cells and reject conflicts. Both orders must initialize the
reads in their own prefixes and have the same machine threshold and
result. For `seed, copy, left, marker, right`, moving `right` across
`marker` works with either input. It may then cross `left` if it reads
`copy`, but not if it reads `left`.

[Prefix checks](../checker/Checker/Test/LinkedExchangeTest.lean) replace `marker` with a
copy of `seed`: initializing another binding leaves that read in the temporal
dead zone. [Staged moves](../checker/Checker/Installed/Test/PropertyReadTest.lean) check
both rotation directions and the identity of the exported function.

A [reached record](../checker/Checker/Reached/Record.lean) allocates one fresh receiver.
Each data-property definition uses the preceding state and preserves the objects
and bindings that existed before allocation. The last definition of a repeated
key wins. Publication still requires a writable binding for a `var` assignment.
The field read must reach that receiver's own data descriptor, even if another
object holds the same value. For one-transition field values the declaration
costs six ticks per property plus six for setup and publication. The
[boundary test](../checker/Checker/Reached/Test/FieldsTest.lean) checks the last short budget
and the effects retained when publication throws.

Once the arguments have been evaluated, [the machine constructor proof](../EsmSplit/CoreJS/SetConstructorFrame.lean)
preserves the earlier state through construction.

## Design updates

[Summaries](#statement-footprints) now cover literals with more than 16,000
elements, up to a cap of 1,048,576 steps. The step limit used to be the same
for every statement.

An interval whose static scan fails is now settled by one comparison of the
[composed summaries](#statement-footprints) of its two orders. Before, each of its
inversions was a separate proof, and each proof summarized the earlier rows of
the interval again. Reversing 128 property writes took over a minute that way,
which is why intervals with a literal property assignment had their own scan.
That scan, its property frames and their exchange law are gone. Pair replay
remains for refusals and for intervals where a row has no summary.

The static region rule for one pair is gone too. Only a literal
[past the step cap](#statement-footprints) still needed it.

A [summarized row](#ahead-of-host-calls) can now move ahead of host calls. This
rule comes before the older ones, which each recognize one statement shape. It
also accepts rows they refused, such as a local call that updates private
state. That call may even pass a read of a built-in that no promise fixes. The
result is then `up-to-stop`, not `all-outcomes`. It replaces the two older rules
for declarations that read outer bindings. The other older rules remain for
rows it refuses, such as a read of a promised built-in or a statement without
a summary.

[Budgets](#promised-answers) for completed prefixes now come from summaries
first. The rules by statement form in `MachinePrefix.formRow?` and
[Statement](../checker/Checker/Machine/Statement.lean) remain only as a fallback.
A prefix now also passes a statement such as `if (flag) Math.PI;`, or a local
call that reads a promised built-in, which had no rule.

[Window replay](../checker/Checker/Deployment/Startup.lean) used to justify a
placement known only up to a stop by swapping statements one pair at a time at
one budget, with a separate rule for each statement shape. No other caller
needed a proof at a single budget, so that route is gone. Replay now runs the
candidate once. The saved proof already equates normal endings, so completion
at the source's budget is all that was missing.

The swap rules for single statement shapes that this route used are gone too.
`MachineExchange` no longer runs a prefix and then tries a literal, a binding,
a writer call, a reset or a region-local constructor in turn. Tests of those
shapes now check the [linked cut](../checker/Checker/LinkedExchange.lean) or
the composed summaries of whole rows. Both hold at every budget.

A refusal used to name the adjacent pair where the last proof stopped. That
pair depends on how the remaining units line up, so either unit can be
incidental. [`hostOrderConflict?`](../checker/Checker/Schedule/Capture.lean)
now looks for a unit that one of them really cannot cross: both read a global
as their first action, and no promise fixes either global. It only explains
the refusal.

[Summaries](#promised-answers) can now depend on how the host answers a read.
The answer is one more input, next to bindings and objects. An adjacent
exchange in `JointDecision` therefore records whether it relied on a named
promise. Before, only completed prefixes could. A read of a promised global or
intrinsic property now has a summary, including inside a called local function.
So does a call or construction of an intrinsic that CoreJS evaluates itself, such
as `Symbol.for("node")` or `new Map()`.

[`EquivalentPublication`](Cli/Application/PublishGraph.lean) now quantifies
over `HostPromise.Worlds` of the promises named on the command line. The proof
already carried them; publication used to require that there were none.

[`checkUnder`](../checker/Checker/Schedule.lean) tries every comparison before
it looks at syntax. `throwingAdvance?` used to refuse a schedule when no unit
of a crossing looked safe to run early, even if
[`HostRotation.batch?`](../checker/Checker/Machine/Batch.lean) could prove it.
It now only explains a refusal. `batch?` returns the pair it stopped at, and
the refusal reports that pair.

[Symbols](#unknown-values) replace `linkedAt?`, which swapped two copies or
literal allocations by their syntax. `LinkedExchange.stepAt?` now tries only
composed summaries and the private reset. The replaced rule also stopped at
a literal expression or allocation between a lexical writer and its reader.
Summaries carry the value past both. The
[interval scan](../checker/Checker/StaticSegment.lean) still uses the binding and
region frames, because it checks many rows without a concrete store.

Pairs with known inputs now compare [composed summaries](#statement-footprints).
This replaces `prefixPair?`, which ran both orders under one execution rule
per statement shape and needed every earlier statement to have such a rule.
`MachinePrefix.compareBudgets?` still serves placements and host crossings.
Summaries now cover own property writes, regular expressions, sparse
arrays, accessors and classes.

[Statement footprints](#statement-footprints) replace `KeptCrossing`, which
matched `const x = f()` with a constant body next to a literal declaration.
The same law now covers variable writes, property reads, allocations and
calls on either side, including after an opaque host call. To support it,
[`Preserves`](../EsmSplit/CoreJS/Footprint/RegionFrame.lean) also records that
execution keeps every binding's mutability and every other row's size.

[Host-free statements](../checker/Checker/Machine/HostFree.lean) replace
separate laws for a forwarded closure, a caught throw in an arrow, one- and
zero-argument calls and a literal `if (true)`. Those laws matched the body
and carried counted costs. The interpreter reproduces their thresholds (17,
29 and 22 ticks) without them. It reads the probe state only for operations
proved equal in every world. In particular a root object write is excluded:
the probe seals nothing, but another host may.

[Authored trials](Cli/Application/RunAuthored.lean) defer `GraphState.init`
until a proposal reaches linking. The batch shares its result and the
equation identifying the initial state with the fixed input. Every proposal
still checks its own candidate link. In a synthetic batch, 16 proposals
moved one declaration to different owners. The entry imported a sum from
a provider with 128 dependencies. The [baseline](https://app.buildbuddy.io/invocation/ae3c28c3-fcea-41aa-8736-bc74609d59d6)
and [optimized run](https://app.buildbuddy.io/invocation/1a1e555c-5416-4018-bf11-10fc76c28ef9)
produced byte-identical output. Callgrind measured a drop from 16
initializations to one, from 4,160 calls to `Program.resolveImportCellWith`
to 2,225 and from 791 million instructions to 571 million overall.

The [machine job laws](../EsmSplit/CoreJS/Machine/MachineJob.lean) describe
the production FIFO drain, including failures. A
[checked job](../EsmSplit/CoreJS/Machine/CheckedJob.lean) additionally
asks whether the head and observed queue boundaries match the graph
client's expectation. The client retains that proof without choosing
which job runs. The machine job axiom audit covers both modules.

[Schedule](../checker/Checker/Schedule.lean) checks both linked orders and
their entry exports. [Composition](../checker/Checker/Machine/Compose.lean)
scans from the linked state. If only one order completes an occurrence,
hold that occurrence in both orders and scan again. Each further pass
must grow the held set. IDs select occurrences; the proofs check the
statements, captures and actual machine states.

For exact agreement the two prefixes must have equal exhaustion thresholds
and successor states. Check the remaining crossings at that successor.
A static segment certifies independent writes together. Other crossings
need a proof at every state reachable through their preceding actions.
[Unit matching](../EsmSplit/CoreJS/Equivalence/UnitMatch.lean)
checks syntax and captured cells first. A single row or adjacent exchange
can use direct binding lookups for up to two free names per statement.
Longer schedules and larger capture sets use scope indexes, which subsequent
rows reuse while their bindings stay equal.
The [lift](../checker/Checker/Machine/Schedule.lean) checks the suffix, first tick
and empty schedules before saving an all-budget proof.

When checking the reordered segment against the target, [scope
compatibility](../checker/Checker/Ordered/Execution.lean) reuses the last
environment comparison while both schedules stay in their respective
scopes. Each statement still needs its own scope proof if those environments
differ. The check of syntax and captured cells runs first as before.

For a preview, the [same alignment](../checker/Checker/RotationObservation.lean)
can also advance past a pending action with a frame proof. The
[remaining moves](../checker/Checker/Machine/Batch.lean) start from the jointly
reached state. A call can use a supplier that already ran, or one whose
completion and independence are certified in its pending prefix.
Two terminal runs may instead agree on the observable exit, including
queued callbacks. Keep the exact refusal with this weaker observation.

`--equivalence-only` publishes with either strength, so every layout check
tries the exact family first and then the observation. A layout reached by
[later moves](tests/runtime/host_profile_test.mjs) can be exact even if an
earlier one was not. The [publication gate](Cli/Application/PublishGraph.lean)
independently requires the machine proof for the staged files, at
`upToStop` or better, in every world. [`Exposed`](../EsmSplit/CoreJS/Observation/HostObservation.lean)
roots its heap view in region 0 (built-ins and the global object) as well
as handed objects and the thrown value. Each frame proof must therefore
show that the region it hides is outside the realm and unreachable from it.

The [script fixture](../checker/Checker/Machine/Test/LiteralScriptTest.lean)
checks that a list of moves alone cannot supply preview evidence.

[Graph replay](../checker/Checker/Graph.lean) composes one transition invariant per
successful operation. [Publication](Cli/Application/PublishGraph.lean)
keeps the selected tree, reinstallation and preview evidence tied to one
decode. The [staging fixtures](../checker/Checker/Graph/Test/Staging.lean) reprint
every part and use the same verifier with no imported writer allowed.
The [authored entry](Cli/Application/RunAuthored.lean) supplies
[selector-derived comments](../checker/Checker/Selector/Comments.lean).
The common publisher receives comment text by source position.

Recheck `graph_realization_axioms_test`, `keep_going_test` and
`registration_frame_test`.

The authored CLI shares a deferred rename scan per chunk. A placement
with renaming off needs no such scan. [Measurements](../integration/library_splits/PLAIN_COST.md#machine-cli-scan-bindings-on-demand)
cover both modes on full entries. Recheck binding witnesses, rename
readback and the physical output with `binding_rename_witnesses_test`,
`operations_rename_readback_test` and `corpus_emission_test`.

[Refusal diagnostics](README.md#certified-startup) preserve evidence from
both checks. A failed schedule proof can coexist with a public export
mismatch. On this path [the graph checker](../checker/Checker/Graph.lean)
compares resolved binding lists while collecting back edges. It only
reports a mismatch when both resolutions succeed and the lists differ
up to permutation. A strict startup refusal reports the first failed
gate, with separate labels for machine fuel and both timers.

[Indirect writes](tests/corpus/corpus_captures_test.mjs) can occur in an accessor's
`[[Get]]`, a callback's `Call` or `ToPropertyKey`. Running the result module
first changes the snapshot from 0 to 1 in Node. Running the capture module
before a callback replaces `Object.defineProperty` saves the native method.
The checker refuses these orders. Crossing an unrelated marker also lacks
an all-outcomes proof for these initializers. Key conversion and writing
the built-in stop the reference run even in source order.

The [counter proof](#after-drain) now exposes the observations implied by
a successful source exercise. Each `ThrowRead` uses the successor of the
raw throw. Rolling back either write would break the next `Reading`.

The recursive evaluator and depth-indexed schedule proofs have been
removed. The [machine](../EsmSplit/CoreJS/Machine/Machine.lean) runs the linked
units and drains the job queue. The [guarantee audit](../debug/guarantee_audit/README.md)
and [sparse schedule controls](../EsmSplitTest/SparseMetadataPaddingTest.lean)
now check the same execution model as the CLI. [Split linking](../EsmSplit/CoreJS/SplitScopes.lean)
and [placement](../checker/Checker/Ordered/Placement.lean) remain separate from
the proof of execution.

[Await handlers](../EsmSplit/CoreJS/AwaitQueue.lean) use the active
region directly: the first allocation preserves the heap and cell row
bounds needed for the second. The FIFO and retained-frame proofs still
check the actual allocated handlers. Object identity, strict arguments
and WeakSet proofs use the shared allocation frame.

The [custom move](../EsmSplitTest/CustomMoveExample.lean) swaps two Boolean expression
statements even though the generic syntax test refuses the inversion.
[Linked scopes](../EsmSplit/CoreJS/SplitScopes.lean) give both statements
their original IDs in the requested order. The machine proof compares
every budget, including exhaustion, then applies the same job drain.

The [guarantee audit](../debug/guarantee_audit/README.md) compares
machine runs. A missing import and an infinite loop agree on normal
results and user throws. Only the import reaches a stop. A missing
binding and a user throw of the same message have different exits.
The [reachability examples](../EsmSplitTest/ReachabilityExamples.lean) exercise the
machine call and construction functions, including reuse of a handed
object through two bindings.

[Padding a sparse schedule](../EsmSplitTest/SparseMetadataPaddingTest.lean) with a
trailing empty block preserves the live address of `x` but adds a heap
region. At two machine ticks the declaration finishes and the block
exhausts the budget. At eight ticks both finish with different states.
The same extra region survives a throw or a stop before the block.
The proofs use the actual links and the machine's empty job drain.

The [budget control](../EsmSplitTest/ProjectionBudgetTest.lean)
uses the machine projection to propose a string literal, then restores
the original row when the other side did not fold it. At four ticks the
literal finishes while the original addition exhausts its budget.

The [order-preserving constructor](../checker/Checker/OrderPreservingSplit.lean)
checks placement, then compares linked starts and requires machine
evidence for the scopes of the active rows. At one tick it checks the
original first actions, including inert declarations. Equal states before
jobs give equal results after the drain at every budget. This also supplies
the normal-completion guarantee. The [constructor fixture](../EsmSplitTest/OrderPreservingSplitTest.lean)
uses that same comparison for source IDs 0 and 2, checks the partial state
after an unbound read, and rejects an export redirected to another cell
that holds 42.

[Statement footprints and order](../EsmSplit/CoreJS/SplitFootprints.lean)
depend on the plan and the syntax of each linked declaration. Both the
[ordered split](../EsmSplitTest/OrderedRegionTest.lean) and the
[retained reader](../EsmSplitTest/HostDispatchClientTest.lean) check these premises
before running the machine. The ordered split checks the exported
result cell and partial state after a throw, and rejects a reversed
provider order even when the same statements are present.

The [schedule checker](../checker/Checker/Schedule.lean) uses the same machine
proofs whether the caller supplies programs or a checked pair of links.
The recursive pivot checker and its separate completion, class-alias
and enum proofs have been removed. A refusal from `pivotFailure` explains
a failed exchange; it supplies no evidence for moving a declaration.
The [record fixture](../checker/Checker/Test/RecordRotationTest.lean) uses
`checkMoveSchedule` to accept a read through the original import and
reject a redirect to an equal-valued copy. The [field fixture](../checker/Checker/Test/FieldHelperTest.lean)
checks the class alias through `HostRotation.classAlias?`. The machine
[enum proof](../EsmSplit/CoreJS/Machine/MachineEnumBody.lean) still has to
justify each assignment and the factory's return value.

An undeclared request used to send the whole batch through a second planner
that rebuilt each intermediate layout. A batch now requires a request list
for every target and a supplied or persisted row for every existing module
of each touched file. Inspection and application use the same final layout
planner. The [forwarding control](../checker/Checker/Test/MotionBoundaryTest.lean) selects
original ordinal 2 from a new owner; omitting its empty target list or
selecting stale ordinal 1 instead identifies the second move.

A `var` destination in a swap after an async call needs to be writable at the
swap, even if the call changed its value. The [machine frame](../EsmSplit/CoreJS/Machine/MachineCallIsolation.lean)
preserves initialized, mutable bindings at every budget. A successful linked
prefix transports that guard from the linked start; exhaustion does not reach
the swap. The [alias fixture](tests/scheduling/machine_exchange_test.mjs) exercises this for a
`var` literal and a `var` alias, and rejects a write redirected to a lexical
destination. Reading the alias source and proving independence remain separate.

[Schedule preparation](../checker/Checker/Schedule/Prepare.lean) checks a dense
slot bijection in both directions before considering reordered code. The
[frontier](../checker/Checker/StaticSegment.lean) consumes that inventory, or a
separate view for an outstanding suffix. Map the actual source rows
through the inverse table and compare them with the actual linked target,
including scopes. No sort or insertion plan is needed for a successful
binding scan.

[Binding analysis](../checker/Checker/Machine/LiveBindings.lean) tracks which
cells are initialized on every successful path. A lexical write after an
unknown branch establishes a new fact. Another independent write keeps
it. A barrier discards the lexical facts. A writable linked cell stays
writable but its value can change. Derive a frame in the actual store,
including any read needed to guard a mutable destination. The
[transfer theorem](../checker/Checker/Machine/Frontier.lean) transports both
readiness of the remaining rows and the exact result, including exhaustion,
through each inversion in the proof. A reversal of 256 reads from the
same mutable cell uses no runtime list of 32,640 exchanges. Moving the
supplier past a read fails the scan. Check `operations_static_segment_test`,
`record_prefix_test` and `operations_static_segment_axioms_test`.
In a temporary instrumented run of `checkLinkedMove` after a conditional,
the 256-copy case took [1.855 ms](https://app.buildbuddy.io/invocation/ecb41fae-e8f2-4371-b53b-216870538cdc)
versus [3,909 ms](https://app.buildbuddy.io/invocation/66ce30f6-3d8b-4919-a602-c9867ab5d2ba)
with pair replay. Both obtained all-outcomes. These single samples exclude
linking; the regression checks the certificate, not the wall clock.

[JointDecision](../checker/Checker/JointDecision.lean) closes the outstanding
occurrences at rank boundaries. When the first k source rows have ranks
at most k, no inversion crosses that cut. Check the actual slices and
compose their equations with `join`. Each interval inherits the facts
proved after the source prefix. Its dependency proof discharges every
inversion together; only unresolved intervals need individual frame laws.
For example, swapping two allocations after a 128-copy reversal requires
one allocation proof. A dependency in that pair still fails. The report
appends untested pairs from later intervals only on demand.

For a run of fixed points, check the linked rows and scopes directly.
After that check, [`finalFacts`](../checker/Checker/Machine/LiveBindings.lean)
passes the established bindings to the next interval. It uses the same
row rules as the exchange scan and can release each intermediate set of
initialized bindings. If an opaque statement clears the set, later
reads still need a new supplier or an independent link premise.

The same `close` fold serves exact equality and
[preview](../checker/Checker/Machine/Batch.lean). A consumer supplies
four laws: lift an exact comparison, compose consecutive changes, extend
both sides by the same tail and discharge one crossing. For instance, a
preview crossing can introduce a minimum budget; composition takes the
maximum of those bounds. There is no lift from preview evidence to exact
equality.

For an unresolved interval the [planner](../checker/Checker/Schedule/Prepare.lean)
visits the target slots in reverse. Count already visited slots to the left
of the current source slot. Those are precisely the rows this occurrence
must cross on its way to the target. Prepend that descending run to the
plan. A Fenwick tree gives O(n log n) planning time and O(n) storage for
n rows even for a reversal. Replay requests one position at a time. Its
cost still depends on the crossings actually checked and their prefixes.
Successive positions in a rotation often shorten the same prefix. Replay
reuses the first scope index where the bindings agree, then derives the
facts for the actual prefix at each position.
A caller requesting all remaining pairs can force a quadratic report.

The [binding update](../checker/Checker/Machine/Declaration.lean) derives the
threshold, value, destination and read cells of an initializer in the
reached store. GetValue on a name and OrdinaryGet on an own data path
reuse the expression proof. PutValue on a var adds its mutable destination
to the reads. The prefix consumes the resulting budget. The exchange
proof also checks that any copied object is reachable from a read cell.
Replay requires agreement on those cells and on the observed heap.

The [statement rules](../checker/Checker/Machine/Statement.lean) select a budget
at the reached state before the schedule fold. They try a world-independent
derivation first. Only a proof that used host assumptions restricts the
domain. The observation and exact folds consume this same step. Local
suppliers also require a proof of isolation; the budget cannot prove it.

The [region proof](../checker/Checker/Machine/RegionFrontier.lean) instantiates
the same dependency scan as binding writes. Each row must show locality
and successful execution at some budget at its original position. For
a binding use the operand and destination frame plus the binding proof
of completion (including writability for `var`). For an allocation use
the local row proof with its initialized source and region size checks.
Transfer both successful steps across the swap. Monotonicity then
leaves two possibilities at each budget: success with the same state
or exhaustion. Locality transfers success in both directions at that
budget, so exhaustion also coincides.

For ArrayAccumulation, resolve each ordinary element to a literal or a
linked binding. [ArrayInputs](../checker/Checker/Machine/RegionExchange.lean)
replays GetValue in order at the reached state. Each element costs four
transitions, with one for the empty tail. Allocate only after the last
read. Dense and sparse arrays share this proof; the sparse frame keeps
the original elisions. Spread arguments need an iteration proof.

For PropertyDefinitionEvaluation the [row proof](../checker/Checker/Machine/RegionExchange.lean)
allocates a fresh ordinary object before reading the property values.
Each string key and its literal or binding value take six transitions
through CreateDataPropertyOrThrow. Every earlier property is configurable,
so another definition of the same key succeeds. Keep the earlier read in
the footprint even when the later definition replaces its value. Neither
allocation nor property creation changes the source cells.

A copy can supply a later array element or property across other allocations.
Each region proof carries a list of linked source addresses. Both the
pair check and the scan require **every** read to be initialized and
outside the peer's write region. A repeated address can occur more than
once. For each read, use the binding facts immediately after the last writer
to the source region, or the entry facts if there is no writer. Later
writes to other regions preserve that cell. The rank check still keeps
writers ahead of their readers.

For OrdinarySetWithOwnDescriptor on an existing writable own data
property, the [write proof](../EsmSplit/CoreJS/GuardedPropertyWrite.lean)
preserves the enumerable and configurable flags. The result is still
a guarded `writeObj`, including the object’s enumeration revision.
The [global binding case](../EsmSplit/CoreJS/WritableGlobal.lean)
discharges the guard with its own unsealed-global premise.

For an expression statement `base.x = rhs`, the [reached row](../checker/Checker/Machine/OwnWrite.lean)
evaluates the receiver before the RHS and calls PutValue on that saved
object. Both operands must have read-only derivations at the current cut.
Require a non-root receiver, no proxy, array or integer view, and an
existing writable own data property. The machine uses the two operand
costs plus seven transitions for assignment and three for statement
entry, discard and return. Prove exhaustion just below that boundary and
normal completion at it. Fuel monotonicity covers every other budget.

The [linked pair comparison](../checker/Checker/LinkedExchange.lean) resolves
the receiver and RHS again at each position in each order. Compare both
the threshold and the full final state, including heap and binding values.
For `alias = obj`, a read of `obj.y` can therefore move across
`alias.x = 2` even though a read of `obj.x` may change.

When the [interval scan](../checker/Checker/StaticSegment.lean) finds a
dependency or a row without a frame, [the interval driver](../checker/Checker/JointDecision.lean)
compares the [composed summaries](#statement-footprints) of the interval's two
orders. It summarizes each row at the state it reaches in each order, so many
writes to distinct keys of one object need one comparison instead of a proof
per inversion. The result records whether any row used a promise, just as
replay does.

If that comparison refuses, replay the adjacent swaps. Replay summarizes the
earlier rows again for each swap, but it accepts intervals where only some
pairs need a summary, and it names the pair that stops. An existing writable
data property keeps its place in the key order. An insertion does not, so two
new keys on one object never swap.

A [retained call](../checker/Checker/Machine/Declaration.lean) produces the same
update as a nonallocating declaration. It reads the callee cell and the
cells reached through the closure. The heap premise is equality of the
actual function object. A copy can therefore survive a later replacement
of the original binding, but reading the replacement as the callee fails.

[Observation](../checker/Checker/RotationObservation.lean) carries pending rows
and compares actual normal or terminal outcomes. [Completion](../checker/Checker/Host/Completion.lean)
weakens an exact step or supplies a sufficient bound. [Crossing](../checker/Checker/Host/Crossing.lean)
asks for an ordinary step with an isolation proof before considering
host-dependent laws. [Allocation](../checker/Checker/Host/Allocation.lean)
checks which regions are exposed to the whole window.
[Local exchanges](../checker/Checker/Host/LocalExchange.lean) use these facts to
justify moving a row across the window.

When a binding scan finds an overlap, keep the source IDs and access
directions. A later proof can still discharge the interval. Report a
`bindingConflict` only if replay or the completed prefix comparison refuses that same pair. An opaque row
alone cannot establish an overlap. Both a refused move and the saved
exact failure of a preview carry the same evidence; reporting never
runs the checker again.

A unary projection preserves the operand’s read cells and increments
its cost by two. [Expression evidence](../checker/Checker/Machine/Projection.lean)
checks the value equation. The arithmetic and closure proofs transport
that evidence to a state with the same cells without inspecting which
unary operator was used.

For example, `!copy.flag` uses the
[reached expression rule](../checker/Checker/Machine/Projection.lean) for Boolean
negation. Entering the operand and resuming the unary frame cost two
ticks in addition to the operand. Its read cells, heap premise and host
requirements carry through to the declaration. This rule needs an
actual Boolean value; it does not assume truthiness of host objects.

Bounded call exchange uses the saved call's execution threshold.
The destination must still differ from the callee cell. A literal return
can therefore cross a marker at 13 ticks, just as in prefix composition.

A duplicate binding claim carries its source declaration and first
claimant from selector resolution into the rejected CLI verdict.
The reason and selectorFailure both describe that same claim.

For ordered rows with changed environments, use the same
[scope checker](../checker/Checker/Machine/Scope/Check.lean) for direct calls and
other statements. Equal environments still permit arbitrary statements.

The [exchange checker](../checker/Checker/Machine/Exchange.lean) folds the supplied
positions directly into equality at every bound, on linked starts or on every
state. Each fold reports the first failing pair and checks final captures.
The [mixed script](../checker/Checker/Machine/Test/ExchangeTest.lean) needs both
crossings: truncating it after the alias exchange fails the final check.

For a saved call, `const saved = make` retains the closure even if
a later statement replaces `make` with a number. The [shared prefix
test](../checker/Checker/Test/SharedPrefixTest.lean) checks the state after
both writes. The call returning a numeric literal exhausts 12 ticks
and succeeds at 13 in either order with an independent marker.
[Composition](../checker/Checker/Machine/Compose.lean) proves agreement at every
fuel, including both sides of this boundary. The old exchange prefix
required a separate completion proof at the chosen bound and restricted
the declaration kinds. No consumer needs that extra premise. Copying the
callee after the replacement still fails, as does a stale swap index.

Validate any saved or supplied script using the same cursor. Every
position must remove an
inversion of target ranks and the final ranks must be in order. This
also proves minimality without generating a reference script.
For three independent declarations, both shortest reversals
`[0,1,0]` and `[1,0,1]` are valid. Project the submitted positions onto
the remaining rows without changing their relative order. For a compact
run, clip the positions below the cut and subtract the cut from the rest.
Only inspection needs to expand the word.
The [async alias control](../checker/Checker/Machine/Test/ExchangeTest.lean)
changes a suffix capture: at 8 steps the common prefix exhausts fuel, but
at 256 the checker reaches the change and refuses it. An incompatible
prefix fails even at 8 steps.

`const copy = source` can cross `keep(next(), source)`. The declaration
already requires `source` to be initialized in the reached state, so the
call does not have to read it to prove that. The difficulty is the
call's scope. A machine frame treats every reachable cell as writable, so
a frame that protects `source` cannot admit a scope that mentions it.
[Shared reads](../checker/Checker/Machine/LexicalRead.lean) split the
evaluation at each direct
[GetValue](https://tc39.es/ecma262/#sec-getvalue) of a protected cell. All
other work, including iterators, callbacks and throws, runs in a frame
that fixes the cell, so the read returns the value from the start. The
position of the read does not matter. A closure or assignment target
that mentions the cell must fit the frame and is refused. So is a cell
reachable through the heap or a queued job. Object literals and `typeof`
that mention a protected binding are not analyzed yet.

The [general rule](#ahead-of-host-calls) applies this to every summarized row.
The bindings the row needs from the set the calls can reach are the protected
cells. The [controls](../checker/Checker/Host/Test/SharedReadTest.lean) run both
orders for each refusal and check that they differ.

For [the alias extraction](tests/bindings/field_alias_test.mjs), first isolate the
class declaration from the common prologue. Evaluate it at the front
on both sides of the proof. This provides the value of the outer cell
without evaluating the prologue in a sample world. Each prologue row
preserves this cell, the private alias region and the restrictions on
queued roots. At the call, the [rotation](../checker/Checker/RotationObservation.lean)
can replay the alias assignment because its destination is writable
and the outer cell stays fixed. The normal path agrees on the full
state for the suffix. On a throw, only observations agree: the alias may
already have been written. This gives an up-to-stop check.

The [comparison](../checker/Checker/Machine/Compose.lean) records the
completed part of each order and its outstanding statements. A
sufficient-bound proof can reuse that evidence and continue at the
saved state. To evaluate a declaration past a pending effect, require
a frame over every action it passes. Keep an unproved action pending.
No declaration may pass `report(last)` if it changes the argument
from `undefined` to `3`.

The [crossing fold](../checker/Checker/Machine/Exchange.lean) owns the
positions, intermediate order, and first untested position. Each
[local observation](../checker/Checker/Machine/Batch.lean) checks one specified
pair with its actual prefix and tail. Either operand can supply the
frame. Compose adjacent proofs by taking their maximum required fuel.
At a disagreement in the completed prefix the rest of the permutation
is still untested, even if a later throw hides it from a preview.

Hoisted functions may already point at the moved binding before the
first unit runs. In that case, follow incoming references and exclude
the observers along with the binding from each rotation's accessible
heap. Check closure of the remaining heap and every statement in the
prefix and window against that exclusion. In the two-hop regression,
`indirect()` can reach `last` through `read()`; calling it prevents
the move even though the call site does not mention `last`.

For a flat or nested array or record, check the [allocation tree](../checker/Checker/Machine/NestedArray.lean)
at the reached state. For `var rows = [seed.value]`, protect the
input regions and the destination. In [the test](../checker/Checker/Reached/Test/FieldsTest.lean),
an independent call cannot change the projected property. The write
`seed.value = 5` reaches the protected region and prevents the move.

For a fresh record with distinct string keys and closed literal values,
the [literal planner](../checker/Checker/Machine/LiteralObject.lean)
builds the ordered data descriptors once. It checks each decoded key
against a hash set of earlier names. `MachineLiteralBudget.plain?`
proves that each value evaluates without reading or changing the partial
object. `splitField` proves that allocating the extended record gives the
same address and state as allocating the previous record and running
`CreateDataPropertyOrThrow` on the new key in a nonroot region.
`MachineNestedArray.literalRecord` therefore needs one private allocation.
It replays all the individual machine steps, including the key and value
costs. A repeated key, a binding read or a nested allocation sends the
record through the sequential field planner, which can still batch
literal records inside it.

Repeatedly appending to the growing property list took
[7.43 seconds](https://app.buildbuddy.io/invocation/3190c63a-5172-4bc3-ba02-00fcb4a6afcf)
in `MachineNestedArray.planOn?` for a synthetic declaration with 8,192
distinct numeric fields after an independent call. The
[batched plan](https://app.buildbuddy.io/invocation/edfec790-8882-443b-96de-61687aac1921)
took 3.75 ms in the same Lean profiler sweep. Both accepted all six
widths from 8 to 8,192. These timings cover the host allocation planner
alone.

The [declaration checker](../checker/Checker/Machine/Object.lean)
uses the same ordered descriptors and erased `MachineLiteralObject.Writes`
trace. `MachineObject.writesRun` proves the fuel boundary up to the empty
property list. The nested planner consumes its final property step there.
For a declaration, the checker runs the usual four-step continuation on
the finished object, including the destination write. A frozen `var`
still fails. The trace also supplies the publication and region proofs
for declarations with literal names. Computed keys still require the
sequential checker and cannot supply those stronger proofs.

In [five paired Lean profiler sweeps](https://app.buildbuddy.io/invocation/04c0aeff-3138-4ec4-bc7f-bad051383bed)
of `MachineObject.check?` on synthetic numeric records, median time fell
from 822 to 2.76 ms for 8,192 fields and from 43.4 to 0.434 ms for
2,048 fields. The eight-field control took 9.92 and 6.02 µs respectively.
Both versions returned identical fuel thresholds and full states at all
nine widths, including empty and single-field records.

During [host rotation](../checker/Checker/RotationObservation.lean),
try two reusable proofs for declarations crossing delayed actions.
Both use [the same index](../checker/Checker/Host/Allocation.lean) of
direct roots. When an action is delayed, `PeerRoots.extend?` records its
own region and the regions captured by its linked environment. It checks
scope support when extending the index. The single-call fallback can
repeat that check. An unsupported action prevents later use of the index.
The index covers the entire delayed word, even when a new action
invalidates the previous heap proof.

For each proposed envelope, `PeerRoots.check?` checks that it contains
the direct roots and the objects handed to the host. It reads both the
object and binding rows for each included region in the current state.
Every outgoing edge starts in one of those rows, so the resulting
`Access` proof also covers the full store. A closure in a visible row
can still expose a binding outside the proposal and defeat the check.

The frame is the set of regions reachable from the peers' captures,
including region zero and the peers' own regions.
It checks each initializer's reads, destination and required host promises
at the reached state. `Local.inRegion_put` and `Access.put` prove that
updating only a region outside this set preserves closure, even when the
new row holds a function that captures other bindings. The next
declaration can therefore reuse the frame. Delaying another action
invalidates it.

The observation scan checks the initializer, the destination's write
permission and the whole peer frame before it publishes a binding.
`MachineNestedArray.prepareOn?` returns a function that performs the
checked assignment. `HostRotation.prepareAllocation?` checks the frame
and returns a function that also carries its proof to the successor.
`Compose.Driver.scan` calls it once the step has succeeded. The stop
and fallback branches no longer need the old cursor at that point, so
Lean can reuse the cell array when it has a single owner. The proof
transformer for the remaining rows retains only the tick count at
runtime. A failed check still leaves the same reached state available
to the next rule.

The cursor keeps the last [scope index](../EsmSplit/CoreJS/Modules/ProgramLink.lean)
across both successful and delayed rows. `ScopeIndex.of` checks each
row's ordered bindings before reusing the map. A different scope rebuilds
it, and the first binding wins when a name occurs twice. The index supplies
the destination address and the addresses of variable operands, including
those nested inside arrays, record values and arithmetic. The
[operand check](../checker/Checker/Machine/Projection.lean) reads each cell
from the state reached at that point. It still requires an initialized
value and a private region. The planner checks write permission at
publication. Property paths and closure creation keep their own lookups.
[`prepareOn?_indexed`](../checker/Checker/Machine/NestedArray.lean) proves that
the indexed lookup returns the same deferred plan or refusal as list lookup.

A [Lean profile](https://app.buildbuddy.io/invocation/92de8c71-bf7b-4922-9d93-137027c5d03f)
of two synthetic schedules attributed 746 ms and 1.01 s to binding
publication alone. Both interleaved scalar declarations, closures,
records and arrays after an opaque call. One added a host call every
nine declarations. In [CPU samples before the change](https://app.buildbuddy.io/invocation/37530c27-c9aa-4721-b167-e44f7a9b43da),
`lean_copy_expand_array` took 19.6% and 23.2% of samples. With
[deferred assignment](https://app.buildbuddy.io/invocation/8f0cda64-c73a-401b-9d64-f8c87bc1eef5)
it took 8.4% and 8.6%. Execution fell from 3.25 to 2.32 s and from
3.07 to 1.65 s. Both schedules still refused the same requested moves.

On the same schedules with 70-method classes interleaved, a
[profile before indexing](https://app.buildbuddy.io/invocation/7142c210-bc92-4134-8321-3f200f93406c)
measured 202 and 275 ms in publication preparation.
[Using the scope index](https://app.buildbuddy.io/invocation/35824c2e-1e91-400a-8026-01e4b0393e35)
reduced this to 13 and 12 ms, plus about 6 ms per schedule for indexing.
These exclusive times omit initializer evaluation and the final assignment.

A [paired check](https://app.buildbuddy.io/invocation/f34a46aa-5556-455d-aeaa-0956beb5f98c)
prepared 1,200 arrays containing a record whose inner array reads a variable
and its negation. With 7,000 earlier bindings, direct lookup took 36 ms
for initialized inputs and 12 ms for refusals on an uninitialized cell.
Rechecking and using an existing index took 2.3 and 0.36 ms respectively.
This comparison excludes initial index construction. With four earlier
bindings the two versions took about the same time.

A nested initializer keeps the original heap available for fallback.
After its first private write, Lean can reuse the new heap for the
remaining writes if no intermediate replay retains it. Inlining
[`cons`, `array` and `field`](../checker/Checker/Machine/NestedArray.lean)
lets the caller release each intermediate state before the next write.
The replay still proves the same sequence of allocations and property
definitions, including overwrites.

A [profile of 400 plans](https://app.buildbuddy.io/invocation/332aa8d3-36fe-4f72-b324-f33c3cc4c5ad)
with eight array-valued fields and 12,000 extra heap regions took
103–110 ms. Adding a final read of an uninitialized binding took
105–106 ms and refused every plan. [With inlining](https://app.buildbuddy.io/invocation/ebad2c2b-5642-428f-866c-473c3ba315a3)
both cases took about 8 ms. A single closed field still took about
5 ms, including the initial copy of the shared heap.

If allocation planning fails, `localWindow?` can use the same proposed
envelope for a declaration with a separate local execution proof, such
as a regular expression literal. The destination must be outside the
envelope. The declaration proof can depend on host promises that the
probe does not satisfy, so check the resulting state's visible rows
before caching the frame. The cursor shares the declaration proof with
the private fallback and tries allocation only once per row, including
for a single delayed call. A miss still tries the other crossing rules.
If an unsupported action prevents extending the index, the cursor clears
the frame and skips the window checks. The declaration proof stays lazy
and the single-call rules can still run. The all-outcomes check and its
refusal still precede this observation pass.

Delaying another action invalidates the frame proof for the enlarged
word and leaves the reached state unchanged. The cursor keeps the regions
it already expanded, even if the previous plan failed. It queues each new
action's region and direct captures until a declaration needs a proposal.
`PeerRoots.resume` follows edges only from newly reached regions.
The worklist and visited set are hints. `PeerRoots.check?` still checks
the proposed envelope against the entire delayed word and reached store.
A step that changes the state discards the traversal unless it supplies
a checked allocation frame for the successor.

Before building the [allocation frame](../checker/Checker/Host/Allocation.lean),
check the declaration's initializer. A call such as `make()` cannot start
any of the three plans, so skip the store and capture scans. Keep scalar
and projection roots such as `seed.value` as well as functions, arrays,
objects and supported derived classes. This filter can only reject a row;
the planner still checks the entire initializer at the reached state.

For the allocation frame, start with region zero, the crossed rows'
regions and their captured references. Follow outgoing references from
each visited region's objects and bindings once. A cycle ends at an
already visited region. This avoids indexing the entire store and then
inverting that index. The complement is the proposed private heap. Check closure,
queued roots, the destination and all operand reads before using that
frame. This replaces the separate masks for a single call and a group.
A call can see an unrelated earlier write without gaining access to the
tree. Calling a hoisted reader of the tree exposes its destination.
Recheck `machine_path_array_axioms_test` for frame preservation and
`machine_nested_array_axioms_test` for both flat and nested writes.

A regular expression literal such as `/a/g` allocates in the
declaration's own region. Use the [literal budget](../checker/Checker/Machine/LiteralBudget.lean)
for that allocation and binding write. For a nested record containing
`!0`, use the same module's closed unary operand proof at the reached
store, including both additional machine transitions. In both cases
a call that reads the destination still prevents the move.

If a hoisted reader observes a destination such as `saved` in
`var saved = make`, follow the incoming references in the store
reached after initializing `make`. Protect these observers together
with the source and destination during replay. Calling the reader
between the two declarations breaks the isolation check.

A read-only call can move ahead of a snapshot even if the recursive
selector previously refused it. On [the capture fixture](tests/corpus/corpus_captures_test.mjs),
the machine checks order `01423` and the native import returns the
same four values. A call that writes the captured binding still fails.
On refusal, compare the full linked schedules, including inert rows.
Check the displaced declaration's eager reads, keys and heap access.
For a later declaration in a group, include a closure advanced earlier
when reporting who can observe its cell.

The [own-field check](tests/runtime/stable_member_read_test.mjs) can now move a
record and its read together even when the field is a fresh object
or closure. The machine reads the actual property value at the
reached store. Check that mutating it through one export is visible
through the other. An accessor or custom prototype still blocks this
proof. For [duplicate data properties](tests/scheduling/effect_exchange_test.mjs), the
last definition wins even when it allocates an array.

The [Set argument test](../model/PrimitiveSetTest.lean) checks the
machine budget directly. A single string argument exhausts five ticks
and returns the value list at six. An await in the first argument
suspends with both the remaining arguments and the pending constructor.

A batch that must preserve startup order checks its declared module requests
before comparing startup units. An explicit empty target row is valid only
when the target needs no provider. For example, moving a declaration that
reads `seed` from the original entry with `imports: []` fails at the missing
entry import. Listing the entry allows the checker to report the first
changed startup unit. See [the two refusals](../checker/Checker/Test/MotionBoundaryTest.lean).

Change this document when a rule, invariant, proof boundary or cost
assumption changes. Give the smallest distinguishing example, the old
premise, its replacement and the evidence needed at the production
caller. For example, the one-tick failure changes alignment; the two
readers change the scan invariant. A new library exercising the same
law belongs in the [engineering log](ENGINEERING_LOG.md), not another
validator branch. Track implementation work in PLAN. Promote a proposal
to existing only with the theorem, caller and positive and negative
checks. Change SPEC explicitly before changing the advertised contract.

### Machine evidence for physical preview

A checked graph can be published in placement-only mode even when startup does
not complete. The [preview check](../checker/Checker/PreviewReceipt.lean) uses the saved
schedule and its two links. When a family is available, its pre-drain equality
implies machine agreement at the reported placement strength in the admitted
worlds. The [publisher](Cli/Main.lean) retains that result through the
staged decode and template reinstall. Only then does the verdict include
`previewMachineGuarantee`. [Schedule](../checker/Checker/Schedule.lean) saves the checked observation with
the move. Preview projects that evidence without rerunning the stop rule;
a list of positions cannot recover a missing proof. Recheck
`machine_literal_script_test` with the family removed and
`explicit_batch_order_test` for a preview without strict startup.

At `upToStop`, the
[terminal throw check](../checker/Checker/Projected/Stop.lean) compares observations
at the throw even if private bindings differ. Under
the ECMAScript promise, the [collection check](../checker/Checker/Machine/Collection.lean)
certifies one constructor step at every budget above its computed cost. It can follow
a shared prefix and cross multiple declarations. The traversal compares
the two resulting states before resuming the common suffix. Neither proof supplies a deployment checkpoint. A script alone
leaves the field absent.

[Window replay](../checker/Checker/Deployment/Startup.lean) uses the same family at the
admitted deployment world, startup display and reference budget. It still
checks source completion, input consumption, collection sites and the installed
program. A placement known only up to a stop has no family. Its saved proof
says that both programs have the same normal ending at some budget. Replay
runs the candidate at the source's budget. If it completes, its complete final
state is the source's. If it stops or exhausts the budget, replay refuses. An
ordered layout without a family uses its machine proof at that budget. Neither
result justifies machine coverage at every budget.

### Shared schedule preparation

[Preparation](../checker/Checker/Schedule/Prepare.lean) shares lazy link comparison,
alignment, script and changed-unit detection across recognizers. Declining
the exact rule supplies a diagnostic for the next decision. Only a checked
result can supply evidence. For instance an insertion can save a checkpoint
family while reporting up-to-stop; strict startup still requires all-outcomes
and publishing files additionally requires the whole machine family.

[Joint composition](../checker/Checker/JointDecision.lean) consumes the same
changed-unit check and compact plan as replay. Only a verified suffix
lets it use the plan on the active slices. Standalone `Compose.inferRuns?`
still checks raw rows itself. Recheck `record_prefix_test` for a changed
capture, `machine_literal_script_test` for stale positions and
`joint_decision_axioms_test` for the installed family.

The [capture guard](../checker/Checker/Schedule/Capture.lean) unions capture IDs
from both linked orders before comparing intervals. This keeps the barrier
even if only one order discovers a receiver alias before the read. It extracts
capture-bearing rows from each order once, then checks each intrinsic against
those sparse rows; ordinary host events are still scanned by the interval
comparison, with the same union of capture IDs and the same barriers.
With no host promises there are no reads to withdraw. In that case the
checker computes capture conflicts only to explain a refusal.

### Composition of exact rows

[Compose](../checker/Checker/Machine/Compose.lean) checks the linked identities
and folds the same statement rules over both submitted orders. Each row
supplies its exact failure threshold and successor state. The prefix uses
the maximum threshold because each statement starts with the same fuel.
Matching thresholds and complete stores give agreement at every fuel.
The common lift restores the unchanged suffix and checks the link boundary.
[`Footprint.budget?`](../checker/Checker/Machine/Footprint/Budget.lean) reads
this row off the statement's [summary](#statement-footprints) and comes first.
The rules by statement form serve only statements without a summary.
A record, array, lexical read, arithmetic initializer or
[host-free statement](../checker/Checker/Machine/HostFree.lean)
needs no rule for the syntax of its neighbors.

`Compose.scanPair` finds the last closed cut reached on both sides. A
cut after i rows is closed when the largest target rank seen so far is
at most i. Moving one class to the front of a block leaves no closed
interior cut. In that case `scanTails` needs only the two final budgets.
If either order stops early, the entire block remains pending. When
shorter cuts are possible, retain each successful step so the selected
budget can be composed without reevaluating the tails. The observation
continuation can advance across pending rows and needs a different join.
For a supplied exchange word every adjacent exchange must remove an
inversion, and the final ranks must be in order. This admits both shortest
words for a three-row reversal while rejecting redundant round trips.

When an active declaration moves in the entry, the common ID prefix
can include every statement of a large dependency. Keeping every
intermediate state there retains a new copy of the linked cell array
after each write. [`Compose.scanPrefix`](../checker/Checker/Machine/Compose.lean)
carries the maximum threshold, accumulated host requirements and latest
state through that prefix. `sharedCut` transfers the resulting budget
only after checking both the linked rows and the first machine transition.
Both tails then start at the shared cut. Each tail keeps its own
proof, and [`PrefixBudgetFor.extend`](../checker/Checker/Machine/Prefix.lean)
combines it with the corresponding prefix budget.

If the source encounters an unsupported statement, check only the rows
it completed. On success, the statement stays pending and both scans
resume there. A failed scope or first-tick comparison sends both scans
back to the original state.

Residual exchanges can also request an ordinary checkpoint without host
premises or native array iteration. [`prefixBudgetFor?`](../checker/Checker/Machine/Prefix.lean)
extends its budget one row at a time. It returns no budget if any row
fails, without retaining the store before each write until that failure.

In a synthetic trial, 9,700 entry units imported 1,024 names from a
provider with 12,000 declarations. Moving 650 functions to 300 modules
took 1.36 s in the CLI's execute stage in both runs. Adding one class
at entry position 830 raised that stage to
[6.03 s with histories](https://app.buildbuddy.io/invocation/2ec4764a-0fa3-4023-a8ba-5e8fa6b6eb9d)
and [2.15 s with streaming](https://app.buildbuddy.io/invocation/43d3178e-971e-4cb9-a237-e51868ac022d).
Peak RSS for the class trial fell from 2,382,184 to 140,400 KiB.
Both trials produced the same verdict hashes as before.

A second trial put a mutable cell, setter and getter immediately after
the class and called the setter 100 rows later. Moving the registry
with an opaque call near the end of the provider exercised the
fallback. The same refusal took
[14.85 s and 4,266,552 KiB](https://app.buildbuddy.io/invocation/40075482-6aec-4dc8-b440-4e93ce07a5a7)
before and [5.26 s and 132,760 KiB](https://app.buildbuddy.io/invocation/cf99e81a-6d5b-410a-92ae-79dfbecf3602)
after streaming the completed prefix and replay checkpoint. With the
call first, execution fell from 5.51 s to 2.74 s. Without the call the
registry move succeeded in both runs.

The [record fixture](../checker/Checker/Test/RecordPrefixTest.lean) moves an
allocation across three declarations after 101 shared rows. Changing
the middle declaration to read the allocation must fail. Temporary
counters on the independent case measured
[210 row steps](https://app.buildbuddy.io/invocation/10bd88b9-bb33-425a-8e9f-12154dc26595)
before sharing and [109](https://app.buildbuddy.io/invocation/9ca8c727-b771-46d5-a01a-7fafe11cf6c7)
afterward: 101 plus two tails of four. Separate replay visited the three
supplied positions once each. Recheck `record_prefix_test` and
`joint_decision_axioms_test`.

The [prefix checker](../checker/Checker/Machine/Prefix.lean) and whole-order
composition both call `sharedRow?` for scalar writes, functions, objects,
computed reads and constant calls. Each receives the reached store.
Spread iteration, binding initialization and host assumptions still
belong to their respective callers. Recheck `reached_fields_test` for
a dependent read, `dense_redirect_test` for a changed operand and
`record_rotation_test` for a missing host premise.

[Ordinary declarations](../checker/Checker/Machine/Declaration.lean) and
[static fields](../checker/Checker/Machine/ClassStatic.lean) use
[`ReadEval`](../EsmSplit/CoreJS/Machine/ReadEval.lean) for literals, live
bindings and their unary and binary operations. Both `~(2 + -1)` and `~(input + -1)` take nine
transitions when `input` holds 2. Only the second depends on that binding.
The declaration takes three more transitions to enter, write and return.
The prefix budget and the [exchange](../checker/Checker/Machine/Exchange.lean)
use the same update. A `var` write also reads its live, mutable destination.

For `?:`, `&&`, `||` and `??`, evaluate the test and charge two transitions
to enter it and resume its frame. Record only the reads and cost of the
executed path. A short circuit returns the left value. For example,
`false ?? later` returns `false` even if `later` is uninitialized, while
`false || later` must read it. A branch decision must hold across all
host worlds. An opaque host handle can be copied but cannot decide a
branch here. Keep projections for property reads and operations that
depend on the admitted host world.

A class with `static enabled = !flag` can move across an unrelated class
after `flag` is initialized. [Locality](../checker/Checker/Machine/Region.lean)
checks the reads in the class scope, including shadowing by the class name.
It excludes cells in the crossed region. The field budget separately requires
each read to succeed at the reached state. Instance fields run later. Open
addition still needs evidence that coercing the operands cannot call user code.

For `class Child extends Base`, the [heritage check](../checker/Checker/Machine/Heritage.lean)
resolves the live binding and checks the constructor it names. Both the cell
and the constructor must lie outside the crossed region, even when an alias
separates them. The child’s name must leave that lookup unchanged. Require a
non-proxy class constructor whose own data property `prototype` holds an
object. Class creation copies the prototype address without reading its
contents. It installs methods and saves instance initializers for later.

The [declaration budget](../checker/Checker/Machine/BaseClass.lean) charges
two extra transitions for reading the parent and resuming the heritage
frame. Both class forms share the member, static field and publication
budgets. The [linked example](../checker/Checker/Machine/Test/HeritageTest.lean)
exhausts at 21 ticks and completes at 22 in either order, with the same
constructor, prototype chain and static field value.

For `const total = obj.x + 3`, the top-level property rule used to
stop at the addition. The [operand derivation](../checker/Checker/Machine/Projection.lean)
now uses GetValue and OrdinaryGet for each operand in its reached store.
It checks a live root and own data properties on every receiver. A proxy,
accessor or missing own field supplies no such proof. Replaying the operand
requires the same binding records and agreement on the protected objects.
A caller with only cell agreement cannot assume any object is stable.
Direct host reads still require their effective descriptor promises.

The [declaration](../checker/Checker/Machine/Prefix.lean) and
[aggregate input](../checker/Checker/Machine/PathArray.lean) rules use this
derivation. A nested array containing `{count: obj.x + 3}` can pass
`report(1)` when the frame protects its inputs. A write to `obj.x`
breaks the frame. Recheck `record_prefix_test` for the exact result
and uninitialized root, `reached_fields_test` for both crossings and
`operations_machine_projection_axioms_test` for the replay law.

String append uses the same reached-state step as scalar assignment.
Function and retained closure initialization supply separate steps. The
comparison is symmetric and checks the writable text cell in each order.

[Arithmetic initializers](../checker/Checker/Arithmetic/Placement.lean) use the
[expression derivation](../checker/Checker/Machine/Projection.lean). [Unary plus](https://tc39.es/ecma262/#sec-unary-plus-operator)
and minus on a reached Number keep the operand's reads and cost two
additional transitions. For plus, ToNumber returns the same Number. The
rule requires a Number before conversion: it cannot skip an object's
conversion hook or turn a BigInt type error into normal completion.
For [ApplyStringOrNumericBinaryOperator](https://tc39.es/ecma262/#sec-applystringornumericbinaryoperator),
[`binop_arithmetic`](../EsmSplit/CoreJS/Runtime/Operators.lean) removes the
host classifier only for non-comparison operators. Require a successful
operation and exclude addition that could call user code. String addition
therefore works both in a writable initializer and in a return expression.

**Host-free statements.** A local call needs no rule about its body.
[HostFree](../checker/Checker/Machine/HostFree.lean) runs the statement on
the machine from the linked probe state and certifies each step for every
world and display. It stops with no answer when a step could consult the
host: a host call, truthiness or equality of a host value, an engine error
(its prototype belongs to the realm), or a property read other than own
data. Function entry, nested calls, loops, `throw`, `catch` and `finally`
run as ordinary steps, so the body's shape does not matter.
[Fuel monotonicity](../EsmSplit/CoreJS/SuspendingFuel.lean) turns one
exhausted and one completed run at adjacent bounds into the exact
threshold. A bisection proposes the bound; both runs check it.
A work limit covers all nested calls. Exceeding it is a refusal.
The result compares whole runs. Two calls can swap even when a caller that
[substitutes replies](../checker/Checker/Test/MoveTest.lean) could see which
result cell was initialized first. Such a caller needs ordered evidence.

### Statement footprints

A [summary](../checker/Checker/Machine/Footprint/Summary.lean) states what one
statement needs, writes and allocates, how it ends and its exact fuel
threshold. It holds from every state, in every world, that agrees with the
probe at the needed points. A [point](../checker/Checker/Machine/Footprint/Edit.lean)
is a binding, a binding's mutability, an object, the size of a row or the
host's answer to one read. Row sizes matter because they choose the next
heap address.

The [interpreter](../checker/Checker/Machine/Footprint/Interpreter.lean) follows
the machine's own steps and records each access. It covers literals,
variables, own data properties, object and array allocation, function values,
[classes](../checker/Checker/Machine/Footprint/Classes.lean) and local calls.
`typeof` also reads an object operand, to see whether it is callable. An update
such as `count++` reads and writes one reference, unless converting the old value
to a number could run code.
[Host reads](../checker/Checker/Machine/Footprint/HostRead.lean) are covered when a
[promise](#promised-answers) gives the answer: a global, or a property of an
intrinsic such as `Math.min`. Any other step, such as a setter, a prototype
lookup or a call that the host answers, gives no summary.

[[[Call]]](https://tc39.es/ecma262/#sec-ecmascript-function-objects-call-thisargument-argumentslist)
on an [intrinsic](../checker/Checker/Machine/Footprint/Intrinsic.lean) is covered
when CoreJS evaluates it without asking the host: `Symbol`, `Symbol.for`,
`Symbol.keyFor`, `String`, `Array`, `Array.isArray`, `RegExp`, `Object.create`,
`Object.freeze` and the other integrity functions. The rule starts from the
callee's value, so it does not matter how the program reached the function.
Obtaining that value from the realm is a host read and needs a promise. These
calls still have no summary when they

- convert an object, or inspect a value that belongs to the host;
- throw an error object of the realm, as `Array(-1)` does;
- change an object of the realm, as `Object.freeze(Object.prototype)` does.

[[[Construct]]](https://tc39.es/ecma262/#sec-construct) works the same way for
`Array`, `RegExp`, `Map`, `Set`, `WeakMap` and `WeakSet`. A collection has a
summary only without an iterable, because reading one also reads the adder and
the elements. `new` on a class or function of the program has none yet.

A [trace](../checker/Checker/Machine/Footprint/Trace.lean) composes the
summaries of a list. Each row starts with the same fuel, so a completed
list needs its largest threshold. A throw ends the list. `Trace.same?`
compares two lists, which need not be permutations. It requires the same
threshold and ending, and the same probe value at every point either list
writes. Its needs are what those values depend on. This accepts separate
statements, equal or overwritten writes and allocations of different rows in
either order. The runs are then equal at every fuel. The second order reuses
a row's summary when the points it needs have not changed.

#### Unknown values

After `var a = 1; host(() => { a = 2 })` the value of `a` is unknown, but `a`
is still initialized: it was initialized and mutable when linking finished,
and [no statement undoes that](../EsmSplit/CoreJS/Machine/MachineCallIsolation.lean).
`const b = a` then writes a [symbol](../checker/Checker/Machine/Footprint/Symbol.lean)
that stands for "the value `a` held after this many statements". A binding
without that fact gets no symbol, so its read is refused.

A symbol is a host identity with a reserved name. The
[symbolic run](../checker/Checker/Machine/Footprint/Symbolic.lean) holds for every
valuation of the symbols. These steps pass one on:

- reading or writing a binding, including a declaration;
- defining a data property and reading an own data property;
- an element of an array, sparse array or argument list;
- the result of a local call, and a discarded value.

Every other step is proved for literal data only. It is refused when anything
it reads, writes or returns holds a symbol. A branch, operator, call,
property access or throw therefore cannot use one. Both orders of a pair
start from the same probe state, so comparing results compares symbols.
Different symbols count as different values. Composing summaries needs no
separate substitution, because a later row reads the symbol that an earlier
row stored.

[`history`](../checker/Checker/Machine/Footprint/Known.lean) gives each
symbol its value in one run: replay that many statements and read the
binding. Later statements do not change it.

A row that needs a lost value is summarized again with a symbol in its
place. One more attempt is enough: a row that ran on the old value without
inspecting it takes the same steps on a symbol.

A summary follows a statement for up to 65,536 steps. A literal that needs
more gets a second try, with a bound that grows with its size up to 1,048,576
steps. An array element takes four steps, so about 260,000 fit. Endless code
gets no second try. The cap keeps the evaluation, which nests once per step,
from overflowing the stack.

A literal past the cap has no summary. It can still move when a rule that needs
no summary covers it: the scan of a whole interval, or a run of both orders to
the end. An example that loses `all-outcomes` has 270,000 elements, follows a
host call and is crossed by a declaration that also crosses a property write.
That split is still accepted as `up-to-stop`. The reason names the unit and says
that its literal is too large to evaluate. `--equivalence-only` shows it only
with `--report-exchanges`.

#### Facts about the prefix

[Known](../checker/Checker/Machine/Footprint/Known.lean) carries facts through the
prefix. A summarized statement advances the state. An opaque statement
leaves the probe state where it was: its probe replies say nothing about
other worlds. Only these facts survive it:

- every existing binding's mutability, and the size of every row but its own;
- everything in a region that no opaque statement so far could reach;
- bindings and objects in all other rows, when its own syntax confines it.

A region holds what one statement allocates. `Known` keeps a
[set of visible regions](../checker/Checker/Machine/Footprint/Visible.lean) that
is closed under references. It starts empty at the first opaque statement, where
the state is still known exactly. An opaque statement adds the realm, its own
region, the regions of the bindings it captures, and all they refer to.
[`Covers.kept`](../checker/Checker/Machine/Unreached.lean) then shows that it
changes nothing outside the set, and that the set stays closed. A
statement with a summary adds a region when it stores a reference to it in a
visible one. Everything outside the set is known, so only the regions that join
need a check. A symbol stands for a value that was read from a visible region,
so whatever it refers to is already inside.

The set is given up for the rest of the program when a check fails, for
example because a statement uses a form that `MachineScope.supported` does not
cover. Then only the other two facts survive.

A visible region loses all its bindings and objects, also those that the opaque
statement does not touch. Statements after it can still copy the unknown values
of bindings that were initialized and mutable at the link. An opaque statement never moves: it can throw or stop, and
then the state shows which statements ran before it.

#### Ahead of host calls

A row can move ahead of opaque statements when what it touches is private.
[`Completes.ahead?`](../checker/Checker/Host/Footprint.lean) needs:

- a summary that ends normally and uses no promised answer;
- a set of regions that contains region 0, the realm, and everything the
  opaque statements can reach. `PeerRoots` proposes it from their captures and
  rechecks it in the reached state;
- the row's own bindings and objects, everything it writes and every object it
  needs outside that set. A needed binding may be inside it if the opaque
  statements only read that binding directly.

The set is closed under references. An alias, a chain of objects, a closure or
an earlier registered callback therefore puts the object inside it, and the row
is refused. Host callbacks run inside the same frame, so they cannot reach the
row's data either. [`Covers.kept`](../checker/Checker/Machine/Unreached.lean)
states this for one opaque statement: every region outside the set is
unchanged, and the set is still closed.

If the opaque statements finish, both orders reach the same state. If one throws
or stops, the row has already run, but only outside the set, so the visible
state is the same. The result holds above a fuel bound, which gives
`up-to-stop`.

#### Promised answers

A read of the host is an input like any other. The point
`answer Math.min %Math.min%` says that the host, in its current private state,
gives this answer and keeps that state. Agreement with the probe state cannot
show this, so `Summary`, `Trace` and `Same` require it separately, as
`Answered`.

`Known` discharges such a point from a [named promise](README.md#host-promises),
and only while every earlier statement has a summary. A summary is an exact
account of what a statement does, and an edit cannot touch the host. So the
host is still in the state in which initialization starts. A write to
`Math.min` goes to the host and has no summary. This holds for an alias, a
computed key, a local function and a callback alike, because the summary
follows the evaluation, not the syntax. After such a statement `Known` uses no
promise. An opaque statement that leaves the built-in alone has the same cost.

This limit is a choice; the proofs do not force it. A promise says that the
host gives the answer in every state throughout initialization, so the theorem
would also hold without the condition in `Known.covers` and `Known.answers`.
But it would then rest on a promise that the program may have broken. The
cases `after a host call` and `read after a` in
[`FootprintTest`](../checker/Checker/Machine/Test/FootprintTest.lean) protect
the limit. The CLI controls do not do so alone, because there the write is one
of the two swapped statements.

A result that used a promise covers only worlds that keep it throughout
initialization. If the program replaces `Math.min` later, no real run is such a
world, even if every read came before the write.

The interpreter asks for an answer where the machine reads the host, so an
alias or a local function that reads `Math.min` needs no rule of its own. Two
kinds of read have no summary yet: a value that the realm models as a heap
object, such as `Error`, and a method inherited from `Function.prototype`.

A flag records whether a result used a promise. A result that did not holds
in every world.

**Budgets.** [`budget?`](../checker/Checker/Machine/Footprint/Budget.lean) turns
a summary into a row for [composition](#composition-of-exact-rows). The state is
known exactly there, so every need except a host answer already holds. The
statement must complete normally; a throw has a summary but no budget. The flag
is set exactly when the summary needs a promised answer.

The limit on promises also holds here. A budget starts and ends in a linked
state, where the host has not run. A statement that could reach the host has no
such end state, so the prefix stops there and no later row of it can use a
promise. A summary never iterates a spread; that remains a separate permission
of the caller. `checker_machine_footprint_budget_test` checks both.

Run `corpus_captures_test` for the [host-call layouts](fixtures/cli/captures_after_host/)
and [promised reads](fixtures/cli/captures_promised_reads/),
`checker_machine_footprint_test` and `checker_machine_footprint_axioms_test`.

### Arithmetic checks

Run `corpus_arithmetic_test` for the [strict layouts](fixtures/cli/arithmetic_primitives/),
including the earlier snapshot and three uninitialized reads. Audit the
call and schedule proofs with `checker_machine_host_free_axioms_test`,
`operations_shared_prefix_axioms_test` and `joint_decision_axioms_test`.
`checker_machine_host_free_test` holds the refused host operations.

RegExp construction uses the same reached-state fold. Constructor and
factory rows carry their admitted-world budget and check the live callee;
no schedule pattern chooses between pairs and triples.

The direct constructor rule also accepts an argument formed by adding two
string literals. Its proof evaluates both operands in the unchanged store,
proves their primitive-string concatenation, and then applies the same
admitted `RegExp` constructor law. Calls, substitutions and identifier reads
remain outside the rule. This narrow all-outcomes proof is separate from the
private-literal rotation below: general initializer crossings compare visible
exits and may provide only up-to-stop equivalence.

The rule is reachable from the graph API: `GraphState.apply` checks the
installed schedule through `checkLinkedMove`, whose machine prefix dispatch
uses `Statement.step?` and `MachineRegExp.row?`. The graph regression keeps the
effective ECMAScript constructor premise, accepts the static addition at
all-outcomes strength, and refuses moving a marker ahead of a call that reads
it before initialization.

Descriptor reads enter the same fold through their checked derivation.
Each order folds once. Each step records whether it required a host premise.
The prefix combines these flags and the comparison restricts the proof
to the intersection of both orders' admitted worlds. Pure schedules keep
an unconditional startup family even when the caller offers promises.
