# Where a split is checked

Start with the [acceptance contract](../cli/SPEC.md) and [algorithm](../cli/ALGORITHM.md). The CLI reads YAML specs;
`--trial-batch` and `--repl` check provisional layouts without publishing files. A full run resolves one complete layout,
checks it, and publishes only after output readback succeeds.

## Resolve one layout

1. [Flags](../cli/Args.lean) select the YAML spec mode. [Candidate matching](../checker/Ownership/Candidates.lean) uses
   the [selector library](../selector/) to find each authored claim. [Resolved](../checker/Ownership/Moves.lean)
   combines the claims, declarations, and required import lists into `Resolved.Proposal.layout`. This is the single
   layout checked by a run; unresolved or conflicting claims fail before graph checking.
2. [Module intake](../checker/Graph/Module.lean) reads the reachable static graph and reserves dynamic resources.
   [Identity](../checker/Graph/Identity.lean) maps file ordinals to graph IDs. [Input](../checker/Graph/Input.lean)
   completes lowering before [SourceIndex](../checker/Graph/SourceIndex.lean) assigns interval starts for the placement
   pass. [LinkedGraph.init](../checker/Graph/State.lean) links the input once. Trials reuse this graph.
3. [LinkedGraph.applyLayout](../checker/Graph/Transition.lean) installs all moves and module declarations together
   and checks the result against the original. It returns a `GraphState`, which cannot serve as input to another
   layout. [Renames](../checker/Graph/RenameState.lean) change readable names on that checked result while preserving
   the installed programs and source rows.
4. The comparison checks the complete statement orders. [Summaries](../checker/Footprint/) describe one statement each;
   [Evidence](../checker/Refusal/Evidence.lean) locates the statements of a refused split. Keep shared execution laws in CoreJS.
5. [OutputLayout.stage](../checker/Graph/Output.lean) stages the tree once. [Graph realization](../checker/Graph/Realization.lean)
   checks imports and returns the verified decode. [Publication](../cli/Application/PublishGraph.lean) ties the resolved
   layout, reinstallation, and startup result to that decode before promoting the directory.

The JSON verdict reports the resolved `moves`, ordered `renames`, `checks`, and, when startup runs, per-unit `guarantees`.
A refused layout publishes nothing. Trial modes report provisional checks and never publish files.

## Checking for shared frontend mistakes

[UnitMatchTest](../corejs/Equivalence/UnitMatchTest.lean) compares the compiled indexed linker with a run that gives
each statement its entire module scope, including when initializing hoisted functions. Both runs still share lowering,
module lookup and closure capture. Hand-computed values and throws check each run separately. For closures that never
run, the test redirects individual bindings in hand-built CoreJS and checks which changes the matcher detects.

[Fresh Node clients](../cli/tests/corpus/corpus_saved_closure_test.mjs) exercise the original and published files in
separate processes. They check live exports after calls and throws, including writes to cells that start equal. These
checks cover the exercised paths; they do not prove that lowering preserves all JavaScript behavior.

## Where to add a semantic rule

[Lowering](../corejs/Lowering/) translates typed ESTree input. [Runtime](../corejs/Runtime/) owns shared ECMAScript
operations. The [suspending machine](../corejs/Machine/) executes the linked schedule. Each operation has one
[`Keeps` rule](../corejs/Preserve/Keeps.lean): it leaves memory that nothing visible refers to unchanged, and a larger
step bound does not change its result. State the rule of a new operation with
[`keeps_rule`](../corejs/Preserve/Walk.lean).

[Modules](../corejs/Modules/) owns linking and installation. [Host](../corejs/HostContract/) describes the assumptions
admitted by the model. To let the checker follow a new kind of statement, extend the
[interpreter](../checker/Footprint/Interpreter.lean) and return a summary with its proof. The comparison needs no change.

[Host modules](../cli/README.md#host-modules) have no JavaScript source. After discovering all the
importers, [graph input](../checker/Graph/Input.lean) builds the [world operation and export cells](../corejs/Modules/HostModule.lean)
directly. The graph name and ordered export table identify the input for selector receipts.
Two model-only rows let site checks count that operation and its export table in the same
graph as the files. Readback reconstructs the operation from the public names and checks the rows
against their original module path and graph ordinals before comparing the programs.

## Changing module boundaries

Put a test in `FooTest.lean` beside `Foo.lean`, and tests of whole applications in [integration](../integration/). Keep
exported theorem names stable when moving a file. Update Lean imports, source labels and proof audit `modules` together,
and check that the audits still require the same theorems. A module's name is the target's `import_prefix` plus its path
below the Bazel package: `corejs/Machine/Call.lean` is `CoreJS.Machine.Call`. A nested BUILD file changes that
calculation.

Use Bazel visibility for direct dependencies across packages. The CLI is private by default. Only the parent package can
depend on `cli:main`. Put tests that need CLI internals in `cli/` so the checker never needs access to them.

Use dependency checks for paths through other targets and for boundaries within a package. For example:

- `checker:input_no_planner_test` and `cli:args_no_planner_test` keep input handling independent of graph checking.
- `checker:graph_no_application_test` keeps graph transitions independent of CLI code and output construction.

In `//devinfra/js/debundle/corejs`, `host_promise_and_value_no_evaluation_test` keeps the host promise and object model
independent of the evaluator, checked linking and equivalence proofs.

These checks cover Bazel dependencies. The runtime guard examines executable calls and the axiom audits check theorem
dependencies; neither substitutes for a CLI fixture that verifies publication or refusal.
