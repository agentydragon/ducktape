module

import Operations.ArithmeticCuts
import Operations.ArithmeticAudit
import Operations.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations ScheduleFrontier

-- At a jointly enabled cut of two slots neither has executed. Hence the
-- local diamond needs only the actual state supplied by the prefix.
private def atTwo {x : ScheduleIndex} {f : Nat → Effect} (ok : x.validate f = true)
    (src : x.source = [0,1]) (row : Nat → LinkedUnit) (run : List LinkedUnit → M w Unit)
    (s : State w) (diamond : run [row 0,row 1] s = run [row 1,row 0] s) :
    ProjectedSchedule.Cuts (ArithmeticCuts.plan ok) row run s :=
  ArithmeticCuts.cuts ok row run s (fun E t => (∀ i ∈ x.source, ¬E i) → t = s)
    (fun _ => rfl)
    (fun i hi _ _ _ _ _ _ _ noneDone => False.elim (noneDone i hi (.inr rfl))) (by
      intro i hi j hj lt _ _ E t _ ei ej reached
      have bounds : i = 0 ∧ j = 1 := by
        simp [src] at hi hj
        omega
      obtain ⟨rfl,rfl⟩ := bounds
      have eq := reached (by
        intro k hk
        rcases (by simpa [src] using hk : k = 0 ∨ k = 1) with rfl | rfl
        · exact ei.1
        · exact ej.1)
      exact eq ▸ diamond)

public def main (args : List String) : IO Unit := do
  let [path] := args | throw (IO.userError "expected arithmetic fixture")
  let text ← IO.FS.readFile path
  let p ← IO.ofExcept (AlignedScalarFixture.decode [("main.mjs", List.range 7, text)])
  let pair ← IO.ofExcept (checkProbePair p p)
  let row := AlignedScalarRows.indexedRow (AlignedScalarRows.rowIndex (AlignedScalarRows.sourceRows pair))
  let pre := [row 0, row 1, row 3, row 4]
  let .ok () reached := runUnits 4 pre pair.before.ready | throw (IO.userError "prefix did not complete")
  let .ok () machine := Machine.runUnits 12 pre pair.before.ready | throw (IO.userError "machine prefix failed")
  unless (StateMatch.probe reached machine).isSome do throw (IO.userError "prefix state mismatch")
  let x := ScheduleIndex.ofKeys [2,5] [5,2]
  let dense := row ∘ ScheduleIndex.slot x.sourceKeys
  let f := ArithmeticScan.effects dense x.sourceKeys.size
  if ok : x.validate f = true then
    let .isTrue source := decEq x.source [0,1] | throw (IO.userError "wrong source slots")
    let .isTrue target := decEq x.target [1,0] | throw (IO.userError "wrong target slots")
    let us := [dense 0, dense 1]
    let vs := [dense 1, dense 0]
    let some ⟨c⟩ := ArithmeticPlacement.check? reached us vs | throw (IO.userError "no reached diamond")
    let s := linkState World.probe [] reached
    for n in [3,4,11,12] do
      let ev := ProjectedSchedule.eval n (atTwo ok source dense (runUnits n) s (c.runs World.probe [] n))
      let mach := ProjectedSchedule.machine n (atTwo ok source dense (Machine.runUnits n) s (c.machine World.probe [] n))
      have _ : runUnits n us s = runUnits n vs s := by
        simpa [ArithmeticCuts.plan, source, target, dense, us, vs] using ev
      have _ : Machine.runUnits n us s = Machine.runUnits n vs s := by
        simpa [ArithmeticCuts.plan, source, target, dense, us, vs] using mach
      for rows in [us,vs] do
        match runUnits n rows s, Machine.runUnits n rows s with
        | .fuel, .fuel => unless n == 3 do throw (IO.userError "unexpected evaluator exhaustion")
        | .ok () _, .fuel => unless n == 4 || n == 11 do throw (IO.userError "unexpected machine exhaustion")
        | .ok () _, .ok () _ => unless n == 12 do throw (IO.userError "wrong machine boundary")
        | _, _ => throw (IO.userError "abrupt arithmetic cut")
  else throw (IO.userError "independent footprints rejected")
