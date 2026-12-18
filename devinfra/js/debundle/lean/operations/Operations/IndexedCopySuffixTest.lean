module

import Operations.IndexedCopySuffix

open CoreJS ScheduleFrontier EsmSplit.Approaches.Operations IndexedCopySuffix

-- Slot 0 and slot 1 stand for keys 71 and 3. A mistaken key-as-slot lookup
-- reaches the opaque fallback. The target cells have equal indices.
private def rows (alias : Bool) : Nat → LinkedUnit
  | 71 => GuardedSeed.unit 71 {vars := [("x", ⟨2,0⟩), ("s", ⟨1,0⟩)], this := .undef} "x" "s"
  | 3 => GuardedSeed.unit 3 {vars := [("y", ⟨if alias then 2 else 3,0⟩), ("a", ⟨1,0⟩)], this := .undef} "y" "a"
  | n => (n, .expr .undef, {vars := [], this := .undef})

public def main : IO Unit := do
  let flipped := ScheduleIndex.ofKeys [71,3] [3,71]
  let ordered := ScheduleIndex.ofKeys [71,3] [71,3]
  unless flipped.validate (effects flipped (rows false)) do
    throw (IO.userError "different cells at index zero should cross")
  if flipped.validate (effects flipped (rows true)) then
    throw (IO.userError "inverted writes to the same resolved address")
  unless ordered.validate (effects ordered (rows true)) do
    throw (IO.userError "ordered shared writes are not inversions")

  let cut : State World.probe := {initialState World.probe 4 [] with
    cells := #[#[], #[⟨some (.bool true), false⟩], #[⟨some .undef,true⟩], #[⟨some .undef,true⟩]]}
  for run in [runUnits, Machine.runUnits] do
    for seq in [flipped.sourceKeys, flipped.targetKeys] do
      let .ok () t := run 8 (seq.toList.map (rows false)) cut | throw (IO.userError "copy suffix failed")
      unless [2,3].all (fun k => (t.cellAt ⟨k,0⟩).bind Binding.value == some (.bool true)) do
        throw (IO.userError "destination did not receive shared seed")
