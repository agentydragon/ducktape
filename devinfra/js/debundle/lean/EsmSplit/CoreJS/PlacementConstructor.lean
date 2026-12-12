module

public import EsmSplit.CoreJS.AuthenticatedSource
public import EsmSplit.CoreJS.IndexedCheckedSplit
public import EsmSplit.CoreJS.IndexedInlinePlan

public section

/-! A proof-carrying indexed constructor for the actual decoded inline source
and a plan checked against the authored request. Its output is the same indexed program used by local export
rows; no emitted program or execution pair is supplied as evidence. -/

namespace CoreJS.PlacementConstructor

open LinkedBehavior

/-- Count authored selectors before the planner deduplicates their units. -/
@[expose]
def SelectorsOnce (body : List (Nat × Stmt)) (B : EsmSplit.Bundle) (S : EsmSplit.Spec) : Prop :=
  ∀ unit ∈ body,
    (S.modules.flatMap fun module =>
          module.2.filter fun selector => selector.claims B unit.1).length =
      1

instance (body : List (Nat × Stmt)) (B : EsmSplit.Bundle) (S : EsmSplit.Spec) :
    Decidable (SelectorsOnce body B S) := by
  unfold SelectorsOnce
  infer_instance

structure Construction (decoded : AuthenticatedSource.IndexedSource) (B : EsmSplit.Bundle)
    (S : EsmSplit.Spec) (candidate : EsmSplit.Plan) where
  checked : IndexedInlinePlan.Checked decoded B S candidate
  publicEntry : S.privateEntryBody = false
  sequential : S.sequential = true
  selectorsOnce : SelectorsOnce decoded.source.body B S
  schedule : checked.schedule.plan.evalOrder = S.order ++ [S.entry]
  assignment : List UnitPlacement
  assignmentEq :
    assignment = IndexedCheckedSplit.assignments decoded.source.body checked.schedule.plan
  program : Program
  constructed : program = splitProgramIndexed decoded.source.body B checked.schedule.plan
  placement : Places assignment decoded.program program
  authored : ∀ id owner, (id, owner) ∈ assignment → S.claimants B id = [owner]
  sameExports : SameExports decoded.program program
  allOutcomes : ∀ w display fuel, runProgram w display fuel decoded.program = runProgram w display fuel program

/-- Construct from a supplied plan. The authored request still fixes owners and
the full evaluation order; the plan supplies the imports and glue exports. -/
def constructWithPlan (decoded : AuthenticatedSource.IndexedSource) (B : EsmSplit.Bundle)
    (S : EsmSplit.Spec) (candidate : EsmSplit.Plan) :
    Except String (Construction decoded B S candidate) := do
  let .isTrue publicEntry :=
    (inferInstance :
      Decidable (S.privateEntryBody = false)) | throw "checked split requires no private entry body"
  let .isTrue sequential :=
    (inferInstance :
      Decidable (S.sequential = true)) | throw "checked split requires a sequential request"
  let .isTrue selectorsOnce :=
    (inferInstance :
      Decidable
        (SelectorsOnce decoded.source.body B
          S)) | throw "each executable row must be selected exactly once"
  let checked ← IndexedInlinePlan.checkWithPlan decoded B S candidate
  let P := checked.schedule.plan
  let .isTrue schedule :=
    (inferInstance :
      Decidable
        (P.evalOrder =
          S.order ++ [S.entry])) | throw "constructed modules do not follow the requested order"
  let labels := IndexedCheckedSplit.assignments decoded.source.body P
  let .isTrue coverage :=
    (inferInstance :
      Decidable
        ((labels.map Prod.fst).Perm
          (decoded.source.body.map
            Prod.fst))) | throw "plan does not cover original executable units once"
  have unique := (IndexedInputChecks.checked_footprints checked.footprints).1.uniqueIds
  have placed :=
    IndexedCheckedSplit.places rfl decoded.singleton checked.source.safePath
      checked.schedule.safePaths unique coverage
  have ownerProof : ∀ id owner, (id, owner) ∈ labels → S.claimants B id = [owner] := by
    intro id owner member
    apply IndexedInlinePlan.placementOwner checked
    rw [SparseProjectedOrder.split_indexed_fileUnitPlacements checked.schedule.safePaths]
    exact member
  return ⟨checked, publicEntry, sequential, selectorsOnce, schedule, labels, rfl,
      splitProgramIndexed decoded.source.body B P, rfl, placed, ownerProof,
      IndexedInlinePlan.sameExports checked, IndexedInlinePlan.allOutcomes checked⟩

end CoreJS.PlacementConstructor
