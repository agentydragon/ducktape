module

import Operations.CommonValidator
import Operations.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations AlignedScalarFixture ScalarSchedule
open ScheduleFrontier

/-- The test producer discharges the required diamonds using literal writes.
The plan itself only certifies the order against the supplied effects. -/
private def cuts {p q} {pair : CheckedProbePair p q}
    {f : Nat → Effect} (h : GuardedPlan.Witness pair f) (eq : f = effect ∘ unitAt pair)
    {w : World} (s : State w)
    (run : List LinkedUnit → M w Unit)
    (swap : ∀ {u v} (x : ScalarFrames.Write u) (y : ScalarFrames.Write v), x.cell ≠ y.cell →
      ∀ t : State w, run [u,v] t = run [v,u] t) :
    ProjectedSchedule.Cuts h.plan (unitAt pair) run s := by
  apply ArithmeticCuts.cuts h.ok _ _ _ (fun _ _ => True) trivial (by intros; trivial)
  intro i _ j _ _ _ ind _ t _ _ _ _
  rw [eq] at ind
  obtain ⟨x,y,ne⟩ := separate (u := unitAt pair i) (v := unitAt pair j) ind
  exact swap x y ne t

private def summary {pair : CheckedProbePair p q} (prep : PreparedSlots pair) :
    CommonValidator.Summary pair :=
  let f := effect ∘ (prep.rows.lookup ∘ ScheduleIndex.slot prep.index.sourceKeys)
  have eq : f = effect ∘ unitAt pair := by
    dsimp only [f]
    rw [prep.rows.agrees, prep.exactIndex]
    rfl
  ⟨f, fun h => .ok ⟨⟨fun _ _ n => ⟨cuts h eq _ _ (fun x y ne => x.evaluator y ne n)⟩,
    fun _ _ n => ⟨cuts h eq _ _ (fun x y ne => x.machine y ne n)⟩⟩⟩⟩

public def main : IO Unit := do
  let src := "const a = 2;"
  let area := "export const b = 3;"
  let tail := "export const c = 7;"
  let p ← IO.ofExcept (decode [("main.mjs", [1,41,0], src ++ area ++ tail)])
  let q ← IO.ofExcept (decode [("main.mjs", [41,0,1], area ++ tail ++ src)])
  let pair ← IO.ofExcept (checkProbePair p q)
  let cert ← IO.ofExcept (CommonValidator.checkView pair fun prep => do
    unless prep.index.target == [1,2,0] && (prep.rows.lookup (ScheduleIndex.slot prep.index.sourceKeys 1)).id == 41 do
      throw "expected two crossings at sparse occurrence IDs"
    return .guarded (summary prep))
  let _ := (cert.exactLayout []).allOutcomes
  have _ := cert.checkpoint World.probe [] 128
  let .error "conflicting schedule" := GuardedPlan.check pair (fun _ => none)
    | throw (IO.userError "accepted a barrier crossing")
  let before ← IO.ofExcept sourceProgram
  let redirected ← IO.ofExcept (targetProgram true)
  let bad ← IO.ofExcept (checkProbePair before redirected)
  let .error "candidate row mismatch" := GuardedPlan.check bad (fun _ => none)
    | throw (IO.userError "conflict masked redirected binding")
