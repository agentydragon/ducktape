module

import Operations.ExchangeTransfer
import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def prog (rows : List (Nat × Stmt)) : Program :=
  ⟨"main",[⟨"main",[],rows,[("token","token")]⟩]⟩

public def main : IO Unit := do
  let a := (0,Stmt.decl .const "seed" (.num 7))
  let b := (1,Stmt.expr (.var "seed"))
  let c := (2,Stmt.expr (.seq (.num 0) (.var "seed")))
  let d := (3,Stmt.expr (.var "seed"))
  let r := (4,Stmt.decl .const "token" (.regexp ⟨"a",""⟩))
  let p := prog [a,b,c,d,r]
  let q := prog [a,r,b,c,d]
  let pair ← IO.ofExcept (checkProbePair p q)
  -- Keep the legacy result as a differential control on these same real links.
  let .ok old := checkLinkedSchedules [] pair.before pair.after {}
    | throw (IO.userError "fixture was not an accepted linked-pivot exchange")
  unless old.strength == .upToStop do throw (IO.userError "baseline published a different strength")
  let .exchanged _ verdict (some first) plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "missing first exact refusal")
  let .seed _ := verdict | throw (IO.userError "mixed crossing still used the legacy decision")
  let .machine machine := plan | throw (IO.userError "missing all-budget pivot proof")
  have _all := machine.run
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  let .error raw := StableRead.check [] pair.before.ready work.rows.before.units work.rows.after.units steps
    | throw (IO.userError "fixture no longer needs weak placement")
  unless raw.reason == first.get.reason && steps == some [3,2,1] && verdict.strength == .upToStop &&
      (plan.checkedFor? pair).isSome do throw (IO.userError "changed refusal, strength, or startup route")
  let index := Thunk.mk fun _ => IncomingRegions.prepare? work.pair.before.ready
  let missing := {work with initial := none}
  if (SeedReadPivot.check? missing steps index).isSome then
    throw (IO.userError "missing store equality admitted the mixed schedule")
  let saved := SeedReadPivot.check? work
  let some ⟨hit⟩ := saved steps index | throw (IO.userError "missing mixed seed evidence")
  have _machine := hit.rows.machine World.probe trivial [] 0
  let before (route : Option (MachineRoute p q)) := MachineRoute.before? [] pair.before pair.after 0 route
  unless (before (some (.script work steps))).isSome && (before none).isNone &&
      (before (some (.script work (some [3,2])))).isNone &&
      (saved none index).isNone && (saved (some [1]) index).isNone && (saved (some [2,1]) index).isNone do
    throw (IO.userError "accepted a stale or absent script")
  for program in [p,q] do
    let .fuel := Machine.runProgram World.probe [] 6 program | throw (IO.userError "padded read finished early")
    let .ok () s := Machine.runProgram World.probe [] 7 program | throw (IO.userError "expected normal completion")
    let some [("token",dest)] := exports World.probe program | throw (IO.userError "missing export")
    let .ok (.obj addr) _ := readCell dest s | throw (IO.userError "missing allocation")
    unless addr.region == 5 && (s.objAt addr).isSome do throw (IO.userError "wrong allocated region")
  let bad := (2,Stmt.expr (.seq (.num 0) (.var "token")))
  for candidate in [prog [a,r,b,bad,d], prog [a,r,b,c,d,(5,.expr (.num 0))]] do
    let changed ← IO.ofExcept (checkProbePair p candidate)
    let w := MachineFamily.prepare changed (OrderedMachine.scheduleRows changed)
    if (SeedReadPivot.check? w steps (Thunk.mk fun _ => IncomingRegions.prepare? changed.before.ready)).isSome then
      throw (IO.userError "accepted a changed captured read or target suffix")
