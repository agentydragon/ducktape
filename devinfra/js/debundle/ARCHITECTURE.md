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
   A batch checks its final layout. [Schedule](checker/Checker/Schedule.lean)
   and the [machine checks](checker/Checker/Machine/) supply evidence for
   particular programs. Keep general execution laws in CoreJS.
4. [Replay](checker/Checker/Graph/Replay.lean) proves that skipping refusals
   is equivalent to applying the accepted subsequence. Graph-specific theorems
   then establish which properties survive the replay. Use
   [refusal rows](checker/Checker/Diagnostics/Refusal.lean) for diagnostics;
   the proof in `CheckedLayout` refers to the installed program itself.
5. [OutputLayout.stage](checker/Checker/Graph/Output.lean) checks the
   staged tree once. [Graph realization](checker/Checker/Graph/Realization.lean)
   accounts for written imports and returns the verified decode.
   [Publication](cli/Cli/Application/PublishGraph.lean) ties
   selection, reinstallation and startup to that decode before promotion.
   The [scalar](checker/Checker/Scalar/Tree.lean) and
   [held reader](checker/Checker/Test/Fixtures/LiveThrowFixture.lean)
   fixtures use the same gate. [Guarantee reports](cli/Cli/Reporting/Guarantee.lean)
   classify the reference run's coverage separately from the proved strength.

## Which schedule check to call

[PreparedLayout.finish](checker/Checker/Graph.lean) passes its linked
pair and delayed incoming regions to [checkMoveNaming](checker/Checker/Schedule.lean).
It needs the structured refusal to report the crossing and source locations.
`checkMoveSchedule` starts from two programs and builds the pair.
`checkLinkedMove` accepts the pair but returns just the reason on failure.

For a new initializer, start with the [row laws](checker/Checker/Machine/Prefix.lean).
[Preparation](checker/Checker/Schedule/Prepare.lean) shares checks on
the two orders. [JointDecision](checker/Checker/JointDecision.lean)
can compare the changed rows together. A proof by individual crossings
instead follows the positions on the evolving schedule. Preserve the first
refusal and distinguish untested positions. [Preview](checker/Checker/PreviewReceipt.lean)
reads the saved evidence. A list of positions alone proves nothing.

## Where to add a semantic rule

[Lowering](EsmSplit/CoreJS/Lowering/) translates the typed ESTree input.
[Runtime](EsmSplit/CoreJS/Runtime/) owns shared ECMAScript operations.
The [suspending machine](EsmSplit/CoreJS/Machine/) executes the linked schedule.
Its [frame laws](EsmSplit/CoreJS/Machine/Frame/) support
reasoning about what a step leaves unchanged.

[Modules](EsmSplit/CoreJS/Modules/) owns linking and installation.
[Host](EsmSplit/CoreJS/Host/) describes the assumptions admitted by the model.
[Observation](EsmSplit/CoreJS/Observation/) and [equivalence](EsmSplit/CoreJS/Equivalence/)
specify the behavior that must agree. Put reusable preservation results under
[Transformation](EsmSplit/CoreJS/Transformation/) and the procedure that
recognizes a specific layout in the [checker](checker/Checker/).
See the [verification roadmap](cli/VERIFICATION_ROADMAP.md) for the
proof, fixture and unsafe control to revisit.

## Changing module boundaries

Use a feature's `Test/` directory for nearby controls, [EsmSplitTest](EsmSplitTest/)
for standalone model examples and tests, and [integration](integration/) for
applications. Keep exported theorem names stable when moving a file. Update
Lean imports, source labels and proof audit `modules` together. The existing
Bazel packages supply the module roots: `checker/Checker/Graph/Replay.lean`
is `Checker.Graph.Replay`. A nested BUILD file changes that calculation.

Run the dependency checks in `//devinfra/js/debundle/checker`:

- `operation_log_no_checker_test`: decoding must stay independent of CoreJS.
- `input_no_planner_test`: input handling and generic replay must stay independent
  of the graph transition and schedule checker.
- `graph_no_application_test`: graph transitions must stay independent of CLI
  flags, output construction and guarantee reporting.

These checks cover imports. The runtime guard examines executable calls and
the axiom audits check theorem dependencies; neither substitutes for a CLI
fixture that verifies publication or refusal.
