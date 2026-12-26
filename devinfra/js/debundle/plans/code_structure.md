# Debundle structure

[Layout](../README.md#layout) · [Module boundaries and checks](../ARCHITECTURE.md#changing-module-boundaries)
· [Proposals from #22250](https://github.com/agentydragon/ducktape/pull/22250)

## Before moving code

- Trace kernel reduction in [Planner](../split_plan/Planner.lean) and
  [ModulePath](../split_plan/ModulePath.lean) to concrete proof users
  (`decide +kernel`). Keep rationale at each dependency.
- Check Lean imports, Bazel reverse dependencies, fixtures and both repos'
  scripts. Keep `Plan` and `Planner` under
  [`axioms_test`](../split_plan/BUILD.bazel). Keep Node test oracles.
- Move one module with its callers, labels and links. Compare `lean_proof_test` modules and required theorems.
  Run affected tests and axiom audits. Separate proof changes.

## Revisit for a concrete dependency or naming conflict

- Align `Checker.*` modules with `Debundle.Checker` declarations.
  Consider [Graph](../checker/Checker/Graph.lean) → `OperationLog` and
  [Resolved](../checker/Checker/Resolved.lean) → `ResolverPlacement`.
  Preserve public refusal codes.
- Split [the manual](../cli/README.md) by topic under `cli/docs/`.
