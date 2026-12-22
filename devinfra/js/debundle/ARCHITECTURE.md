# Where a split is checked

Start with the [acceptance contract](operations/SPEC.md) and [algorithm](operations/ALGORITHM.md).
The [entry point](operations/Operations/Main.lean) accepts an operation log or an
authored selector tree. [RunLog](operations/Operations/Application/RunLog.lean)
and [RunAuthored](operations/Operations/Application/RunAuthored.lean) share
[startup checks](operations/Operations/Application/Startup.lean) and
[graph publication](operations/Operations/Application/PublishGraph.lean).
Certificates depend on the check context; the report sink adds IO references
and a separate [time budget](operations/Operations/ExecutionBudget.lean) per phase.

## Follow a request

1. [Flags](operations/Operations/Cli/Args.lean) select the input mode.
   [Parse](operations/Operations/Request/Parse.lean) checks the entire log against
   the [operation types](operations/Operations/Request/Operation.lean). A malformed
   request fails before execution, even in keep-going mode. For authored inputs,
   [candidate matching](operations/Operations/Selector/Candidates.lean) uses the
   [selector library](selectors/Selector/). [Resolved](operations/Operations/Resolved.lean)
   turns ownership into a batch of moves.
2. [Module intake](operations/Operations/Graph/Module.lean) checks static requests
   and reserves dynamic resources. [Identity](operations/Operations/Graph/Identity.lean)
   translates file ordinals to graph IDs. Preserve the distinction when adding a
   new source of selections. [Input](operations/Operations/Graph/Input.lean)
   completes lowering before [SourceIndex](operations/Operations/Graph/SourceIndex.lean)
   assigns interval starts for the placement pass.
3. [File planning](operations/Operations/Graph/Plan.lean) constructs module
   assignments and proves that standalone and batch moves preserve each
   part's source. [Replay](operations/Operations/Replay/Execution.lean) numbers failures and
   proves the accepted subsequence replays. [Reporting](operations/Operations/Reporting/Refusal.lean)
   renders the checker-specific evidence.
   [GraphState.apply](operations/Operations/Graph.lean) checks transitions.
   A batch checks its final layout. [Schedule](operations/Operations/Schedule.lean)
   and the [machine checks](operations/Operations/Machine/) supply evidence for
   particular programs. Keep general execution laws in CoreJS.
4. [Replay](operations/Operations/Graph/Replay.lean) proves that skipping refusals
   is equivalent to applying the accepted subsequence. Graph-specific theorems
   then establish which properties survive the replay. Use
   [refusal rows](operations/Operations/Diagnostics/Refusal.lean) for diagnostics;
   the proof in `CheckedLayout` refers to the installed program itself.
5. [OutputLayout.stage](operations/Operations/Graph/Output.lean) checks the
   staged tree once. [Graph realization](operations/Operations/Graph/Realization.lean)
   accounts for written imports and returns the verified decode.
   [Publication](operations/Operations/Application/PublishGraph.lean) ties
   selection, reinstallation and startup to that decode before promotion.
   The [scalar](operations/Operations/Scalar/Tree.lean) and
   [held reader](operations/Operations/Test/Fixtures/LiveThrowFixture.lean)
   fixtures use the same gate. [Guarantee reports](operations/Operations/Reporting/Guarantee.lean)
   classify the reference run's coverage separately from the proved strength.

## Which schedule check to call

[PreparedLayout.finish](operations/Operations/Graph.lean) passes its linked
pair and delayed incoming regions to [checkMoveNaming](operations/Operations/Schedule.lean).
It needs the structured refusal to report the crossing and source locations.
`checkMoveSchedule` starts from two programs and builds the pair.
`checkLinkedMove` accepts the pair but returns just the reason on failure.

For a new initializer, start with the [row laws](operations/Operations/Machine/Prefix.lean).
[Preparation](operations/Operations/Schedule/Prepare.lean) shares checks on
the two orders. [JointDecision](operations/Operations/JointDecision.lean)
can compare the changed rows together. A proof by individual crossings
instead follows the positions on the evolving schedule. Preserve the first
refusal and distinguish untested positions. [Preview](operations/Operations/PreviewReceipt.lean)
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
recognizes a specific layout under [Operations](operations/Operations/).
See the [verification roadmap](operations/VERIFICATION_ROADMAP.md) for the
proof, fixture and unsafe control to revisit.

## Changing module boundaries

Use a feature's `Test/` directory for nearby controls, [EsmSplitTest](EsmSplitTest/)
for standalone model examples and tests, and [integration](integration/) for
applications. Keep exported theorem names stable when moving a file. Update
Lean imports, source labels and proof audit `modules` together. The existing
Bazel packages supply the module roots: `operations/Operations/Graph/Replay.lean`
is `Operations.Graph.Replay`. A nested BUILD file changes that calculation.

Run the dependency checks in `//devinfra/js/debundle/operations`:

- `operation_log_no_checker_test`: decoding must stay independent of CoreJS.
- `input_no_planner_test`: input handling and generic replay must stay independent
  of the graph transition and schedule checker.
- `graph_no_application_test`: graph transitions must stay independent of CLI
  flags, output construction and guarantee reporting.

These checks cover imports. The runtime guard examines executable calls and
the axiom audits check theorem dependencies; neither substitutes for a CLI
fixture that verifies publication or refusal.
