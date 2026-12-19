module

import EsmSplit.CoreJS.LinkedPivotCheck
import EsmSplit.CoreJS.StableIntrinsicRecognition

open CoreJS CoreJS.LinkedBehavior

public def main : IO Unit := do
  let pi := StableIntrinsic.standardMathPI
  let half := Expr.binary .div pi.readExpr (.num 2)
  let later := {pi with id := "later"}
  let promises := [StableIntrinsic.mathMin, pi, later].map HostPromise.intrinsic
  let some ⟨choice, _, _⟩ := StableIntrinsic.selectValue? (HostPromise.intrinsics promises) half
    | throw (IO.userError "missing Math.PI / 2")
  unless choice.id == pi.id && (pureInitializer? promises half).isSome do
    throw (IO.userError "pivot lost the first matching descriptor")
  let kept := (HostPromise.withoutReads [.binding "Math"] promises).1
  if (pureInitializer? kept half).isSome ||
      (pureInitializer? promises (.binary .div pi.readExpr (.var "denominator"))).isSome then
    throw (IO.userError "accepted a written binding or dynamic denominator")
