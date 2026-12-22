module

import Operations.EarlierMove
import Operations.Test.Fixtures.AlignedScalarFixture
import Operations.Scalar.Schedule

open CoreJS CoreJS.LinkedBehavior ScheduleFrontier EsmSplit.Approaches.Operations

private def program (keys : List Nat) (changed : Option Nat := none) :=
  let text := String.join (keys.map fun k => s!"const v{k} = {if changed == some k then 9 else 3};")
  AlignedScalarFixture.decode [("main.mjs", keys, text)]

/-- Use the accepted index of the actual linked pair. Return slots as well
as the original occurrence at the insertion point. -/
private def inspect (src dst : List Nat) (changed : Option Nat := none) :
    Except String (Nat × Nat × Nat) := do
  let pair ← checkProbePair (← program src) (← program dst changed)
  let ⟨h⟩ ← ScalarSchedule.check pair
  let x := ScalarSchedule.slots pair
  let some shape := EarlierMove.check? x h.ok | throw "not a single earlier move"
  have _ := shape.movedKey h.ok
  let moved := ScalarSchedule.unitAt pair shape.moved
  unless moved.id == ScheduleIndex.slot x.targetKeys shape.lo do throw "lost original occurrence"
  return (shape.lo, shape.moved, moved.id)

private def expect {α : Type} [BEq α] (got : Except String α) (want : α) : IO Unit := do
  unless (← IO.ofExcept got) == want do throw (IO.userError "unexpected interval or key")

public def main : IO Unit := do
  let keys := [91,6,330,1,45,8,101]
  expect (inspect keys [91,45,6,330,1,8,101]) (1,4,45)
  -- Displace both bounds inside the same sparse source, leaving a
  -- prefix and a suffix. An unrelated change after the interval must fail.
  expect (inspect keys [91,6,8,330,1,45,101]) (2,5,8)
  expect (inspect keys [91,6,330,1,45,101,8]) (5,6,101)
  expect (inspect [5,90,8] [5,8,90]) (1,2,8)
  expect (inspect [80,17,3,41] [41,80,17,3]) (0,3,41)
  for dst in [keys, [91,45,6,330,1,101,8], [6,91,330,1,8,45,101], [91,330,1,6,45,8,101]] do
    let .error "not a single earlier move" := inspect keys dst
      | throw (IO.userError "accepted identity, multiple moves, or a later move")
  let .error "candidate row mismatch" := inspect keys keys (some 45)
    | throw (IO.userError "shape masked a changed linked row")
  for dst in [[91,6], [91,6,330,1,45,8,8], [91,6,330,1,45,8,102]] do
    let x := ScheduleIndex.ofKeys keys dst
    if x.validate (fun _ => some ⟨[],[]⟩) then throw (IO.userError "accepted malformed occurrence table")
