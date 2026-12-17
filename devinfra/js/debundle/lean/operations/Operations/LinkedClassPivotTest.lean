module

import Operations.ExchangeTransfer
import Operations.LinkedPivotPlacement
import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (rows : List (Nat × Stmt)) : Program :=
  ⟨"entry", [⟨"entry", [], rows, [("Box","Box")]⟩]⟩

public def main : IO Unit := do
  let seed := (0, Stmt.decl .const "seed" (.num 7))
  let read := (1, Stmt.expr (.var "seed"))
  let name := DisplayName.fixed "Box"
  let ctor := Func.mk name .classCtor false [] []
  let cls := (2, Stmt.decl .let_ "Box" (.cls name false ctor [.field true (.str "tag") (.num 1)]))
  let pair ← IO.ofExcept (checkProbePair (program [seed,read,cls]) (program [seed,cls,read]))
  let .exchanged _ result _ plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected an actual class exchange")
  let .script work steps := plan | throw (IO.userError "class already has a family")
  unless result.strength == .upToStop && steps == some [1] && (plan.checkedFor? pair).isNone do
    throw (IO.userError "unexpected class script or guarantee")
  for n in [0,2] do
    unless (MachineRoute.before? [] pair.before pair.after n (some (.script work steps))).isSome do
      throw (IO.userError "missing bounded class transfer")
  let [first, peer, (id, .decl .let_ x _, env)] := work.left | throw (IO.userError "missing class pivot")
  let effect : LinkedUnit := (id, .decl .let_ x (.cls name false ctor [.field true (.str "tag") (.var x)]), env)
  if (LinkedPivotPlacement.compare? pair.before.ready [first,peer,effect] [first,effect,peer] steps).isSome then
    throw (IO.userError "certified a static initializer reading its own TDZ")
  for n in [8,9,10] do
    for (rows,s) in [(work.left,pair.before.ready), (work.right,pair.after.ready)] do
      match Machine.runUnits n rows s with
      | .fuel => unless n < 10 do throw (IO.userError "class did not complete at ten")
      | .ok () _ => unless n == 10 do throw (IO.userError "class completed early")
      | _ => throw (IO.userError "unexpected class outcome")
