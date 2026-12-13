# Code structure: remaining work

Start with the [layout](../README.md#layout) and [proof glossary](../docs/proof_glossary.md). These follow-ups from #22250 can land independently of the schedule proofs.

## Small changes first

1. **Clarify the schedule entry points.** [Operations.Schedule](../operations/Operations/Schedule.lean) calls `checkLinkedSchedules` with existing links. [`checkStructuralSchedule`](../EsmSplit/CoreJS/LinkedPivotCertificate.lean) takes programs instead. Document which work each caller can reuse. Keep the [refusal codes](../EsmSplit/CoreJS/StructuralRefusal.lean) stable: [Operations](../operations/host_profile_test.mjs) and [Excalidraw](../integration/excalidraw/icon_exception_order_test.mjs) assert their strings.
2. **Distinguish checks from certificates.** [`bindingCertificate`](../EsmSplit/CoreJS/BindingCertificate.lean) checks a statement’s footprint and returns a Boolean. Reserve “certificate” in new APIs for evidence supplied to a verifier. Rename existing helpers only alongside work on their callers.
3. **Check reduction requirements before optimizing.** Trace the kernel comments in [Fast](../EsmSplit/Fast.lean) and [ModulePath](../EsmSplit/ModulePath.lean) to concrete proof users, including `decide +kernel`. Keep the rationale where a proof depends on reduction.
4. **Check consumers before moving experiments.** [NativeJs](../native_js/README.md) parses JavaScript for Operations. The [Node tools](../frontend/README.md) support comparisons and translation experiments. Check Lean imports, Bazel reverse dependencies, scripts and fixtures before moving a tool under `x/`. A tool outside the CLI can still be a test oracle.

## Defer broad renames

The remaining proposals from #22250 are grouped below for reference. Revisit broad moves only for a specific dependency or naming conflict.

For a necessary move, change one module and its callers together. Update imports, Bazel labels, [Lake roots](../lakefile.toml) and links. Compare `lean_proof_test` modules and required theorems before and after the rename, then run the affected tests and axiom audits. Keep proof changes separate.

Paths relative to `devinfra/js/debundle/lean/`.

## 1. Operations naming

- Align the declaration namespace `EsmSplit.Approaches.Operations` with the `Operations.*` modules in [operations/Operations/](../operations/Operations/).
- Rename `Graph.lean` to `OperationLog.lean` and `Resolved.lean` to `ResolverPlacement.lean`.

## 2. `Linked*` → `CoreJS/Schedule/`

"Linked" names the post-link schedule checker (namespace `CoreJS.LinkedBehavior`) and, separately, graph lowering (`LinkedInput`). One PR per namespace so rebases are one `sed`.

| Old                                                                                                            | New                                                                        |
| -------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------- |
| namespace `CoreJS.LinkedBehavior`                                                                              | `CoreJS.Schedule`                                                          |
| `CoreJS/LinkedBehavior.lean` (`NormalEquivalent`, `ScheduleEquivalent`, `Guarantee`)                           | `CoreJS/Schedule/Equivalence.lean`                                         |
| `CoreJS/LinkedPivotCertificate.lean`, `checkLinkedSchedules`                                                   | `CoreJS/Schedule/Check.lean`, `checkSchedules`                             |
| `CoreJS/LinkedPivot{,Check,Init,Reads}.lean`                                                                   | `CoreJS/Schedule/{Pivot,PivotFrame,PivotInit,PivotReads}.lean`             |
| `CoreJS/KeptPivot.lean`                                                                                        | `CoreJS/Schedule/PivotEnvelope.lean` (its subject is the envelope `A`)     |
| `CoreJS/ThrowPivot.lean`, `ThrowEquivalent.lean`                                                               | `CoreJS/Schedule/{PivotThrows,ThrowEquivalent}.lean`                       |
| `CoreJS/QuietAhead.lean`                                                                                       | `CoreJS/Schedule/NeverThrows.lean` (it proves `NeverThrows`)               |
| `CoreJS/LinkWorld.lean`                                                                                        | `CoreJS/Schedule/LinkState.lean`                                           |
| `CoreJS/{HiddenRegion,StructuralRefusal,ExactProjectedSwap,PrefixProjection,LiteralSwapCheck,StateMatch}.lean` | `CoreJS/Schedule/…` (`StructuralRefusal` → `Refusal`)                      |
| `CoreJS/Move.lean` (allocation-region locality)                                                                | `CoreJS/Schedule/RegionLocal.lean` (frees `Move` for the operation)        |
| `CoreJS/Split.lean` (`order_kept_preserves`)                                                                   | `CoreJS/Schedule/OrderKept.lean` (frees `Split`)                           |
| `CoreJS/LinkedInput.lean`, namespace `CoreJS.LinkedInput`                                                      | `CoreJS/GraphInput.lean`, `CoreJS.GraphInput`                              |
| `CoreJS/LinkedCells.lean`                                                                                      | `CoreJS/LinkCells.lean`                                                    |
| `CoreJS/LinkedDeployment.lean`                                                                                 | `CoreJS/DynamicImportScope.lean` (it resolves dynamic-import target names) |

## 3. Vocabulary from dead designs (after 2; one PR per term)

- Treat checker renames as internal cleanup. Keep public refusal codes stable.
- **Not approved (#22260):** `Operations/Move.lean` still builds the first planner's `EsmSplit.{Spec, Selector, Bundle, Stmt, Plan}` internally (`Selector` collides with `../selectors/`, `EsmSplit.Stmt` with `CoreJS.Stmt`). Proposed: `Placement`, `UnitRef`, `Footprints`/`Footprint`, `Fast.lean` → `Planner.lean`, `ModulePlan`. Ask the owner.
- Decide whether to keep the executable targets in [`lakefile.toml`](../lakefile.toml) or retain only the `lean_lib`s editors need.

## 4. Research tracks → `x/`, frontend split

The footprint analysis and validator Lean modules (`Effects*`, `Intrinsic*`, `Translate*`, `LowerMain`) live in `x/translation_validation/`. Remaining moves: frontend diagnostics (`syntax_inventory`, `host_inventory.mjs`) → `frontend/`; the JavaScript harnesses `translation/`, `effects/` and `mutants/` → `x/`; `experiments/` → `x/experiments/`. `Correct` stays: `axioms_test` audits it with `Plan` and `Fast`, which Operations still imports. Paired gaffer PR for `host_inventory/run.sh` and `operations-cli-inventory/scripts/build_operations.sh`, which read `translation/`.

Docs in the same spirit: `PROOF_DESIGN.md` (merge still-wanted parts into `docs/`), `linked_replay_blocker_census_2026_11_25.md`: keep lessons in `docs/lessons_learned.md`, delete the rest. Split `operations/README.md` by section into `operations/docs/`.

## 5. Namespace = directory (last, only if the owner wants it)

Files under `EsmSplit/` declare `CoreJS`, `ESTree`, `Effects`, `Lower`, `Translate`, not `EsmSplit`. Drop the `EsmSplit/` prefix for those trees. Touches every file and every `lean_proof_test` list; highest churn, lowest reader value.
