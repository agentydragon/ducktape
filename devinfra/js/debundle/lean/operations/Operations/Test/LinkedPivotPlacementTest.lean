module

import Operations.Exchange.Transfer
import Operations.Schedule
import Operations.Machine.Compose

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (body : List (Nat × Stmt)) :=
  Program.mk "main" [⟨"main", [], body, [("token", "token")]⟩]

public def main : IO Unit := do
  let init := (0, Stmt.decl .const "seed" (.num 7))
  let read := (1, Stmt.expr (.var "seed"))
  let alloc := (2, Stmt.decl .const "token" (.regexp ⟨"a", ""⟩))
  let p := program [init, read, alloc]
  let q := program [init, alloc, read]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .exchanged _ verdict none plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected an exchange")
  unless verdict.strength == .allOutcomes do throw (IO.userError "lost exact RegExp allocation")
  let reverse ← IO.ofExcept (checkProbePair q p)
  let .exchanged _ _ none (.machine _) ← IO.ofExcept (checkLinkedMove [] reverse true)
    | throw (IO.userError "lost inverse RegExp allocation")
  let .machine machine := plan | throw (IO.userError "missing the saved seed/read family")
  have _runs := machine.run
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let some [i] := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
    | throw (IO.userError "expected one exchange position")
  let .error raw := MachineExchange.checkStepsFor
      (LinkedExchange.step? pair.before.ready) work.left work.right (some [i])
    | throw (IO.userError "raw adjacent replay unexpectedly certified the allocation")
  unless raw.units == [1,2] do
    throw (IO.userError "raw replay lost the crossed read and allocation")
  let oldPrefix := SuspendExchange.checkPrefix work.pair.before.ready 0 work.left work.right (some [i])
  if oldPrefix.isOk then throw (IO.userError "the existing prefix route already covered the crossing")
  unless i == 1 do throw (IO.userError "wrong script position")
  unless (plan.checkedFor? pair).isSome do throw (IO.userError "lost the all-budget checkpoint")
  let atBound (route : Option (MachineRoute p q)) := MachineRoute.before? [] pair.before pair.after 0 route
  unless (atBound (some (.script work (some [i])))).isSome do
    throw (IO.userError "saved placement did not transfer the eight-tick checkpoint")
  if (atBound (some (.script work (some [0])))).isSome || (atBound (some (.script work (.supplied none)))).isSome then
    throw (IO.userError "accepted an unrelated or missing placement script")
  unless (atBound none).isSome do throw (IO.userError "bare pair disagreed with the saved plan")
  let compare := Compose.compareScript? work.pair.before.ready work.left
  if (compare work.right (some [i+1])).isSome || (compare work.left (some [i])).isSome then
    throw (IO.userError "accepted a stale exchange script or the wrong target")
  let [seed, (peer, .expr (.var _), reader), pivot] := work.left
    | throw (IO.userError "unexpected linked prefix")
  let changed : LinkedUnit := (peer, .expr (.var "token"), reader)
  if (Compose.compareScript? work.pair.before.ready [seed, changed, pivot]
        [seed, pivot, changed] (some [i])).isSome then
    throw (IO.userError "accepted a read of the moved allocation")
  for n in [:5] do
    for (units, ready) in [(unitsOf pair.before.linked, pair.before.ready),
        (unitsOf pair.after.linked, pair.after.ready)] do
      match Machine.runUnits n units ready with
      | .fuel => unless n < 4 do throw (IO.userError "stopped at the completion bound")
      | .ok .. => unless n == 4 do throw (IO.userError "completed below the read budget")
      | _ => throw (IO.userError "unexpected abrupt completion")
