module

import Operations.Test.Fixtures.AlignedScalarFixture
import Operations.Scalar.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations AlignedScalarRows AlignedScalarFixture

private def indexOnly (u : LinkedUnit) : ScheduleFrontier.Effect :=
  (ScalarFrames.Write.check? u).map fun x => ⟨[], [x.cell.index]⟩

public def main : IO Unit := do
  let p ← IO.ofExcept sourceProgram
  let q ← IO.ofExcept (targetProgram false)
  let pair ← IO.ofExcept (checkProbePair p q)
  unless source pair == [0,1,2,3] && target pair == [0,2,1,3] do
    throw (IO.userError "unexpected occurrence orders")
  let some b := ScalarFrames.Write.check? (row pair 1) | throw (IO.userError "missing b write")
  let some c := ScalarFrames.Write.check? (row pair 2) | throw (IO.userError "missing c write")
  unless b.cell.index == c.cell.index && b.cell.region != c.cell.region do
    throw (IO.userError "expected a shared index in different regions")
  let x := ScalarSchedule.slots pair
  if x.validate (indexOnly ∘ ScalarSchedule.unitAt pair) then
    throw (IO.userError "index-only footprints missed the false conflict")
  let ⟨h⟩ ← IO.ofExcept (ScalarSchedule.check pair)
  let _ := (h.exactLayout []).allOutcomes
  let _ := h.checkpoint World.probe [] 128

  let bad ← IO.ofExcept (targetProgram true)
  let other ← IO.ofExcept (checkProbePair p bad)
  let .error "candidate row mismatch" := ScalarSchedule.check other |
    throw (IO.userError "accepted a redirected live binding")

  -- Slot 1 is occurrence 41. Reading IDs 0 and 1 as if they were the
  -- crossed slots sees two unrelated writes, hiding the early read.
  for (rhs, safe) in [("2", true), ("a", false)] do
    let init := "const a = 2;"
    let read := "export const b = " ++ rhs ++ ";"
    let tail := "const c = 3;"
    let src ← IO.ofExcept (decode [("main.mjs", [1,41,0], init ++ read ++ tail)])
    let dst ← IO.ofExcept (decode [("main.mjs", [41,1,0], read ++ init ++ tail)])
    let sparse ← IO.ofExcept (checkProbePair src dst)
    let sx := ScalarSchedule.slots sparse
    let byId := fun i => ScalarSchedule.effect (row sparse i)
    unless sx.validate byId && sx.rank 1 == 1 && (ScalarSchedule.unitAt sparse 1).id == 41 do
      throw (IO.userError "missing slot/ID distinction")
    let .ok () _ := Machine.runProgram World.probe [] 128 src | throw (IO.userError "source failed")
    if safe then
      let ⟨sh⟩ ← IO.ofExcept (ScalarSchedule.check sparse)
      let _ := (sh.exactLayout []).allOutcomes
      let _ := sh.checkpoint World.probe [] 128
      let .ok () _ := Machine.runProgram World.probe [] 128 dst | throw (IO.userError "literal swap failed")
    else
      let .error "conflicting schedule" := ScalarSchedule.check sparse |
        throw (IO.userError "missed read before initialization")
      let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 128 dst |
        throw (IO.userError "expected a lexical reference error")
      let changed ← IO.ofExcept (decode [("main.mjs", [41,1,0], read ++ init ++ "const c = 4;")])
      let both ← IO.ofExcept (checkProbePair src changed)
      let .error "candidate row mismatch" := ScalarSchedule.check both |
        throw (IO.userError "schedule conflict masked a changed statement")
