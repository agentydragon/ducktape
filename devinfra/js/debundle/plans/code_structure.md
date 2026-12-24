# Code structure: remaining work

Start with the [layout](../README.md#layout) and [glossary](../docs/glossary.md). These follow-ups from #22250 can land independently of the schedule proofs.

## Small changes first

1. **Check reduction requirements before optimizing.** Trace the kernel comments in [Planner](../EsmSplit/Planner.lean) and [ModulePath](../EsmSplit/ModulePath.lean) to concrete proof users, including `decide +kernel`. Keep the rationale where a proof depends on reduction.
2. **Check consumers before moving experiments.** [NativeJs](../native_js/README.md) parses JavaScript for Debundle. The [Node tools](../frontend/README.md) support comparisons and translation experiments. Check Lean imports, Bazel reverse dependencies, scripts and fixtures before moving a tool under `x/`. A tool outside the CLI can still be a test oracle.

## Defer broad renames

The remaining proposals from #22250 are grouped below for reference. Revisit broad moves only for a specific dependency or naming conflict.

For a necessary move, change one module and its callers together. Update imports, Bazel labels, [Lake roots](../lakefile.toml) and links. Compare `lean_proof_test` modules and required theorems before and after the rename, then run the affected tests and axiom audits. Keep proof changes separate.

Paths relative to `devinfra/js/debundle/`.

## 1. Debundle naming

- Align the declaration namespace `Debundle.Checker` with the `Debundle.*` modules in [checker/Checker/](../checker/Checker/).
- Rename `Graph.lean` to `OperationLog.lean` and `Resolved.lean` to `ResolverPlacement.lean`.

## 2. Vocabulary from dead designs (one PR per term)

- Treat checker renames as internal cleanup. Keep public refusal codes stable.
- Decide whether to keep the executable targets in [`lakefile.toml`](../lakefile.toml) or retain only the `lean_lib`s editors need.

## 3. Research tracks → `x/`, frontend split

The footprint analysis and validator Lean modules (`Effects*`, `Intrinsic*`, `Translate*`, `LowerMain`) live in `x/translation_validation/`. Remaining moves: frontend diagnostics (`syntax_inventory`, `host_inventory.mjs`) → `frontend/`; the JavaScript harnesses `translation/`, `effects/` and `mutants/` → `x/`. `Correct` stays: `axioms_test` audits it with `Plan` and `Planner`, which Debundle still imports. Paired gaffer PR for `host_inventory/run.sh` and `operations-cli-inventory/scripts/build_operations.sh`, which read `translation/`.

Split `cli/README.md` by section into `cli/docs/`.

## 4. Namespace = directory (last, only if the owner wants it)

Files under `EsmSplit/` declare `CoreJS`, `ESTree`, `Effects`, `Lower`, `Translate`, not `EsmSplit`. Drop the `EsmSplit/` prefix for those trees. Touches every file and every `lean_proof_test` list; highest churn, lowest reader value.
