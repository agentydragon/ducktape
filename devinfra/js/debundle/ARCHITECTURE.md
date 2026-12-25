# Where a split is checked

Start with the [acceptance contract](cli/SPEC.md) and [algorithm](cli/ALGORITHM.md).
The [entry point](cli/Cli/Main.lean) accepts an operation log or an
authored selector tree. [RunLog](cli/Cli/Application/RunLog.lean)
and [RunAuthored](cli/Cli/Application/RunAuthored.lean) share
[startup checks](cli/Cli/Application/Startup.lean) and
[graph publication](cli/Cli/Application/PublishGraph.lean).
Certificates depend on the check context; the report sink adds IO references
and a separate [time budget](checker/Checker/ExecutionBudget.lean) per phase.

## Follow a request

1. [Flags](cli/Cli/Args.lean) select the input mode.
   [Parse](request/Request/Parse.lean) checks the entire log against
   the [operation types](request/Request/Operation.lean). A malformed
   request fails before execution, even in keep-going mode. For authored inputs,
   [candidate matching](checker/Checker/Selector/Candidates.lean) uses the
   [selector library](selectors/Selector/). [Resolved](checker/Checker/Resolved.lean)
   turns ownership into a batch of moves.
2. [Module intake](checker/Checker/Graph/Module.lean) checks static requests
   and reserves dynamic resources. [Identity](checker/Checker/Graph/Identity.lean)
   translates file ordinals to graph IDs. Preserve the distinction when adding a
   new source of selections. [Input](checker/Checker/Graph/Input.lean)
   completes lowering before [SourceIndex](checker/Checker/Graph/SourceIndex.lean)
   assigns interval starts for the placement pass.
3. [File planning](checker/Checker/Graph/Plan.lean) constructs module
   assignments and proves that standalone and batch moves preserve each
   part's source. [Replay](checker/Checker/Replay/Execution.lean) numbers failures and
   proves the accepted subsequence replays. [Reporting](cli/Cli/Reporting/Refusal.lean)
   renders the checker-specific evidence.
   [GraphState.apply](checker/Checker/Graph.lean) checks transitions.
   A batch checks its final layout by [comparing the two
   orders](checker/Checker/Relational/). [Summaries](checker/Checker/Machine/Footprint/)
   describe one statement each. Keep general execution laws in CoreJS.
4. [Replay](checker/Checker/Replay/Execution.lean) also proves that skipping
   refusals is equivalent to applying the accepted subsequence. Use
   [refusal rows](checker/Checker/Diagnostics/Refusal.lean) for diagnostics.
5. [OutputLayout.stage](checker/Checker/Graph/Output.lean) checks the
   staged tree once. [Graph realization](checker/Checker/Graph/Realization.lean)
   accounts for written imports and returns the verified decode.
   [Publication](cli/Cli/Application/PublishGraph.lean) ties
   selection, reinstallation and startup to that decode before promotion.
   [Guarantee reports](cli/Cli/Reporting/Guarantee.lean) say how much of the
   split the reference run reached.

## Where to add a semantic rule

[Lowering](EsmSplit/CoreJS/Lowering/) translates the typed ESTree input.
[Runtime](EsmSplit/CoreJS/Runtime/) owns shared ECMAScript operations.
The [suspending machine](EsmSplit/CoreJS/Machine/) executes the linked schedule.
Its [frame laws](EsmSplit/CoreJS/Machine/Frame/) support
reasoning about what a step leaves unchanged.

[Modules](EsmSplit/CoreJS/Modules/) owns linking and installation.
[Host](EsmSplit/CoreJS/Host/) describes the assumptions admitted by the model.
To let the checker follow a new kind of statement, extend the
[interpreter](checker/Checker/Machine/Footprint/Interpreter.lean) and return a
summary with its proof. The comparison needs no change.
[How the check works](cli/ALGORITHM.md)

## Changing module boundaries

Use a feature's `Test/` directory for nearby controls, [EsmSplitTest](EsmSplitTest/)
for standalone model examples and tests, and [integration](integration/) for
applications. Keep exported theorem names stable when moving a file. Update
Lean imports, source labels and proof audit `modules` together. The existing
Bazel packages supply the module roots: `checker/Checker/Graph/Output.lean`
is `Checker.Graph.Output`. A nested BUILD file changes that calculation.

Run the dependency checks in `//devinfra/js/debundle/checker`:

- `operation_log_no_checker_test`: decoding must stay independent of CoreJS.
- `input_no_planner_test`: input handling and generic replay must stay independent
  of the graph transition and schedule checker.
- `graph_no_application_test`: graph transitions must stay independent of CLI
  flags, output construction and guarantee reporting.

These checks cover imports. The runtime guard examines executable calls and
the axiom audits check theorem dependencies; neither substitutes for a CLI
fixture that verifies publication or refusal.
