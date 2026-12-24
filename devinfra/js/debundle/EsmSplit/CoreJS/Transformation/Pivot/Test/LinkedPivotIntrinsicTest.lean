module

import EsmSplit.CoreJS.LocalPivotShape
import EsmSplit.CoreJS.StableIntrinsicRecognition

open CoreJS CoreJS.LinkedBehavior

public def main : IO Unit := do
  let pi := StableIntrinsic.standardMathPI
  let later := {pi with id := "later"}
  let promises := [StableIntrinsic.mathMin, pi, later].map HostPromise.intrinsic
  let some ⟨choice, _, _⟩ := StableIntrinsic.selectValue? (HostPromise.intrinsics promises) pi.readExpr
    | throw (IO.userError "missing Math.PI")
  unless choice.id == pi.id && (pureShape? promises pi.readExpr).isSome do
    throw (IO.userError "pivot lost the first matching descriptor")
  let kept := (HostPromise.withoutReads [.binding "Math"] promises).1
  if (pureShape? kept pi.readExpr).isSome then
    throw (IO.userError "accepted a written binding")
