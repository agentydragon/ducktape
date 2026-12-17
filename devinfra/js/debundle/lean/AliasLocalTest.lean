module

import EsmSplit.CoreJS.AliasLocal
import EsmSplit.CoreJS.ExactProjectedSwap

open CoreJS CoreJS.LinkedBehavior

public def main : IO Unit := do
  let p := Program.single [
    .decl .const "root" (.num 1),
    .decl .const "copy" (.var "root"),
    .decl .const "local" (.obj [])]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "missing alias link")
  let [root, a, b] := unitsOf linked | throw (IO.userError "missing alias rows")
  let some ⟨cert⟩ := ExactProjectedSwap.aliasLocal? ready [root] a b
    | throw (IO.userError "lost an earlier source declaration")
  have _audit := cert.runs World.probe [] 2
  if (ExactProjectedSwap.aliasLocal? ready [] a b).isSome then
    throw (IO.userError "read a lexical source before initialization")
  for reverse in [false, true] do
    let (x, y) := if reverse then (b, a) else (a, b)
    let .ok (1, _) := ExactProjectedSwap.checkScheduleSteps ready [root,x,y] [root,y,x] (some [1])
      | throw (IO.userError "refused a prefixed alias and record")
    let (left, right) := if reverse then (a, root) else (root, a)
    let .error why := ExactProjectedSwap.checkScheduleSteps ready [b,left,right] [b,right,left] (some [1,99])
      | throw (IO.userError "moved a read across its source")
    unless why.units == [left.id, right.id] do
      throw (IO.userError s!"lost the first alias refusal: {why.reason}")
