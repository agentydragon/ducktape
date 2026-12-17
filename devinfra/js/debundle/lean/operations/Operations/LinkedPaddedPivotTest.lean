module

import Operations.ExchangeTransfer
import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (rows : List (Nat × Stmt)) : Program :=
  ⟨"entry", [⟨"entry", [], rows, [("token", "token")]⟩]⟩

private def check (mixed : Bool) : IO Unit := do
  let seed := (0, Stmt.decl .const "seed" (.num 7))
  let read := (1, Stmt.expr (.var "seed"))
  let padded := (2, Stmt.expr (.seq (.num 0) (.var "seed")))
  let pivot := (3, Stmt.decl .const "token" (.regexp ⟨"a", ""⟩))
  let reads := if mixed then [read,padded] else [padded]
  let p := program (seed :: reads ++ [pivot])
  let q := program (seed :: pivot :: reads)
  let pair ← IO.ofExcept (checkProbePair p q)
  let .exchanged _ result _ plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "missing actual exchange")
  let .script work steps := plan | throw (IO.userError "padded read already has a family")
  unless result.strength == .upToStop && (plan.checkedFor? pair).isNone &&
      steps == some (if mixed then [2,1] else [1]) do
    throw (IO.userError "unexpected padded read script")
  for n in [0,4] do
    unless (MachineRoute.before? [] pair.before pair.after n (some (.script work steps))).isSome do
      throw (IO.userError "missing padded caller transfer")
  if (MachineRoute.before? [] pair.before pair.after 0 none).isSome then
    throw (IO.userError "bounded route accepted a padded read without a saved script")
  for n in [3,4,6,7] do
    for (rows,ready) in [(work.left,pair.before.ready), (work.right,pair.after.ready)] do
      match Machine.runUnits n rows ready with
      | .fuel => unless n < 7 do throw (IO.userError "padded read exhausted at seven")
      | .ok () _ => unless n == 7 do throw (IO.userError "padded read finished early")
      | _ => throw (IO.userError "unexpected completion")

public def main : IO Unit := do
  check false
  check true
