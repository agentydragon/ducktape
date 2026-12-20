module

import Operations.LinkedExchange
import Operations.Exchange.Transfer
import Operations.PivotObservation
import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def prog (rows : List (Nat × Stmt)) : Program :=
  ⟨"main",[⟨"main",[],rows,[("token","token")]⟩]⟩

private def fourReads : IO Unit := do
  let seed := (0, Stmt.decl .const "seed" (.num 7))
  let first := (1, Stmt.expr (.var "seed"))
  let pad := (2, Stmt.expr (.seq (.num 0) (.var "seed")))
  let third := (3, Stmt.expr (.var "seed"))
  let last := (4, Stmt.expr (.var "seed"))
  let token := (5, Stmt.decl .const "token" (.regexp ⟨"a",""⟩))
  let source := fun u => prog [seed,first,pad,third,u,token]
  let candidate := fun u => prog [seed,token,first,pad,third,u]
  let pair ← IO.ofExcept (checkProbePair (source last) (candidate last))
  let .exchanged _ (.seed _) (some _) (.machine machine) ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "four reads did not retain the seed proof and the first refusal")
  checkPivotExport machine "token" 7
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let check := fun steps => SeedReadPivot.check? work steps (Thunk.mk fun _ => IncomingRegions.prepare? work.pair.before.ready)
  unless (check (some [4,3,2,1])).isSome do throw (IO.userError "full insertion rejected")
  for stale in [none, some [], some [3,2,1], some [1,2,3,4]] do
    if (check stale).isSome then throw (IO.userError "accepted a missing or misordered insertion")
  -- The changed fourth read would see an uninitialized token in the source.
  let early := (4, Stmt.expr (.var "token"))
  let bad ← IO.ofExcept (checkProbePair (source early) (candidate early))
  if (checkLinkedMove [] bad true).isOk then throw (IO.userError "accepted a TDZ read at the end of the window")
  let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 7 (source early)
    | throw (IO.userError "source did not throw at the changed read")
  let .ok () _ := Machine.runProgram World.probe [] 7 (candidate early)
    | throw (IO.userError "candidate did not initialize the token before the changed read")

public def main : IO Unit := do
  fourReads
  let a := (0,Stmt.decl .const "seed" (.num 7))
  let b := (1,Stmt.expr (.var "seed"))
  let c := (2,Stmt.expr (.seq (.num 0) (.var "seed")))
  let d := (3,Stmt.expr (.var "seed"))
  let r := (4,Stmt.decl .const "token" (.regexp ⟨"a",""⟩))
  let p := prog [a,b,c,d,r]
  let q := prog [a,r,b,c,d]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .exchanged _ verdict (some first) plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "missing first exact refusal")
  let .seed _ := verdict | throw (IO.userError "mixed crossing still used the legacy decision")
  let .machine machine := plan | throw (IO.userError "missing all-budget pivot proof")
  checkPivotExport machine "token" 7
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  let .error raw := MachineExchange.checkStepsFor
      (LinkedExchange.step? pair.before.ready) work.left work.right steps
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
