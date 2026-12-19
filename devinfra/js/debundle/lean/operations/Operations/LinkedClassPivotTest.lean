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
  let .exchanged _ result (some firstFailure) plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected an actual class exchange")
  let .machine machine := plan | throw (IO.userError "missing all-budget pivot proof")
  have _all := machine.run
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  let .seed _ := result | throw (IO.userError "class fell back to the legacy checker")
  let .ok prior := checkLinkedSchedules [] pair.before pair.after {}
    | throw (IO.userError "class pivot was not an accepted linked schedule")
  let .error exact := StableRead.check [] pair.before.ready work.rows.before.units work.rows.after.units steps
    | throw (IO.userError "class fixture no longer needs the linked fallback")
  unless prior.strength == result.strength && exact.reason == firstFailure.get.reason do
    throw (IO.userError "class pivot lost its original strength or exact refusal")
  let early := (1,Stmt.expr (.var "Box"))
  let changed ← IO.ofExcept (checkProbePair (program [seed,early,cls]) (program [seed,cls,early]))
  if (checkLinkedMove [] changed true).isOk then throw (IO.userError "accepted a read of the uninitialized class")
  -- An otherwise valid class with an extra static field is outside this saved family.
  let longer := (2,Stmt.decl .let_ "Box" (.cls name false ctor
    [.field true (.str "tag") (.num 1), .field true (.str "extra") (.num 2)]))
  let outside ← IO.ofExcept (checkProbePair (program [seed,read,longer]) (program [seed,longer,read]))
  let w := MachineFamily.prepare outside (OrderedMachine.scheduleRows outside)
  if (SeedReadPivot.check? w steps (Thunk.mk fun _ => IncomingRegions.prepare? outside.before.ready)).isSome then
    throw (IO.userError "accepted a class outside the singleton-field family")
  for route in [none, some (.script work (some [0]))] do
    if (MachineRoute.before? [] pair.before pair.after 0 route).isSome then
      throw (IO.userError "accepted a missing or stale class script")
  unless result.strength == .upToStop && steps == some [1] && (plan.checkedFor? pair).isSome do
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
