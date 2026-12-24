# Verification roadmap for fixed JavaScript splits

Follow the [stage dependencies](PLAN.md#current-priorities). This roadmap
identifies current proof consumers and controls for each gate. Given
one static entry and one handwritten layout, what connects the author's
request to the files a client actually loads? Check the ordinary strict
path with `--lower-all --renames=off --host-promise ecmascript`, no
exclusions and no partial success. Keep the inputs fixed on refusal.
Record every additional realm assumption.

## What the checker establishes

These are current checks. [Acceptance](SPEC.md#acceptance) requires
one machine throughout. The historical strength tag alone cannot justify
machine agreement at every budget.

1. **Input and intent.** [`runAuthored` and `applyResolved`](Cli/Application/RunAuthored.lean)
   discover the reachable modules, bind chunks and resolve selectors.
   [Projection](../checker/Checker/Selector/Output.lean) retains equality of the
   saved decisions with the settled results and checks a complete candidate
   row for every projected group, including after deferred replay.
   [Coverage](../checker/Checker/Selector/Coverage.lean) accounts for each requested owner.
   [Readback](../checker/Checker/Selector/Readback.lean) checks agreement with the
   operations actually applied. [Retention](../checker/Checker/Selector/Resolution.lean)
   checks the binding or alias. Check the authored edge lists as well as
   owners. `import_order` alone gives priority and can leave a dependency
   that forces a different traversal.
   Run [`checker_selector_candidates_test`](../checker/Checker/Selector/Test/CandidatesTest.lean)
   to compare indexed and exhaustive matches. A repeated literal in a
   multi-declarator statement must keep both unit positions and a single
   statement position. Check the later matches stay in source order.
   For trial batches, `authored_spec_test` compares each verdict and receipt
   with a separate run across a refused write to an imported binding.
   [`applyResolved`](Cli/Application/RunAuthored.lean) starts each layout check
   from the same `GraphState.init` result. Its initialization equation still
   feeds `SelectorRealization.stage` on publication.
2. **Live bindings.** [Graph construction](../checker/Checker/Graph.lean) rejects
   unaccounted assignments to imports. The [schedule](../checker/Checker/Schedule.lean)
   checks the entry namespace. `checkPublicExports` covers the other
   original modules. `GraphState.preservesPublicExports` preserves the
   public name and address pairs. [Lookup](../EsmSplit/CoreJS/Modules/EntryExports.lean)
   additionally needs unique public names to turn permutation into
   agreement on the address returned for every key.
   Build [`checker_resolved_test`](../checker/Checker/Test/ResolvedTest.lean)
   to check local aliases, repeated providers, bare requests and binding
   order in `ImportProviders.usedBy`. Run [`batch_move_test`](tests/scheduling/batch_move_test.mjs)
   for a missing provider and `graph_realization_axioms_test` for
   `GraphState.inspectBatch_checked` and `GraphState.applyAll_preservesPublicExports`.
   For hoist indexing, `corejs_cell_footprint_axioms_test` audits
   `CoreJS.initFunctions_eq_indexed` for every list of linked units.
   [`hoist_capture_test`](../checker/Checker/Test/HoistCaptureTest.lean)
   returns to the first module after a hoist in another module. Check
   both captures, including a redirected call. Two opaque providers
   share the first binding address but disagree on later bindings.
   Compare the complete state at the missing destination, including
   the earlier write and the allocation before failure.
   The [rename test](tests/bindings/rename_binding_test.mjs) checks a renamed live
   export across a writer that throws. The [reply fixture](../checker/Checker/Reply/Test/BranchTest.lean)
   distinguishes the stale binding on a truthy reply and checks that a
   throwing microtask leaves no successful observation.
3. **Saved schedule guarantee.** [`MoveProof.holds`](../checker/Checker/LegacyHolds.lean)
   interprets the checked schedule. The CLI derives its proof evidence,
   strength and transfer route from the same verdict. Exact exchanges agree
   at every machine budget before and after draining jobs in the applicable
   worlds. A stop observation supplies preview evidence. The
   [literal](../checker/Checker/Machine/Test/LiteralScriptTest.lean) and
   [admitted-world](../checker/Checker/Machine/Test/ProjectionTest.lean) controls
   exercise scripts without certificates: neither can publish. An
   ordered placement with a checked scope also requires agreement at
   the initial tick.
   For physical preview, run `certified_startup_test`: the ordered move
   publishes machine evidence on staged output; the weak WeakMap move keeps
   its placement verdict without machine evidence. Neither certifies startup.
   Run `authored_spec_test` for Window preview and rejection of unused replay
   input even with a family. Run `machine_literal_script_test` for a saved
   family at the weaker displayed level, and
   `preview_receipt_axioms_test` for the staged guarantee.
4. **Normal startup.** [`ReportSink.checkRun`](Cli/Application/Startup.lean) requires
   [`strictSource` and `prepareStartup`](../checker/Checker/Startup/Transfer.lean).
   The source must finish normally in an admitted world. The checker
   proves equality before the job drain at the startup bound, reusing
   a saved machine proof when available. [`StartupAt`](../checker/Checker/Startup/Checkpoint.lean) retains that
   checkpoint and the common normal state after the drain. `MatchedStartup`
   quantifies existentially over the world and bound.
5. **Physical publication.** [`certifyOutput`](../EsmSplit/ModuleFiles.lean)
   checks the staged file set, compares verbatim bytes before reusing a
   parse and reparses changed files. [`OutputLayout.stage`](../checker/Checker/Graph/Output.lean)
   calls [`verifyDecode`](../checker/Checker/Graph/Realization.lean) to account for
   [written imports](../checker/Checker/LiteralWriterRoute.lean) and check the
   [restored program](../EsmSplit/CoreJS/Modules/ConstructedOutput.lean).
   With no stand-ins, [`SelectorRealization.stage`](../checker/Checker/Selector/Realization.lean)
   ties the same decoder result to original and printed declaration slots,
   freshness and routes. `SelectorRealization.checkRequests` compares each
   authored row with the staged syntax. `GraphState.Readback`
   transfers startup to the reinstalled program, including template setup.
   For all strict files, [`PublishedStartup`](../checker/Checker/Graph/Trace.lean)
   also retains entry export agreement and the all-bound machine proof.
   Only then can the staged directory replace the destination.

The [Bazel action](materialize.py) passes a manifest and checks exit status,
verdict status and the entry file. It relies on the checker for certification.
The proof starts from decoded programs. It relies on the chosen input bytes,
YAML decoding, parser, resolver, lowering, model, compiled checker and file
operations. Source and readback share a frontend. A common mistake can
survive both passes. Use independent parsing and native public behavior to
test those assumptions.

## What to investigate first

**[Regression gates](PLAN.md#stage-d).** Recheck these on the production
path and its fixtures when changing schedule selection or staged verification:

- Require exact requests for every owner. Pair `[]` with omission in
  selector YAML and raw logs. Hold placement fixed and change a side-effect
  edge, entry order or loop back edge. Check the resulting ordered graph or
  refusal. A failed declared plan must never reach serial planning or retry.
- For ordered and exchanged rows, compare both machine checkpoints at the
  original budget. Test zero, one, empty versus inert rows, suspension,
  pending jobs, callback throws and revoked host reads. Keep the weak-only
  [WeakMap](../checker/Checker/Test/ExplicitBatchOrderTest.lean) case and strict refusal. Run `explicit_batch_order_test` and
  [`retained_requests_test`](tests/bindings/retained_requests_test.mjs) for both authored
  orders. With the barrier, require each primary refusal and no output.
- Corrupt a staged import, alias, placement or writer. Require refusal
  without promotion from the same readback used on success. Check the
  CLI, deployment and fixture consumers actually call the shared code.
- Audit production, proofs and tests after deleting `Eval`. Check erased
  traces against the same machine. The CLI guard tolerates absent runners;
  verify their absence across dependencies and IR as well.

**One decision, three proof obligations.** Audit `joint_decision_axioms_test`,
`machine_batch_axioms_test` and `operations_startup_transfer_axioms_test`.
Check the weak-only crossing in `projected_stop_test` and the changed
capture after suspension in `machine_exchange_test`. The latter can be
ignored at eight ticks only when a checked common prefix has stopped.
Run the same schedules with enough fuel to reach the changed capture;
require refusal. Different linked scopes must block the early stop.

**Mixed intervals.** `record_prefix_test` checks the installed machine
family for a reversal followed by two independent allocations, then makes
one array depend on the other. Check both orientations, the exchange
report in `certified_startup_test` and `joint_decision_axioms_test`.

**Own data writes.** Run `//devinfra/js/debundle:guarded_property_write_axioms_test`
for the existing writable property and the separate absent-key rule.
Run `//devinfra/js/debundle:writable_global_axioms_test` for assignment
to an ordinary writable global and the saved-value comparison.
Run `machine_own_write_axioms_test` and `linked_exchange_test` for
the reached statement. Check the fuel boundary, the new value through an
alias and both orders against another field, object, allocation, RHS
read and overwrite. Keep the refusal cases for missing or non-writable
properties, accessors, arrays and proxies. In `reached_fields_test`, split
an exported snapshot across an aliased write and change the snapshot
to read the overwritten property.

**Whole intervals.** Run `checker_static_segment_axioms_test` and
`joint_decision_axioms_test` for the rank transfer and the prefix lift. In
`checker_property_scan_test`, the comparison of the whole interval, the
driver and pair replay must agree on the verdict and on the use of promises.
The driver and replay must name the same refused pair. Check both directions
of conflicts on a snapshot, RHS, intermediate receiver and root binding, and
refuse the same key, two new keys, a setter and a frozen receiver. The
reversal of 128 writes runs under the ordinary test timeout, which pair
replay would exceed. Keep `checker_static_segment_test` for binding and
region intervals.

**Binding updates.** Run `linked_exchange_test` on the alias of
a fresh object and a read through the alias. Moving the read across the
alias initializer must fail. Audit `MachineDeclaration.Update.declaration`
and its exchange caller with `checker_shared_prefix_axioms_test` and
`checker_machine_exchange_axioms_test`. In `checker_machine_projection_test`,
compare the prefix budget and machine result for `~(2 + -1)` at 11 and
12 ticks across all declaration kinds. Replace `2` with a live binding and
cross an independent declaration, then reject a write to that binding.
Reject `void` of an uninitialized binding. Vary the host object's HTMLDDA
flag and check that neither negation nor branch selection treats its
truth value as independent of the world.

**Statement rules.** Check `joint_decision_axioms_test` for the sequence
law and `host_rotation_axioms_test` for the isolation requirement. Check
mutable versus immutable writes in `linked_exchange_test` and
the unselected branch and host contracts in `operations_machine_projection_test`.

**Region dependencies.** In `operations_static_segment_test`, require
the scan itself to handle 128 allocations reading a common live cell.
Change the last read to the first allocation and refuse the reversal.
Audit `operations_static_segment_axioms_test`; check both directions
through the linked schedule in `record_prefix_test`.

**Retained closure.** In `operations_shared_prefix_test`, verify the
callee cell, result and budget on both sides of the overwrite. Repeat
with a late copy and reject it. Check `reached_call_cut_test` for the
captured writer and reader controls and `operations_shared_prefix_axioms_test`
for the reusable update.

**Observation boundary.** Exercise the shared completion and crossing
rules in `explicit_batch_order_test`, `linked_class_pivot_test` and
`mixed_seed_pivot_test`. Require weak-only acceptance in
`projected_stop_test` and audit `rotation_observation_axioms_test`
through its public imports.

**Binding conflicts.** [FamilyTest](../checker/Checker/Machine/Test/FamilyTest.lean)
moves a read before a var initializer. Check the writer and reader on
the refusal and again on an exact failure saved with a common throw.
The later inversion stays untested.

**Unary operands.** When extending unary results, recheck the
[arithmetic frame](../checker/Checker/Arithmetic/Frame.lean) and
[closure guard](../checker/Checker/Reached/CallGuard.lean) audits. Neither
transport proof should need a case for the new operator.

**Extension gate.** [LinkedExchangeTest](../checker/Checker/Test/LinkedExchangeTest.lean)
checks the value of `!copy.flag`, the alias cell it reads and the
exchange in both directions. [RecordPrefixTest](../checker/Checker/Test/RecordPrefixTest.lean)
requires the all-budget family across a fresh allocation alone and with
another declaration. Moving the read before `copy` must fail and the
machine must throw a ReferenceError.

**Saved calls.** [SharedPrefixTest](../checker/Checker/Test/SharedPrefixTest.lean)
checks the call frame and the cell that holds the saved closure.

**Ownership refusals.** [Selector resolution](tests/selectors/selector_resolution_test.mjs)
checks the first owner, repeated claim and declaration in the CLI result.

**Ordered calls.** `MachineScope.statement` transfers checked statements
across agreeing scopes. `direct_same` specializes `SameExpr.call` with no
arguments, requiring only the destination and callee lookups.

**Exchange order.** `record_prefix_test` compares the indexed insertion
runs with the reference word on all 24 orders of four mixed declarations,
in both directions, with and without a prefix offset. Project the saved
runs past that prefix and require the original word. Check the first
refusal and the untested suffix in `certified_startup_test`. A plan is
untrusted input to `Compose.checkFor?`; final captures must still agree.

**Prefix alignment.** `record_prefix_test` reaches an opaque statement at
different positions and checks that a one-sided completion remains pending
on both sides. It also calls `Compose.compareOrders?` directly: a changed
or unfinished declaration with the same ID must not earn a shared budget.
Before a shared conditional, compare a promised `Math.PI` read with the
same read and with a literal in both directions. Check each side's store
and host requirement. Run the completed rows at the claimed fuel threshold
and one tick below it.
The registry fixture puts a conditional before or after 256 declarations.
Check that the exact scan stops at the conditional in both orders, that
the next interval can read a later supplier and that moving a read ahead
of the registry initializer fails.
[`linked_class_pivot_test`](../checker/Checker/Test/LinkedClassPivotTest.lean)
checks a class reading an import after a long chain of copies in a provider.
Moving it before the local copy must fail if the field reads that copy.
Audit `Compose.scanPair` with `checker_startup_transfer_axioms_test`.
`machine_family_test` and `machine_literal_script_test`
check shortest scripts and redundant steps. `dense_redirect_test` checks
capture changes with a native iteration premise. Audit `joint_decision_axioms_test`.

**Scalar crossings.** Run `linked_exchange_test`. In
[`checkScalarCuts`](../checker/Checker/Test/LinkedExchangeTest.lean) the destinations
are distinct, so both orders must complete at four ticks per statement.
The two declarations each choose a literal, one of two earlier writers or
the peer. Vary both declaration kinds, the number of established writers
and the direction. The [route comparison](https://app.buildbuddy.io/invocation/d7a946b4-aaa9-4775-bda1-7a19876ad6c7)
at `625474c8` ran the linked, lexical and ordinary checks independently:
all three accepted the same 112 cases and refused the other 272. Check
redirected destinations separately: both orders can finish with different
values. The [linked cut](../checker/Checker/LinkedExchange.lean) now compares
[summaries](ALGORITHM.md#unknown-values) for copies. Audit that caller in
`checker_machine_footprint_axioms_test` and `Framed.commute` in
`operations_machine_exchange_axioms_test`. Run `lexical_production_test` for
publication and refusal. For unary plus, move the conversion of an
earlier Number past a copy, then make the conversion read that copy.
`operations_machine_projection_test` checks the read, transition count
and object case. Audit `MachineProjection.Evidence.replay` with
`operations_machine_projection_axioms_test`.

**Missing keys.** Run `absent_key_test` in the CLI. It swaps reads and presence
tests of keys that the receiver lacks, with no promise, with a promise for one of
the two keys, and with both. It also runs both orders in Node on a page that put
getters on `Object.prototype`, to show that the refused orders differ.

**Binding frontier.** Run `record_prefix_test` on both directions of
an alias exchange after a conditional, with and without an unrelated
declaration between writer and reader. Require the unconditional machine
family, then move the read ahead of its supplier and check refusal and
the actual ReferenceError. Repeat with two arrays reading that cell and
with an array and a literal. `machine_region_exchange_axioms_test` checks
both the region law and its application to the shared facts.
`operations_static_segment_test` checks 256
shared reads in reverse directly through the scan and refuses a reversed
read/write dependency. In its [mixed case](../checker/Checker/Test/StaticSegmentTest.lean)
compare the interval verdict with machine execution for every permutation
of a copy, a record, a mutable marker and an array. Put the read in either
the array element or the data property. In each group all 24 orders must
pass with a shared seed. Make the allocation read the copy and only the
12 orders preserving that dependency may pass. The [original scan](https://app.buildbuddy.io/invocation/c114ccac-7dbc-4385-9d4e-d5a91980e480)
accepted only the original order in each array group with a constant marker.
Place an independent allocation between the copy and the read. Test
inversions on both sides of an opaque expression and refuse a crossing.
When changing source lists, retain these empty and singleton controls.
For a [two-supplier baseline](https://app.buildbuddy.io/invocation/160a1aea-cba9-426d-bdff-403eba532620),
the first supplier copies a seed, the second writes a literal and an
unrelated array precedes the reader. Of 24 orders for each dense array,
sparse array and record reader, 8 completed but only 6 passed the scan.
For both array shapes, check all 24 orders with a literal between reads
and the first read repeated. Repeat with three ordinary data properties
and with a duplicate key that replaces the first value. Require exactly
the 8 machine successes in each group. Reverse 256 mixed readers of both
bindings and refuse the reversal if one supplier moves behind them.
Audit `operations_static_segment_axioms_test`,
`operations_schedule_index_axioms_test`, `operations_schedule_frontier_axioms_test`
and `joint_decision_axioms_test`. Keep the explicit-script controls in
`machine_exchange_test` and `machine_literal_script_test`.

**[Strict ordered files](PLAN.md#stage-o).** Check
`operations_startup_transfer_axioms_test` for the separate reference
and publication conditions and `startup_display_axioms_test` for readback.
Run [`batch_move_test`](tests/scheduling/batch_move_test.mjs) for the mixed block and lexical
loop moved before an inert export. Check mixed-block readback with
`operations_graph_realization_test`.
The [runtime guard](Cli/Test/RuntimeGuardTest.lean)
(`operations_runtime_guard_test`) follows emitted calls and closure targets
from CLI `main` after erasure. It requires `Machine.run` and rejects paths
to `Eval`. Proof dependencies still need their own audits.

**[Held reader](PLAN.md#after-startup-a-stateful-caller).** Run
[`corpus_exports_test`](tests/corpus/corpus_exports_test.mjs). It invokes the
[graph runner](../checker/Checker/Graph/Test/RealizationTest.lean) with `live-throw`,
outside the default suite. The [fixture](../checker/Checker/Test/Fixtures/LiveThrowFixture.lean)
requires successful source and reinstalled runs before promotion. Node
checks the held reader, both aliases and snapshot on source and output,
including both caught throws. Audit `stage`, `observe` and `sharedSteps` with
`live_throw_fixture_axioms_test`, and `installed` and `caught` with
`machine_client_axioms_test`. `sharedSteps` links the intermediate states
of one successful exercise. Its `Steps` witness exposes the alias and
snapshot addresses. Check `Reading` for strict identity and all four
values, and `ThrowRead` for the exact state passed to each such reading
after a throw.

Run [`corpus_captures_test`](tests/corpus/corpus_captures_test.mjs) for the indirect
writers. It compares emitted files with source and preloads one output
module in a fresh Node process to witness each refused order. Only the
ordered getter and callback have startup certificates in these cases;
the other successful imports exercise placement previews.

Check `corpus_bindings_test` and `corpus_aggregates_test` for an extra
export versus a failed schedule proof. Run `certified_startup_test` and
`reference_stop_test` for strict startup blockers and preview coverage.

**Check the current [contract](PLAN.md#stage-c).** Run `ordered_alias_test`
for the [ordered split](../checker/Checker/Ordered/Test/AliasTest.lean), empty versus
inert schedules, one-tick cutoff and redirected entry export. The same
test moves a lexical loop ahead of an inert declaration and checks the
all-bound family. Keep the missing-region controls for each scope form
and audit `scopeOne_from_probe` with `operations_ordered_machine_axioms_test`.
`ordered_alias_no_recursive_comparison_test` excludes
`operations_legacy_holds` transitively from the alias runner.
Exercise field
order and its two-tick cutoff with `operations_machine_class_static_test`,
and the throw, captured callback, TDZ and array budget controls with
`private_throw_pivot_test`. Run `projected_stop_test` for the linked
unresolved import, differing stopped cells, normal completion on either
side and changed export name. Audit the shared terminal and prefix witnesses with
`projected_stop_axioms_test` and `rotation_observation_axioms_test`.
Check for restored evaluator imports with `operations_main_no_eval_test`. Run
`fixed_layout_contract_axioms_test` for the remaining layout theorems and
`legacy_holds_axioms_test` for the saved machine guarantees and
the first-tick condition in `OrderedPlacement.holds`.

**Check the linked graph ([R](PLAN.md#stage-r)) and readback ([A](PLAN.md#stage-a)).** On any mismatch save the source, exact
YAML, flags, first differing observation and emitted owner. Determine
whether the first divergence occurs in selection, linking, execution or
readback. The following controls distinguish failures that a final value
alone could miss.

- [Mixed schedules](../checker/Checker/Scalar/Schedule.lean): run
  `scalar_schedule_axioms_test`, `scalar_schedule_test`, `mixed_crossing_test`,
  `inert_crossing_test` and `cyclic_entry_rows_test`. Check the original
  first tick, throwing region and launch order. Run `scalar_tree_test`
  for the staged 14 versus redirected 21 in both modes.

- [View selection](../checker/Checker/Test/LiteralViewTest.lean): run `literal_view_test`,
  `literal_view_axioms_test` and [`guarded_plan_test`](../checker/Checker/Test/GuardedPlanTest.lean).
  Check full and mixed literal crossings, the all-inert case at zero
  ticks and the throw region. Refuse a redirected import, a read before
  initialization across a barrier and a changed first machine tick.
  Check both families of cuts on the same guarded plan with sparse IDs.

- [Installed machine receipt](../checker/Checker/Installed/Test/MachineTest.lean): run
  `installed_machine_test` and `installed_exact_no_eval_test`. Transfer a
  completed source startup across an inert move with a live export.
  Check the receipt and graph adapter with `installed_exact_axioms_test`,
  `installed_readback_axioms_test` and `installed_readback_no_validator_test`.
  `installed_exact_test` checks the reordered library and rejects an exposed
  internal export. Only graph construction in `CommonNext` still needs the
  evaluator row proof required by `MoveProof.behavioral`.
  Run `machine_fuel_boundary_axioms_test` for the [linked write moved before a branch](../checker/Checker/Machine/FuelBoundary.lean).
  Check the different active schedules, equal results before and after draining at every
  budget, and normal startup at reference fuel. This proof does not exercise the file writer.

- [Promised cuts](../checker/Checker/Test/PromisedCutsTest.lean): run `promised_cuts_test`,
  `admitted_capture_cut_test` and the `admitted_capture_cut_axioms_test`,
  `literal_view_axioms_test` and `installed_readback_axioms_test` audits.
  Check both batch layouts in an admitted world and the different key
  stores on an unanswered Object read. Refuse a missing promise and
  a crossing outside the first two slots.

- [Common entry](../checker/Checker/Common/Test/EntryTest.lean): run `common_entry_test`
  and `common_entry_axioms_test` for sparse IDs, aliases, original machine
  starts and unchanged tails. [`common_layouts_test`](../checker/Checker/Common/Test/LayoutsTest.lean)
  resolves the authored capture and arithmetic batches. Check linked
  orders, preservation of the snapshot and refusal
  on 0 to 1, 10 to 15 or an early reference error. These controls exercise
  the inspected pair before staging.

- [Authored scalar split](../checker/Checker/Scalar/Test/AuthoredTest.lean): run
  `scalar_authored_test` and `scalar_authored_axioms_test`. The resolved
  batch must stage the selected input. Refuse a fifth executable unit,
  swapped owners or reversed effective entry requests. Refuse a different capture
  root, missing or extra listed source, or a swapped path with identical bytes. Check the
  [emitted exports](tests/selectors/scalar_authored_test.mjs) in Node.

- [Machine exchange](../checker/Checker/Machine/Test/ExchangeTest.lean): run
  `machine_exchange_test` and `operations_machine_exchange_axioms_test`.
  Check the production schedule after a seed write and with two live
  sources. Refuse a truncated mixed script and a read before initialization.
  Check both mutable destinations after suspension. Redirecting either
  write to an immutable binding must fail. Audit the prefix proof with
  `corejs_machine_call_isolation_axioms_test`. Check the installed family
  for arrays, calls and resets. Refuse a redirected seed, a rebound callee
  and a callback writing the reset cell. Run `registration_frame_test`
  through staged readback and `var_call_sequence_test` for an abrupt
  middle call and callback access. Audit `machine_region_exchange_axioms_test`,
  `machine_private_reset_axioms_test`, `isolated_initializer_axioms_test`
  and `checker_machine_footprint_axioms_test`.
- [Budgets from summaries](ALGORITHM.md#promised-answers): run
  `checker_machine_footprint_budget_test` for the exact threshold and state, the
  promise flag, and refusal of a throw, an uninitialized read, a getter, a
  setter, a replaced built-in and a spread without permission. `record_prefix_test`
  checks a partial cut. Audit `checker_machine_footprint_axioms_test`. After a
  change to how budgets are found, compare the manual targets
  `//devinfra/js/debundle/cli:statement_budgets_{960,3840}_bench`.
- [Statement footprints](ALGORITHM.md#statement-footprints): run
  `checker_machine_footprint_test` and `corpus_captures_test`. After an opaque
  host call, a constant may pass a local read or call. Writes that meet may
  swap only if the final value is the same. Refuse a call passing
  a read of the binding it writes, a read of an object the host received, and any
  move across the host call. After a second host call, keep an object
  that neither call can reach. Refuse one that the second call receives, captures,
  or finds through an object stored within its reach. Apply `typeof` and
  `++` to a value the host may have written, and `++` to an object and a
  `const`; refuse each. Pair each copy of an unknown value with an
  uninitialized source, a source written in between, and a branch, call,
  operator or property access on the copy. A [promised answer](ALGORITHM.md#promised-answers)
  must fail to cover a need without the promise, when the promise gives a different
  answer, and after any host call. Read a promised global, constant and method
  directly, through an alias and in a local call. Refuse each without the promise,
  and refuse a `Math.min` read after the program replaces it directly, through an
  alias, with a computed key, in a local function or in a callback.
  Call each covered intrinsic directly, through an alias and in a local call.
  Refuse a call that converts an object, throws, or changes a realm object, and
  keep `Object.freeze` in order with a write to the same object.
  Construct each covered intrinsic, and refuse a collection with an iterable, a
  host constructor and a construction after the program replaces the global.
  A promise about only the initial host state would be enough for `Known`, whose
  linked states all have the host in `World.init`. Consider it once no other rule
  needs the answer in every state; until then `Domain` would need a third level.
  Audit `checker_machine_footprint_axioms_test`.
- Reads of [realm objects](ALGORITHM.md#statement-footprints): run
  `realm_reads_test`. It changes the realm before the program starts and runs
  both orders in Node. Refuse two reads of a prototype's own properties,
  directly and through a binding, unless promises cover both reads. Refuse a
  presence test or `Object.isFrozen` that picks a branch. Keep
  promised reads of the prototypes themselves and reads of program objects.
  `checker_machine_collection_test` refuses a collection built from an array.
- [Moving a summarized row ahead of host calls](ALGORITHM.md#ahead-of-host-calls):
  run `corpus_captures_test`. A call that updates private state may move ahead of a
  host call, whether that call returns or throws. Refuse it when the host reaches
  the object directly, through another object, through a closure or through one an
  earlier call received, when a callback reads or writes the binding, when the
  callback reads the result, when the row throws, and when it reads a built-in the
  callback replaces, also with `--host-promise`. Audit
  `rotation_observation_axioms_test` and `machine_unreached_axioms_test`.
- [Two live aliases](debug/plain_trust/README.md) start at zero. Check
  the writer in the requested file with Acorn. After the two setters the
  entry must expose `[7, 0, 0]` then `[7, 9, 0]`, including the snapshot.
  [`scheduleTest`](../checker/Checker/Graph/Test/TraceTest.lean) redirects a read from
  `a` to `b` when both hold 7. Even with equal final values the changed
  capture must fail scheduling and startup transfer.
- [`staleSites`](../checker/Checker/Graph/Test/RealizationTest.lean) exchanges the source
  ranges of two equal-body closures. The altered graph still decodes and
  runs. Physical validation must reject it. The [selector tests](../checker/Checker/Selector/Test/RealizationTest.lean)
  also change an owner label while retaining the operation.
- For [early reads](tests/corpus/corpus_declarations_test.mjs), check the two initializers
  in `main/values.mjs` and observe `snapshot`, `current` and `read()`.
  Advancing only the `var` initializer changes `undefined` to 7. Advancing
  only the call would read a lexical binding before initialization. Require
  schedule refusal without a certificate or output for both.

For fresh record definitions run `reached_record_axioms_test`. Use `reached_fields_test` for repeated
keys, the exact completion budget, and a frozen destination; use
`record_rotation_test` for a changed receiver at the same field value and
the candidate's actual import binding.

**Exchange regressions: frames and composition ([E](PLAN.md#stage-e)).**
Use the [startup calls](tests/corpus/corpus_captures_test.mjs). Moving the call across
an independent marker must preserve the counter and its snapshot. Moving
it before the snapshot can change 0 to 1. Check argument evaluation,
dispatch, body effects and fuel together.

Run `reached_call_{cut,effects,guard}_axioms_test` and
[`reached_call_cut_test`](../checker/Checker/Reached/Test/CallCutTest.lean) for the
nullary cases. Both calls can cross the marker; only the reader can
cross the snapshot. Redirect the marker to the dispatch cell and both
runners must throw on the reader call. Redirect it to the writer's counter
and the two orders must finish with different counts (2 versus 1).

For [S](PLAN.md#stage-s),
verify the linked startup witness even when the exchange proof succeeds.
Run `scalar_startup_axioms_test`, `scalar_startup_test` and
`scalar_startup_no_legacy_test` for the [standalone witness](ALGORITHM.md#publication).
Require the saved all-bound checkpoint and read 14 through both links. Check the one-tick
refusal on the split and the one-job cutoff on the separate FIFO control.
Run `scalar_joined_axioms_test` and `scalar_tree_test` for the
[staged split](../checker/Checker/Scalar/Test/TreeTest.lean).
The same installed pair must pass schedule validation at both budgets.
Only normal startup at 128 ticks permits promotion. Check that neither
the one-tick run nor the redirected import leaves a destination.

**Separate conservative refusals from changed effects.** See the
[feature ladder](FEATURE_LADDER.md#coverage).
For `const initial = 1`, move only `function write() { initial = 3; }`
and export both. A call after initialization must throw `TypeError`
and leave 1. With `let`, the original write succeeds and leaves 3.
Keep the [import write check](../EsmSplit/CoreJS/Modules/ConstructedOutput.lean)
until a rule covers initialization, every reachable write and the
resulting exceptions on both sides. The spelling `const` alone cannot
supply those premises.

For a deferred read, use this entry with
[`initialization_early/lift.yaml`](fixtures/cli/initialization_early/lift.yaml)
to move only `later` to `main/values.mjs`.

```js
function id(f) {
  return f;
}
export const early = id(() => later);
export const later = "later";
```

After startup, `early()` must return `"later"` on both sides. For an eager
control, change the body to `return f();` and the last declaration to
`export var later = "later";`. The source now exports `early === undefined`.
Advancing the initializer would change it to `"later"`. Require refusal.

For a closure passed to an identity function, run `installed_forwarded_closure_test`,
`closure_test` and `checker_machine_host_free_axioms_test`. The installed check used to
compare two recursive-evaluator depths after it had already compared the
machine thresholds and complete stores. It now publishes the checked machine
family directly; the verified swap suffices for the historical test audit.
The CLI fixture supplies the request order, imports the emitted module and
calls its exported reader. Calling that reader eagerly instead must refuse.

Run `preferred_stage_test` to compare the inspected pair with the
actual selected graph. In `corpus_captures_test`, compare all four
exported values after the read-only call moves ahead of its snapshot.
Keep both writer refusals and the captured-region diagnostics in
`capture_group_test`.

For [one arithmetic row](../checker/Checker/Arithmetic/Frame.lean), run
`arithmetic_frame_test` and `arithmetic_frame_axioms_test`. Check that
replay preserves an unrelated cell and the two runner thresholds. A
read-only assignment target and an uninitialized operand must throw.

For [arithmetic exchange](../checker/Checker/Arithmetic/Exchange.lean), run
`arithmetic_exchange_test` and `arithmetic_exchange_axioms_test`.
Check both fuel cutoffs and the whole normal state. When the update
throws, only the area-first order may have initialized `area`.

Run `arithmetic_advance_axioms_test`, `source_advance_axioms_test` and
`source_advance_test` for [enabled steps](../checker/Checker/Source/Advance.lean).
Check the changed destination and both writes at the earlier cut.

For arithmetic, start with `base = 3`, `fee = base + 2`, `area = 6 * 7`,
`balance = 10`, `before = balance`, `posted = (balance = balance + fee)`
and `after = balance` in that order. Export each as a separate `const`
except for `let balance`. Move all but `area` and `after` to one dependency.
Moving past the multiplication must preserve
`[area, before, posted, after] = [42, 10, 15, 15]`. Leaving `before` in the
entry too would change its value to 15. Reject that layout.

### Staged output checks

- Run `shared_summary_rows_axioms_test` for [glue exports](../EsmSplit/Split.lean)
  and [indexed modules](../EsmSplit/CoreJS/Transformation/Split/SplitProgram.lean).
  `attachExports_eq` and `moduleOfIndexed_eq` compare the shared array with
  the list-based model. Check public aliases with `named_exports_test` and
  ordered provider requests with `batch_move_test`.

- [Graph output](../checker/Checker/Graph/Output.lean) shares preparation, name
  restoration and staged verification. In [the live counter test](tests/corpus/corpus_exports_test.mjs),
  check that the CLI and fixture publish identical entry and counter files.
  Declaring an empty request list for the entry must leave no output.
  The [selector checks](../checker/Checker/Selector/Realization.lean) now share
  the staged decode. Audit `verifyDecode` and `checkSites` with
  `graph_realization_axioms_test`. Keep `operations_selector_realization_test`
  for stale locations and spelling: distinct printed names can restore to
  one original name. Recheck stand-in preview
  and strict refusal with `static_graph_test`, and reinstallation with
  `template_provider_first_test`.

## What can be removed

- A separate runtime replay for one successful modeled call adds no evidence
  once both sides have the same lookup function and post-drain state.
  In the [default export cases](tests/corpus/corpus_exports_test.mjs), read the default,
  call `advance()` with no arguments and read again. A live alias gives
  `(0, 1, 1)` and a snapshot gives `(0, 1, 0)`. For each program, transfer
  the successful source observation at the same call budget using
  `StartupAt.normal` and lookup agreement. `CertifiedOutput.observe` itself
  concerns the **pre-drain** checkpoint. Startup supplies no successful
  source call, native conformance proof or [arbitrary client guarantee](PLAN.md#research-client-interaction-equivalence).
  Keep the native comparisons.

**BigInt bounds.** In `certified_startup_test`, compare shifts, products
and powers at the same magnitude boundary. Check both signs against Node
and require a stop without publication when the result exceeds the limit.

**Selector diagnostics.** `selector_resolution_test` covers a three-way
anonymous collision, two named groups claiming one declaration and duplicate
pins alongside an unmatched template. For anonymous claims, check that
`claimUnit` selects only the final statement across zero or two intervening
statements, including an assignment. Exercise alpha-renamed identifiers,
nested gaps, a collision on the target and rejection of a trailing gap.
`Checked.anonymousStatement` still requires a single anonymous source unit.
`checker_selector_output_test` keeps the separate case of two declarations
sharing one `var` binding.

**Deferred replay.** `//devinfra/js/debundle/selectors:deferred_test`
checks a delayed dependency alongside a failed replay, ambiguous anchors
and repeat entries. In [`checker_selector_candidates_test`](../checker/Checker/Selector/Test/CandidatesTest.lean),
compare indexed and exhaustive replay across whole declarations, split units
and statement windows. Each must select only the row referencing the settled
binding. [`match_test`](../selectors/Selector/MatchTest.lean) checks that an
early mismatch cannot hide an unresolved anchor in a later child.

Audit `ExchangePlan.family`, `ExchangePlan.checkedFor?_iff` and
`publicationFamily_behavioral` with `operations_startup_transfer_axioms_test`.
Exercise both sides of the strength check with `mixed_seed_pivot_test` and
`projected_stop_test`.

Use `operations_selector_candidates_test` for indexed versus exhaustive matching,
`authored_spec_test` for chunk coverage and `operations_machine_capture_axioms_test`
for the remaining intrinsic capture proofs.

`corpus_bindings_test` checks helper closure. Pair it with `selector_resolution_test`
and `selector_readback_axioms_test` for the receipt from the prepared chunk.

Compare replay with full settlement in `//devinfra/js/debundle/selectors:deferred_test`,
including nonconsecutive dependents and a disjoint invalid reference.

Use `property_read_test` for independent methods and both crossing directions,
`stable_member_read_test` and `corpus_captures_test` for replacement by a call
or alias, and `admitted_capture_cut_test` for the effective premise domain.

Audit `MachineLiveBindings.evidence` and `MachineExchange.interval?` with
`machine_region_exchange_axioms_test` and `operations_static_segment_axioms_test`.
Run `record_prefix_test`, `machine_exchange_test` and `joint_decision_axioms_test`
to check composition, including a prefix that prevents a later read.

For comma lifting recheck `machine_literal_peer_test` at the nested threshold and one below, the throwing uninitialized left operand, and the literal, mixed-read and sequence axiom tests. `machine_regexp_dispatch_test` checks the ordinary hoisted row and compares the general checker against the oriented exchange audits, including filtered constructor reads.

For checkpoint extension recheck `joint_decision_axioms_test` and
`machine_batch_axioms_test`. Run `machine_exchange_test` and
`linked_exchange_test` with initialized reads, missing writers and
redirected captures. Recheck resets in both orders with
`operations_graph_var_undefined_call_test`.

For host events recheck `property_read_test` with two descriptors on Object,
and reads on both sides of a store through an alias. Recheck the installed
property law, writable intrinsic tests and admitted capture cut audits.

Run the selectors package's `deferred_test` for indirect wakeups, a 1,024-entry
chain against full resolution, and ambiguous or repeated anchors. Recheck
the operations selector candidates, resolution and output tests.

Recheck entry output with `math_member_test` and `reached_fields_test`;
`property_read_test` distinguishes an initial log from a replaced logger.
Keep `writable_intrinsic_snapshot_test` for writes hidden behind local calls.

## Recheck after a change

Run `//devinfra/js/debundle:corejs_read_eval_axioms_test` for
[`ReadEval.check?` and replay](../EsmSplitTest/ReadEvalExamples.lean).
Check the exact cutoff after an unrelated write, both input cells, TDZ
and object coercion. For `?:`, `&&`, `||` and `??`, check both paths, the
original operand value on short circuit, skipped versus selected TDZ
reads and refusal of host-dependent decisions. Run
`checker_machine_projection_test` for the declaration's read set and
`checker_machine_class_static_test` for the live and uninitialized flag
cases and the four- and eight-tick field cutoffs. Check the class scope and
crossed region with `checker_machine_region_test` and
`checker_machine_region_axioms_test`. The CLI's `authored_spec_test` checks
that a class can cross an unrelated declaration but not its input.

Run `machine_heritage_test` and `machine_heritage_axioms_test` in the checker
package for a subclass crossing an unrelated declaration. Check the fuel
boundary, the two prototype links and rejection of a shadowed parent,
a prototype getter and aliases into the crossed region. Run
`linked_class_pivot_test` for the exported subclass and refusal to move
it before its base.

Run `checker_machine_class_members_test` and
`checker_machine_class_members_axioms_test` for lexical class keys.
Check the cutoff, symbol identity, merged accessors, deferred field keys
and rejection of shadowed, host and coercing inputs. For 70 literal methods,
compare the complete published state with the machine at 286 ticks, require
fuel exhaustion at 285 and reject a final key that reads the uninitialized
class name. Check that the machine throws a reference error for that key.
In `machine_heritage_test`, check a subclass with an aliased parent and a
copied key at 15 and 16 ticks. Run `linked_class_pivot_test` for the
exported subclass and a move before its key is initialized.

Run `//devinfra/js/debundle:linked_pivot_check_test` for unit matching.
Check shadowed bindings and the first mismatched capture across direct
and indexed lookups in a two-row schedule.

For the final equivalence check, run `authored_spec_test` (located
exchange refusal) and `host_profile_test` (private state after a failed
startup, controls where a survivor reaches it, and a weak intermediate
layout followed by restored order). Audit `builtins_closed` and
`view_congr` with `corejs_visible_frame_axioms_test`. Audit
`checkMoveNaming` with `checker_graph_readback_trace_axioms_test` and the
accepted replay with `selector_readback_axioms_test` and
`graph_realization_axioms_test`.

For ordered segment certification run `checker_static_segment_test` and
`ordered_local_read_test`. Check that a pausing initializer requires equal
environments even after a row that allows different scopes. Audit
`OrderedMachine.compatible_eq_cached` in `checker_ordered_machine_axioms_test`
and the segment callers in `checker_static_segment_axioms_test`.

For prefix composition run `operations_shared_prefix_test`,
`operations_shared_prefix_axioms_test` and `exchanged_export_read_test`.
Check the saved callee at its actual machine threshold and the suspended
activation before and after the common drain.

For the schedule capture-index refactor, run `property_read_test` in the
checker package. Its independent-read, aliased-store and entry-output cases
exercise capture matching, receiver aliases and the union of source/target
capture IDs used by `Schedule.captureConflicts`.
`stable_member_read_test` checks that a refusal names a method only when
the failed exchange involves one of its readers.

For operand proofs run `operations_machine_projection_axioms_test`,
`arithmetic_frame_axioms_test` and `reached_call_guard_axioms_test`.
Check property reads inside arithmetic in `record_prefix_test` and
inside allocations in `reached_fields_test`. Audit the heap frame in
`machine_path_array_axioms_test`, `machine_nested_array_axioms_test` and
`rotation_observation_axioms_test`.

For record allocation, `machine_nested_array_axioms_test` audits
`MachineLiteralObject.splitField`, `MachineLiteralObject.check?` and
`MachineNestedArray.literalRecord`. It checks `MachineNestedArray.cons`,
`array` and `field` for replay across nested writes, and
`MachineNestedArray.planOn?` for publication. In
`machine_literal_budget_test`, `shadowedPublication` reverses two bindings
for the same name. Compare the full heap with machine execution after
allocating sibling arrays and overwriting a property. Include the array
that became unreachable. The last array reads an operand directly and
under negation. Reject an uninitialized operand at that point, a read
outside the private regions, the wrong destination after a scope change
and a frozen cell in the original scope.
Audit `MachineObject.writesRun`,
`check?`, `publication?` and `budget?` in `machine_literal_budget_axioms_test`.
Run `machine_literal_budget_test` to compare the full state and fuel
boundary with ordinary execution for distinct keys, a duplicate overwrite,
computed keys and a nested record. Check lexical initialization and refusal
of frozen `var` writes there too. `reached_fields_test` compares the
declaration and host allocation states across 8,192 fields, checks source
order and rejects moving a record across a call that reads its destination.

After changing how a row moves ahead of a host call, recheck `reached_fields_test` for
independent and conflicting property reads and `record_rotation_test`
for host-dependent moves. After changing the proposed private heap, also
check `reached_peers_test` and the captured reader in `reached_fields_test`:
a peer calling the reader must still block moving the value it reads.
For host rotation, audit `HostRotation.PeerRoots.extend?`, `PeerRoots.resume`,
`PeerRoots.check?`, `summarized?`, `localWindow?`, `planWindow?`
and `spread?` in `rotation_observation_axioms_test`.
Audit `Compose.Driver.scan` and the history traversal in
`joint_decision_axioms_test`. In `reached_fields_test`, `allocationFrame`
must reject an incomplete frame. With
the complete frame, compare the successor to ordinary machine execution.
Run `record_rotation_test` and `reached_fields_test`. The latter checks
successive declarations crossing a call that captures a separate binding.
A second delayed call reading the moved binding must still block the
move. The `allocationFrame` case also checks that a saved frame retains
the binding reached through a hoisted reader. It rejects a mask missing
that indirect target and a mask missing a later call's direct capture,
then accepts the extended mask. Resume the traversal after two delayed
calls and check that a newly reached reader exposes its target while an
independent binding stays private. Omitting a call from the worklist or
its reader's target from the visited set must fail the check.

The `peerRoots` case checks a cell past
the end of the heap, an object handed to the host, and refusal to extend
the index through an `await` that retains its environment. After assigning
an object to the cell, the stale mask must fail and a fresh traversal must
find the object's region.
Between two scalar declarations,
`allocationFrame` moves a regular expression and checks that the next
allocation can use the returned frame. It must reject the hoisted reader's
target. `promisedClass` checks the same for `localWindow?`.
The batch cases check that a hoisted reader blocks moving the expression
only when the delayed call can reach the reader.
Recheck `machine_batch_axioms_test`
for composition with the residual exchange proof.

For machine job and checked reaction changes, run
`corejs_machine_job_test`, `corejs_job_prefix_test` and
`corejs_machine_job_axioms_test` in the Debundle package.
`suspending_fuel_no_checked_job_test` keeps the graph client's checked
reaction out of the machine fuel proof.

For physical publication run `keep_going_test` (refused then accepted rename and strict replay),
`operations_graph_realization_test` (stale physical spelling), `authored_spec_test` and
`certified_startup_test`. See the [proof map](../PROOF_MAP.md).

For the authored publication boundary, run `selector_registration_test`
and `spec_comments_test`. The
`operation_log_no_selector_publication_test` checks that shared publication
can compile independently of selector resolution and realization.

For request changes, check `Operation.parseLog` and `Operation.checkEntry` before
`GraphState.apply`. Run `:operation_log_no_checker_test` in this package to
keep decoding independent of graph execution and CoreJS. Replay and export
preservation still apply to the decoded operations.

For a rule, assumption, refactor, counterexample or proof failure, update
[ALGORITHM.md](ALGORITHM.md#design-updates) in the same PR. Name the affected premise, proof consumer
and regression or missing evidence. Update the [stage](PLAN.md#current-priorities)
if its status changes and this roadmap if the caller or check changes.

Run the relevant controls on one revision with the fixed authored layout.
Verify original versus emitted public behavior and intended ownership
separately. Label temporary probes and any extra premises in the report.

```bash
p=//devinfra/js/debundle/cli
bbr test "$p":{corpus_declarations,corpus_captures,corpus_exports,selector_gate}_test \
  "$p":{batch_attempt,operations_graph_trace,operations_graph_realization,operations_selector_realization}_test \
  "$p":{certified_startup,materialize_publication,corpus_initialization,input_slices}_test \
  "$p":{selector_realization,graph_realization,legacy_holds,operations_startup_transfer}_axioms_test \
  "$p"/debug/plain_trust:{live_alias,alias_resolution_axioms}_test
```

Run `writable_intrinsic_snapshot_test` for both visible writes and replacement
inside a call. The latter reads through a copied receiver. Require refusal
or the original export in a fresh Node process.

Run `mixed_seed_pivot_test` for nested comma expressions and an
uninitialized operand, `machine_literal_script_test` for the low-budget
throw, and `dense_redirect_test` for equal and unequal redirected spreads.
`joint_decision_axioms_test` checks the shared composition and lift.
`record_prefix_test` combines a computed prefix and a residual frame.

Run `record_prefix_test` for all orders of a record, array, supplier and
multiplication in both directions. `record_scalar_test` checks the final
descriptor after repeated data definitions and rejects a changed initializer.
`record_scalar_axioms_test` follows the shared composition checker.

`record_rotation_test` checks a composite permutation and its inverse
with an admitted Math read. It also rejects a redirected receiver,
a getter and a premature multiplication. Audit the per-row proof with
`record_rotation_axioms_test`.

`operations_string_append_fallback_test` checks both directions and a
hoisted closure. The placement and window tests inspect the reached text,
the complete store and exhaustion below the threshold.

`constant_call_placement_test` exercises a copied callee in both directions,
a redirected result cell and a live alias. `reached_call_cut_test` checks
the same composition under the linked prefix.

`machine_regexp_dispatch_test` checks the shared comparison in both
directions on the construction audit corpus and with the promise removed.
`regexp_audit_test` proves an exchange under the ECMAScript promise for a constructor whose
argument adds two string literals, with the same linked row ids in both
orders. Its throwing-call control remains refused; template substitutions and
identifier reads remain outside this narrow direct proof. The same target now
checks the public `GraphState.apply` route: static addition is accepted with
all-outcomes strength under `.ecmascript`, while moving the marker ahead of a
constructor call that reads it in the temporal dead zone is refused.

The independent private-literal crossing is already handled by
`RotationObservation`: each crossed row must pass the destination-region and
reference checks, while throw and stop boundaries compare visible snapshots.
That supports arbitrary intervening rows satisfying those checks at
up-to-stop strength. It does not justify an all-outcomes state equality: the
existing non-callable-call control in `machine_exchange_test` shows the
private cell initialized in only one thrown state. The string-addition RegExp
case above uses a separate exact machine proof.

`property_read_test`, `installed_property_read_test` and
`operations_machine_projection_test` compare effective promises at the
live binding, including filtered observations and changed suffixes.

`record_prefix_test` checks that offering `.ecmascript` leaves the pure
permutations unconditional. `record_rotation_test` checks that a `Math.PI`
read requires the host premise. `joint_decision_axioms_test` audits the
combined proof.
