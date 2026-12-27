# Where a split is checked

Start with the [acceptance contract](../cli/SPEC.md) and [algorithm](../cli/ALGORITHM.md).
The [entry point](../cli/Main.lean) dispatches commands and starts
[REPL sessions](../cli/REPL.lean). [Run](../cli/Application/Run.lean) checks
each request and [Verdict](../cli/Reporting/Verdict.lean) renders its result.
[RunLog](../cli/Application/RunLog.lean)
and [RunAuthored](../cli/Application/RunAuthored.lean) share
[startup checks](../cli/Application/Startup.lean) and
[graph publication](../cli/Application/PublishGraph.lean).
Certificates depend on the check context; the report sink adds IO references
and a separate [time budget](../checker/Startup/ExecutionBudget.lean) per phase.

## Follow a request

1. [Flags](../cli/Args.lean) select the input mode.
   [Parse](../operation_log/Parse.lean) checks the entire log against
   the [operation types](../operation_log/Operation.lean). A malformed
   request fails before execution, even in keep-going mode. For authored inputs,
   [candidate matching](../checker/Ownership/Candidates.lean) uses the
   [selector library](../selector/). [Resolved](../checker/Ownership/Moves.lean)
   turns ownership into a batch of moves.
2. [Module intake](../checker/Graph/Module.lean) checks static requests
   and reserves dynamic resources. [Identity](../checker/Graph/Identity.lean)
   translates file ordinals to graph IDs. Preserve the distinction when adding a
   new source of selections. [Input](../checker/Graph/Input.lean)
   completes lowering before [SourceIndex](../checker/Graph/SourceIndex.lean)
   assigns interval starts for the placement pass.
3. [File planning](../checker/Graph/Plan.lean) constructs module
   assignments and proves that standalone and batch moves preserve each
   part's source. [Replay](../checker/Graph/Replay.lean) numbers failures and
   proves the accepted subsequence replays. [Reporting](../cli/Reporting/Refusal.lean)
   renders the checker-specific evidence.
   [GraphState.init](../checker/Graph/State.lean) installs the original graph.
   [GraphState.rename](../checker/Graph/RenameState.lean) changes display names and
   proves that the installed programs and source rows stay fixed.
   [GraphState.apply](../checker/Graph/Transition.lean) checks transitions.
   A batch checks its final layout by [comparing the two
   orders](../checker/Compare/). [Summaries](../checker/Footprint/)
   describe one statement each. Keep general execution laws in CoreJS.
4. [Replay](../checker/Graph/Replay.lean) also proves that skipping
   refusals is equivalent to applying the accepted subsequence. Use
   [refusal rows](../checker/Refusal/Basic.lean) for diagnostics.
5. [OutputLayout.stage](../checker/Graph/Output.lean) checks the
   staged tree once. [Graph realization](../checker/Graph/Realization.lean)
   accounts for written imports and returns the verified decode.
   [Publication](../cli/Application/PublishGraph.lean) ties
   selection, reinstallation and startup to that decode before promotion.
   [Guarantee reports](../cli/Reporting/Guarantee.lean) say how much of the
   split the reference run reached.

## Where to add a semantic rule

[Lowering](../corejs/Lowering/) translates the typed ESTree input.
[Runtime](../corejs/Runtime/) owns shared ECMAScript operations.
The [suspending machine](../corejs/Machine/) executes the linked schedule.
Each operation has one [`Keeps` rule](../corejs/Preserve/Keeps.lean): it
leaves memory that nothing visible refers to unchanged, and a larger
step bound does not change its result.
State the rule of a new operation with [`keeps_rule`](../corejs/Preserve/Walk.lean).

[Modules](../corejs/Modules/) owns linking and installation.
[Host](../corejs/HostContract/) describes the assumptions admitted by the model.
To let the checker follow a new kind of statement, extend the
[interpreter](../checker/Footprint/Interpreter.lean) and return a
summary with its proof. The comparison needs no change.
[How the check works](../cli/ALGORITHM.md)

## Changing module boundaries

Put a test in `FooTest.lean` beside `Foo.lean`, and tests of whole
applications in [integration](../integration/). Keep exported theorem names stable when moving a file. Update
Lean imports, source labels and proof audit `modules` together, and check that
the audits still require the same theorems. A
module's name is the target's `import_prefix` plus its path below the Bazel
package: `corejs/Machine/Call.lean` is
`CoreJS.Machine.Call`. A nested BUILD file changes that calculation.

Use Bazel visibility for direct dependencies across packages. The CLI is private
by default. Only the parent package can depend on `cli:main`. Put tests that
need CLI internals in `cli/` so the checker never needs access to them.

Use dependency checks for paths through other targets and for boundaries
within a package. For example:

- `operation_log:operation_log_no_checker_test` keeps decoding independent of
  the checker and CoreJS.
- `checker:input_no_planner_test` and `cli:args_no_planner_test` keep input
  handling independent of the graph transition and schedule checker.
- `checker:graph_no_application_test` keeps graph transitions independent of
  CLI code and output construction.

In `//devinfra/js/debundle/corejs`, `host_promise_and_value_no_evaluation_test`
keeps the host promise and object model independent of the evaluator, checked
linking and equivalence proofs.

These checks cover Bazel dependencies. The runtime guard examines executable calls and
the axiom audits check theorem dependencies; neither substitutes for a CLI
fixture that verifies publication or refusal.
