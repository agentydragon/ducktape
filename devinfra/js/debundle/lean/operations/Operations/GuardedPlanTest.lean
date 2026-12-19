module

import Operations.GuardedPlan
import Operations.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations AlignedScalarFixture ScalarSchedule

/-- The test producer discharges the required diamonds using literal writes.
The plan itself only certifies the order against the supplied effects. -/
private def cuts {p q} {pair : CheckedProbePair p q}
    (h : GuardedPlan.Witness pair (effect ∘ unitAt pair)) {w : World} (s : State w)
    (run : List LinkedUnit → M w Unit)
    (swap : ∀ {u v} (x : ScalarFrames.Write u) (y : ScalarFrames.Write v), x.cell ≠ y.cell →
      ∀ t : State w, run [u,v] t = run [v,u] t) :
    ProjectedSchedule.Cuts h.plan (unitAt pair) run s := by
  apply ArithmeticCuts.cuts h.ok _ _ _ (fun _ _ => True) trivial (by intros; trivial)
  intro i _ j _ _ _ ind _ t _ _ _ _
  obtain ⟨x,y,ne⟩ := separate (u := unitAt pair i) (v := unitAt pair j) ind
  exact swap x y ne t

public def main : IO Unit := do
  let src := "const a = 2;"
  let area := "export const b = 3;"
  let tail := "export const c = 7;"
  let p ← IO.ofExcept (decode [("main.mjs", [1,41,0], src ++ area ++ tail)])
  let q ← IO.ofExcept (decode [("main.mjs", [41,0,1], area ++ tail ++ src)])
  let pair ← IO.ofExcept (checkProbePair p q)
  let prep ← IO.ofExcept (ScalarSchedule.prepare pair)
  unless prep.index.target == [1,2,0] && (unitAt pair 1).id == 41 do
    throw (IO.userError "expected two crossings at sparse occurrence IDs")
  let ⟨h⟩ ← IO.ofExcept (GuardedPlan.scan prep (effect ∘ unitAt pair))
  let _ := (h.exactLayout [] fun _ _ _ n =>
    ⟨cuts h _ _ (fun x y ne => x.evaluator y ne n)⟩).allOutcomes
  have _ := h.checkpoint World.probe [] 128
    (cuts h _ _ (fun x y ne => x.machine y ne 128))
  let .error "conflicting schedule" := GuardedPlan.scan prep (fun _ => none)
    | throw (IO.userError "accepted a barrier crossing")
  let before ← IO.ofExcept sourceProgram
  let redirected ← IO.ofExcept (targetProgram true)
  let bad ← IO.ofExcept (checkProbePair before redirected)
  let .error "candidate row mismatch" := GuardedPlan.check bad (fun _ => none)
    | throw (IO.userError "conflict masked redirected binding")
