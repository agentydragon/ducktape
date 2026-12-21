module

import Operations.Exchange.Transfer
import Operations.Machine.Compose
import Operations.PivotObservation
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
  let .exchanged _ result none plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected an actual class exchange")
  let .machine machine := plan | throw (IO.userError "missing all-budget pivot proof")
  checkPivotExport machine "Box" 10
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  let early := (1,Stmt.expr (.var "Box"))
  let changed ← IO.ofExcept (checkProbePair (program [seed,early,cls]) (program [seed,cls,early]))
  if (checkLinkedMove [] changed true).isOk then throw (IO.userError "accepted a read of the uninitialized class")
  -- The composition has no restriction on the number of fields.
  let longer := (2,Stmt.decl .let_ "Box" (.cls name false ctor
    [.field true (.str "tag") (.num 1), .field true (.str "extra") (.num 2)]))
  let outside ← IO.ofExcept (checkProbePair (program [seed,read,longer]) (program [seed,longer,read]))
  let .exchanged _ _ none (.machine _) ← IO.ofExcept (checkLinkedMove [] outside true)
    | throw (IO.userError "missing two-field class proof")
  unless (MachineRoute.before? [] pair.before pair.after 0 none).isSome do
    throw (IO.userError "bare class pair lost its proof")
  for route in [some (.script work (.supplied none)), some (.script work (some [0]))] do
    if (MachineRoute.before? [] pair.before pair.after 0 route).isSome then
      throw (IO.userError "accepted a missing or stale class script")
  unless result.strength == .allOutcomes && steps == some [1] && (plan.checkedFor? pair).isSome do
    throw (IO.userError "unexpected class script or guarantee")
  for n in [0,2] do
    unless (MachineRoute.before? [] pair.before pair.after n (some (.script work steps))).isSome do
      throw (IO.userError "missing bounded class transfer")
  let [first, peer, (id, .decl .let_ x _, env)] := work.left | throw (IO.userError "missing class pivot")
  let effect : LinkedUnit := (id, .decl .let_ x (.cls name false ctor [.field true (.str "tag") (.var x)]), env)
  if (Compose.compareScript? pair.before.ready [first,peer,effect] [first,effect,peer] steps).isSome then
    throw (IO.userError "certified a static initializer reading its own TDZ")
  for n in [8,9,10] do
    for (rows,s) in [(work.left,pair.before.ready), (work.right,pair.after.ready)] do
      match Machine.runUnits n rows s with
      | .fuel => unless n < 10 do throw (IO.userError "class did not complete at ten")
      | .ok () _ => unless n == 10 do throw (IO.userError "class completed early")
      | _ => throw (IO.userError "unexpected class outcome")
