module

import Operations.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations AlignedScalarRows AlignedScalarFixture

private def resultValue {p} (link : CheckedLink p World.probe []) : IO Val := do
  let api ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some cell := api.lookup "result" | throw (IO.userError "missing result")
  let .ok () final := Machine.runProgram World.probe [] 128 p | throw (IO.userError "startup failed")
  let .ok v _ := readCell cell final | throw (IO.userError "result not initialized")
  return v

public def main : IO Unit := do
  let p ← IO.ofExcept sourceProgram
  let q ← IO.ofExcept (targetProgram false)
  let pair ← IO.ofExcept (checkProbePair p q)
  unless source pair == [0,1,2,3] && target pair == [0,2,1,3] do
    throw (IO.userError s!"wrong actual orders: {source pair}, {target pair}")
  let _ ← IO.ofExcept (AlignedScalarRows.check pair)
  unless (← resultValue pair.before) == .num 14 && (← resultValue pair.after) == .num 14 do
    throw (IO.userError "expected 14")
  let bad ← IO.ofExcept (targetProgram true)
  let other ← IO.ofExcept (checkProbePair p bad)
  unless target other == target pair && (← resultValue other.after) == .num 21 do
    throw (IO.userError "redirect did not preserve ordinals and change the result")
  let .error "candidate row mismatch" := AlignedScalarRows.check other |
    throw (IO.userError "expected the wrong live cell to fail row alignment")
