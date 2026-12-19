module

import Operations.ExchangeTransfer
import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (body : List (Nat × Stmt)) :=
  Program.mk "entry" [⟨"entry", [], body, [("box", "box")]⟩]

private def checkBox (p : Program) (world : World) (display : Display) : IO Unit := do
  let some names := exports world p | throw (IO.userError "missing exports")
  let some c := names.lookup "box" | throw (IO.userError "missing box export")
  let .fuel := Machine.runProgram world display 8 p | throw (IO.userError "box completed at eight ticks")
  let .ok () t := Machine.runProgram world display 12 p | throw (IO.userError "box failed at twelve ticks")
  let .ok (.obj a) _ := readCell c t | throw (IO.userError "box export was not initialized")
  let some o := t.objAt a | throw (IO.userError "exported box is absent from the heap")
  unless o.props.lookup (.str "tag") == some (.data (.num 1) true true true) do
    throw (IO.userError "exported box lost its tag")

public def main : IO Unit := do
  let init := (0, Stmt.decl .const "seed" (.num 7))
  let read := (1, Stmt.expr (.var "seed"))
  let obj := (2, Stmt.decl .const "box" (.obj [.init (.str "tag") (.num 1)]))
  let p := program [init, read, obj]
  let q := program [init, obj, read]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .exchanged _ verdict (some firstFailure) plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected an exchange")
  unless verdict.strength == .upToStop && (plan.checkedFor? pair).isSome do
    throw (IO.userError "changed the allocation placement guarantee")
  let .machine machine := plan | throw (IO.userError "missing all-budget pivot proof")
  have _all := machine.run
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  unless steps == some [1] do throw (IO.userError "expected the singleton record script")
  let .seed _ := verdict | throw (IO.userError "singleton record fell back to the legacy checker")
  let .ok baseline := checkLinkedSchedules [] pair.before pair.after {}
    | throw (IO.userError "singleton record was refused by the linked checker")
  let .error exact := StableRead.check [] pair.before.ready work.rows.before.units work.rows.after.units steps
    | throw (IO.userError "singleton record no longer needs weak placement")
  unless exact.reason == firstFailure.get.reason && baseline.strength == verdict.strength do
    throw (IO.userError "changed the singleton record verdict or its first refusal")
  let stale := some [0]
  if (MachineRoute.before? [] pair.before pair.after 0 (some (.script work stale))).isSome ||
      (MachineRoute.before? [] pair.before pair.after 0 none).isSome then
    throw (IO.userError "accepted an absent or stale singleton record script")
  let early := (1,Stmt.expr (.var "box"))
  let bad ← IO.ofExcept (checkProbePair (program [init,early,obj]) (program [init,obj,early]))
  if (checkLinkedMove [] bad true).isOk then throw (IO.userError "accepted a read of the uninitialized box")
  -- Two literal fields are outside this checked family even though both are numeric.
  let longer := (2,Stmt.decl .const "box" (.obj [.init (.str "tag") (.num 1), .init (.str "extra") (.num 2)]))
  let other ← IO.ofExcept (checkProbePair (program [init,read,longer]) (program [init,longer,read]))
  let w := MachineFamily.prepare other (OrderedMachine.scheduleRows other)
  if (SeedReadPivot.check? w steps (Thunk.mk fun _ => IncomingRegions.prepare? other.before.ready)).isSome then
    throw (IO.userError "saved singleton evidence accepted an unrelated record shape")
  checkBox p World.probe []
  checkBox q World.probe []
