import EsmSplit.CoreJS.AuthenticatedSource
import EsmSplit.CoreJS.IndexedInputChecks
import EsmSplit.CoreJS.IndexedReorder
import EsmSplit.CoreJS.IndexedSourceSchedule
import EsmSplit.Recipe

/-! A checked inline-export source family for the actual indexed decoder and
supplied plan. Helpers extract declarations. The entry retains the remaining
modeled statements with their original IDs, order and lexical bindings. -/

namespace CoreJS.IndexedInlinePlan

open AuthenticatedSource (IndexedSource)

def topLevelDeclaration : Stmt → Bool
  | .decl _ _ _ => true
  | _ => false

structure InlineSource (decoded : IndexedSource) : Type where
  programEntry : decoded.program.entry = decoded.source.name
  imports : decoded.source.imports = []
  noLocalExports : decoded.localExports = []
  safePath : EsmSplit.safeModulePath decoded.source.name = true
  ordered : decoded.source.body.Pairwise (fun a b => a.1 ≤ b.1)
  unhoisted : ∀ row ∈ decoded.source.body, row.2.unhoisted = true

/-- The export proof requires that linking does not run a function hoist. -/
def checkSource (decoded : IndexedSource) : Except String (InlineSource decoded) := do
  let .isTrue programEntry :=
    (inferInstance :
      Decidable
        (decoded.program.entry =
          decoded.source.name)) | throw "decoded program entry differs from its source module"
  let .isTrue imports :=
    (inferInstance :
      Decidable (decoded.source.imports = [])) | throw "inline indexed source imports modules"
  let .isTrue noLocalExports :=
    (inferInstance :
      Decidable
        (decoded.localExports =
          [])) | throw "inline indexed source contains standalone local-export rows"
  let .isTrue safePath :=
    (inferInstance :
      Decidable
        (EsmSplit.safeModulePath decoded.source.name =
          true)) | throw "inline indexed source has an unsupported module path"
  let .isTrue ordered :=
    (inferInstance :
      Decidable
        (decoded.source.body.Pairwise
          (fun a b =>
            a.1 ≤ b.1))) | throw "decoded inline source rows are not in original ordinal order"
  let .isTrue unhoisted :=
    (inferInstance : Decidable (∀ row ∈ decoded.source.body,
      row.2.unhoisted = true)) | throw "ordered plan requires rows without link-time hoists"
  return ⟨programEntry, imports, noLocalExports, safePath, ordered, unhoisted⟩

structure Checked (decoded : IndexedSource) (B : EsmSplit.Bundle) (S : EsmSplit.Spec)
    (candidate : EsmSplit.Plan) where
  source : InlineSource decoded
  schedule : IndexedSourceSchedule.Evidence decoded B S candidate
  scheduleSource : schedule.sequence.source = decoded.source
  entry : EsmSplit.Module
  planEntry : schedule.plan.find schedule.plan.entry = some entry
  /-- Full source order and entry-last evaluation put these rows in a retained suffix. -/
  retained : ∀ row ∈ decoded.source.body, topLevelDeclaration row.2 = false → row.1 ∈ entry.stmts
  noGlue : entry.exports = []
  owned : IndexedReorder.InlineExportsOwned decoded.source B entry
  table :
    (moduleOfIndexed decoded.source.body B schedule.plan entry).exports = decoded.source.exports
  footprints : IndexedInputChecks.FootprintChecks decoded.source.body B
  definitions : IndexedInputChecks.DefinitionChecks decoded.source.body B

/-- Check the decoded inline exports against the supplied plan. The
source schedule supplies complete raw ordinals, the executable projection,
and the order-kept check consumed by the common indexed constructor. -/
def checkWithPlan (decoded : IndexedSource) (B : EsmSplit.Bundle) (S : EsmSplit.Spec)
    (candidate : EsmSplit.Plan) : Except String (Checked decoded B S candidate) := do
  let source ← checkSource decoded
  let schedule ← IndexedSourceSchedule.checkWithPlan decoded B S candidate
  have scheduleSource : schedule.sequence.source = decoded.source := schedule.sequence.sourceEq
  let .isTrue footprints :=
    (inferInstance :
      Decidable
        (IndexedInputChecks.FootprintChecks decoded.source.body
          B)) | throw "decoded inline rows differ from their planner footprints"
  let .isTrue definitions :=
    (inferInstance :
      Decidable
        (IndexedInputChecks.DefinitionChecks decoded.source.body
          B)) | throw "planner definitions lack executable source rows"
  match planEntry : schedule.plan.find schedule.plan.entry with
  | none =>
    throw "authored inline plan has no entry module"
  | some entry =>
    let .isTrue retained :=
      (inferInstance : Decidable (∀ row ∈ decoded.source.body,
        topLevelDeclaration row.2 = false → row.1 ∈ entry.stmts)) |
        throw "only declarations can be extracted into helpers"
    let .isTrue noGlue :=
      (inferInstance :
        Decidable (entry.exports = [])) | throw "inline plan entry needs generated glue exports"
    let .isTrue owned :=
      (inferInstance :
        Decidable
          (IndexedReorder.InlineExportsOwned decoded.source B
            entry)) | throw "inline public binding is not owned by its original entry unit"
    let .isTrue table :=
      (inferInstance :
        Decidable
          ((moduleOfIndexed decoded.source.body B schedule.plan entry).exports =
            decoded.source.exports)) | throw "planned inline exports differ from the original public table"
    return ⟨source, schedule, scheduleSource, entry, planEntry, retained, noGlue, owned, table,
        footprints, definitions⟩

/-- Check a handwritten recipe after deterministically realizing its plan.
The supplied-plan entry point remains available for callers that already have
a plan from another generator. -/
def checkWithRecipe (decoded : IndexedSource) (B : EsmSplit.Bundle)
    (recipe : EsmSplit.Recipe) :
    Except String (Checked decoded B recipe.toSpec (recipe.realize B)) :=
  checkWithPlan decoded B recipe.toSpec (recipe.realize B)

private theorem sourceFind {decoded B S candidate} (checked : Checked decoded B S candidate) :
    decoded.program.find decoded.program.entry = some decoded.source := by
  simp [Program.find, decoded.singleton, checked.source.programEntry]

private theorem orderedPlan {decoded B S candidate} (checked : Checked decoded B S candidate) :
    SparseProjectedOrder.OrderKept decoded.source.body checked.schedule.plan := by
  have kept := checked.schedule.executableOrder
  rw [checked.scheduleSource] at kept
  exact kept

/-- For every modeled world and fuel, order-kept indexed construction has the
same outcomes, including throws, unknown results and fuel exhaustion. -/
theorem allOutcomes {decoded B S candidate} (checked : Checked decoded B S candidate) :
    ∀ w fuel,
      runProgram w fuel decoded.program =
        runProgram w fuel (splitProgramIndexed decoded.source.body B checked.schedule.plan) := by
  have footprints := IndexedInputChecks.checked_footprints checked.footprints
  have complete := IndexedInputChecks.checked_definitions checked.definitions
  exact
    IndexedUnitsAgree.indexed_run_same_of_order_kept checked.schedule.valid footprints.1
      footprints.2 complete rfl checked.source.imports (sourceFind checked) decoded.singleton
      checked.source.ordered (orderedPlan checked)

/-- Inline public names resolve to the same allocated live cells in every
world. Ownership stays attached to the original decoded source ordinals. -/
theorem sameExports {decoded B S candidate} (checked : Checked decoded B S candidate) :
    LinkedBehavior.SameExports decoded.program
      (splitProgramIndexed decoded.source.body B checked.schedule.plan) := by
  have footprints := IndexedInputChecks.checked_footprints checked.footprints
  have complete := IndexedInputChecks.checked_definitions checked.definitions
  have kept := orderedPlan checked
  have covered :
    (SparseProjectedOrder.executableIds decoded.source.body checked.schedule.plan).Perm
      (decoded.source.body.map Prod.fst) := by
    rw [kept.2]
  exact
    IndexedReorder.same_inline_exports_of_unhoisted checked.schedule.valid decoded.singleton
      checked.source.imports (sourceFind checked) footprints.1 complete checked.source.ordered
      checked.source.unhoisted covered checked.planEntry checked.owned checked.table

/-- Every executable output placement retains the unique owner from the
authored plan at its original raw ordinal. -/
theorem placementOwner {decoded B S candidate} (checked : Checked decoded B S candidate)
    {ordinal : Nat} {owner : String}
    (member :
      (ordinal, owner) ∈
        (splitProgramIndexed decoded.source.body B checked.schedule.plan).fileUnitPlacements) :
    S.claimants B ordinal = [owner] := by
  apply IndexedSourceSchedule.constructedPlacementOwner checked.schedule
  simpa [checked.scheduleSource] using member

end CoreJS.IndexedInlinePlan
