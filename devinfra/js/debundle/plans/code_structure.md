# Debundle structure

[Layout](../README.md#layout) · [Module boundaries and checks](../ARCHITECTURE.md#changing-module-boundaries)
· [Proposals from #22250](https://github.com/agentydragon/ducktape/pull/22250)

## Before moving code

- Trace kernel reduction in [Planner](../EsmSplit/Planner.lean) and
  [ModulePath](../EsmSplit/ModulePath.lean) to concrete proof users
  (`decide +kernel`). Keep rationale at each dependency.
- Check Lean imports, Bazel reverse dependencies, fixtures and both repos'
  scripts. Keep [`Correct`](../EsmSplit/Correct.lean) with `Plan` and
  `Planner` under [`axioms_test`](../BUILD.bazel). Keep Node test oracles.
- Move one module with its callers, labels, [Lake roots](../lakefile.toml)
  and links. Compare `lean_proof_test` modules and required theorems.
  Run affected tests and axiom audits. Separate proof changes.

## Revisit for a concrete dependency or naming conflict

- Consider [syntax](../translation/syntax_inventory.mjs) and
  [host](../translation/host_inventory.mjs) inventories for [frontend/](../frontend/README.md),
  and the [translation](../translation/), [effects](../effects/) and
  [mutants](../mutants/) harnesses for [x/](../x/).
  Update Gaffer's `devinfra/debundle/host_inventory/run.sh` with any host
  inventory move. Check the debug script `operations-cli-inventory/scripts/build_operations.sh`
  separately. It names the old `lean/translation/` runfiles.
- Align `Checker.*` modules with `Debundle.Checker` declarations.
  Consider [Graph](../checker/Checker/Graph.lean) → `OperationLog` and
  [Resolved](../checker/Checker/Resolved.lean) → `ResolverPlacement`.
  Preserve public refusal codes. Decide whether editors need Lake executables or just libraries.
- Split [the manual](../cli/README.md) by topic under `cli/docs/`.
- Only with owner approval, consider dropping the `EsmSplit/` prefix for
  `CoreJS` and `ESTree`. Account for all proof audits. [Translation validation](../x/translation_validation/)
  has its own root.
