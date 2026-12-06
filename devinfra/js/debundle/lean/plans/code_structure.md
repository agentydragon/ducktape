# Code structure: remaining renames and moves

From the 2026-12-05 structure review (#22250). Landed: README/AGENTS lead with Operations (#22254), `PLAN.md` → `SPEC.md` (#22256), plan burn-down (#22258), `LinkedCertificate` deleted (#22259), proof-only CoreJS roots → `x/corejs_research/` (#22272), Operations untangled from ordered-plan constructors + ordered-plan → `x/ordered_plan/` (#22260), `SPLIT_PROOF_*` → `DEBUNDLE_LEAN_*` and launcher renames (#22318).

Each step is its own PR: pure `git mv` + import/namespace rewrites + `BUILD.bazel` + `lean_proof_test` `modules`/`required_theorems` lists, no logic change. A namespace rename rewrites those lists in the same PR; the reviewer checks they only rename (an omission would read as a dropped theorem). Time steps 1–2 into a quiet window: they conflict with anyone on `Operations/*` or the schedule checker (`lean-perf`).

Paths relative to `devinfra/js/debundle/lean/`.

## 1. Promote the product out of `Approaches/`

`EsmSplit/Approaches/Operations/` → `Operations/` (namespace `Operations`), `approaches/operations/` → `operations/`. Keep the `:operations` label (gaffer scripts call it); gaffer debug notes cite the old path (doc-only). In the same PR:

- `Operations/Hoisted.lean` → `Schedule.lean` (`checkHoistedMove` → `checkMoveSchedule`, `checkLinkedMoveNaming` → `checkMoveNaming`); it is the general reorder check, not a hoisting one. Targets `operations_hoisted`, `operations_axioms_test` follow.
- `Graph.lean` → `OperationLog.lean`, `Resolved.lean` → `ResolverPlacement.lean`.
- Docstrings calling the profile "ordered-plan" (`Main.lean`, `HostProfile.lean`) → "browser-page profile".

## 2. `Linked*` → `CoreJS/Schedule/`

"Linked" names the post-link schedule checker (namespace `CoreJS.LinkedBehavior`, 12 files) and, separately, graph lowering (`LinkedInput`). One PR per namespace so rebases are one `sed`.

| Old                                                                                                            | New                                                                        |
| -------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------- |
| namespace `CoreJS.LinkedBehavior`                                                                              | `CoreJS.Schedule`                                                          |
| `CoreJS/LinkedBehavior.lean` (`Equivalent`, `NormalEquivalent`, `ScheduleEquivalent`, `Guarantee`)             | `CoreJS/Schedule/Equivalence.lean`                                         |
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

Glossary line for "pivot" (a unit moved earlier across framed units) in the operations README.

## 3. Vocabulary from dead designs (after 2; one PR per term)

- **"Certificate" on checkers:** reserve _certificate_ for an untrusted input the checker verifies (README § Certificates for expensive transitions). `BindingCertificate`/`bindingCertificate` → `…Check`/`bindingSummaryOk`; same for `HeritageCertificate`, `StructuralCertificate`, `Declaration/Certificate`.
- **"Structural"** (only path left): `StructuralProof` → `ScheduleMethod`, `checkStructuralSchedule` → `checkSchedule`, drop the `structural_` prefix from refusal codes (no Ducktape or gaffer reader).
- **`World.probe`/`StateMatch.probe`** (the one concrete world the link check runs in) → `World.linkCheck`; fix the docstring that still cites the linked certificate.
- **Kernel-era constraints** in docstrings (`Split.lean`, `ModulePath.lean`, `Bundle.lean`, `Fast.lean`, `LinkedBehavior.lean`; `lowersplit` named as decider in `CoreJS/Split.lean`, `CoreJS/Move.lean`): confirm no proof test reduces these definitions in the kernel, then delete the comments. They can block `lean-perf` optimizations.
- **Not approved (#22260):** `Operations/Move.lean` still builds the first planner's `EsmSplit.{Spec, Selector, Bundle, Stmt, Plan}` internally (`Selector` collides with `../selectors/`, `EsmSplit.Stmt` with `CoreJS.Stmt`). Proposed: `Placement`, `UnitRef`, `Footprints`/`Footprint`, `Fast.lean` → `Planner.lean`, `ModulePlan`. Ask the owner.
- `lakefile.toml`: add `operations` and drop dead exes, or reduce to the `lean_lib`s editors need; it disagrees with Bazel.

## 4. Research tracks → `x/`, frontend split

`translation/` mixes the live Node frontend with the translation validator: frontend (`parser`, `scope_metadata`, `module_io`, `annotated_estree`, `syntax_inventory`, `host_inventory.mjs`) → `frontend/`; validator (`Translate*`, `TranslateMain`, `Correct`, `mutants/`) → `x/translation_validation/`. Also `effects/` + `LowerMain` → `x/effects/`, `EvalOrder` + `es_order/` → `x/es_order/`, `experiments/` → `x/experiments/`; root one-offs (`CustomMoveExample`, `SplitDeclaratorSchedule`, `ProviderInputBoundaryAudit`, `AnalysisInventory`) to `x/` or deleted with their family. Paired gaffer PR for `host_inventory/run.sh`.

Docs in the same spirit: `PROOF_DESIGN.md` (merge still-wanted parts into `docs/`), `linked_replay_blocker_census_2026_11_25.md`, `docs/publication_receipt_boundary.md` (`lowersplit`-only → `x/ordered_plan/`), dated snapshots (`integration/PUBLIC_SCOREBOARD.md`, `debundle_cases/AUTHORED_PLACEMENT_CENSUS.md`, `experiments/{README,TIMINGS}.md`): keep lessons in `docs/lessons_learned.md`, delete the rest. Split `approaches/operations/README.md` by section into `operations/docs/`.

## 5. Namespace = directory (last, only if the owner wants it)

Files under `EsmSplit/` declare `CoreJS`, `ESTree`, `Effects`, `Lower`, `Translate`, not `EsmSplit`. Drop the `EsmSplit/` prefix for those trees. Touches every file and every `lean_proof_test` list; highest churn, lowest reader value.

## Target layout

```text
lean/
  README.md AGENTS.md SPEC.md TODO.md    # about the operations CLI and its checker
  BUILD.bazel                            # :operations, shared lean_library targets
  CoreJS/                                # semantics: Syntax Value Eval Frame* Scope Fuel Number JSString Iterator Request/ HostProfile StableIntrinsic*
  CoreJS/Schedule/                       # post-link schedule equivalence
  CoreJS/Construct/                      # program construction from placements (survivors of Indexed*/Checked*)
  ESTree/  native_js/  frontend/         # typed ESTree, Lean parser, Node frontend
  Operations/                            # Lean CLI: Main OperationLog Move Schedule Rename ResolverPlacement
  operations/                            # docs, PLAN.md, plans/, JS tests, fixtures
  model/  integration/  docs/  debug/
  x/{ordered_plan,corejs_research,translation_validation,effects,es_order,experiments}/
```
