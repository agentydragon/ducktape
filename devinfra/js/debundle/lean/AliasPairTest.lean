module

import EsmSplit.CoreJS.AliasPair
import EsmSplit.CoreJS.ExactProjectedSwap

open CoreJS CoreJS.LinkedBehavior

public def main : IO Unit := do
  let p := Program.single [
    .decl .var "root" (.num 1),
    .decl .var "a" (.var "root"),
    .decl .const "b" (.var "root")]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "missing alias link")
  let [root, a, b] := unitsOf linked | throw (IO.userError "missing alias rows")
  -- The second alias now reads the first one's live, writable destination.
  let dependent : LinkedUnit := (b.id, .decl .const "b" (.var "a"), b.env)
  for reverse in [false, true] do
    let (x, y) := if reverse then (b, a) else (a, b)
    let some ⟨cert⟩ := ExactProjectedSwap.aliasPair? ready x y
      | throw (IO.userError "refused two copies of a shared source")
    let selected := ExactProjectedSwap.checkExchangeWithAppend ready [root] x y
      (fun _ => false) (fun _ => false) (fun _ => false) (fun _ => false) (fun _ => true)
    unless selected == some true do throw (IO.userError "alias-pair evidence bypassed")
    have _audit := cert.runs [root] World.probe [] 2
    let .ok (1, _) := ExactProjectedSwap.checkScheduleSteps ready [root,x,y] [root,y,x] (some [1])
      | throw (IO.userError "lost the prefixed alias exchange")
    let (left, right) := if reverse then (dependent, a) else (a, dependent)
    if (ExactProjectedSwap.aliasPair? ready left right).isSome then
      throw (IO.userError "accepted a read of the other alias destination")
    let .error why := ExactProjectedSwap.checkScheduleSteps ready [root,left,right] [root,right,left] (some [1,99])
      | throw (IO.userError "accepted dependent aliases")
    unless why.units == [left.id, right.id] do
      throw (IO.userError s!"lost the first alias refusal: {why.reason}")
