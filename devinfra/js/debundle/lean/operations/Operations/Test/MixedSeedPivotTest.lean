module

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
  let .exchanged _ _ none (.machine machine) ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "four reads did not retain the seed proof and the first refusal")
  checkPivotExport machine "token" 7
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let check := fun steps => Compose.compareScript? pair.before.ready work.left work.right steps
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

/-- The number, the read, the marker and the allocation have unrelated
syntax. Check both directions and break only the dependency. -/
private def mixed : IO Unit := do
  let seed := (0, Stmt.decl .const "seed" (.num 7))
  let token := (2, Stmt.decl .const "token" (.regexp ⟨"a",""⟩))
  let marker := (3, Stmt.decl .const "marker" (.bool true))
  for count in [1,2,5] do
    let read := fun x => (1, Stmt.expr ((List.range count).foldl (fun e _ => Expr.seq (.num 0) e) (.var x)))
    let before := fun x => prog [seed,read x,marker,token]
    let after := fun x => prog [seed,token,read x,marker]
    for (p,q) in [(before "seed",after "seed"),(after "seed",before "seed")] do
      let pair ← IO.ofExcept (checkProbePair p q)
      let .exchanged _ verdict none (.machine machine) ← IO.ofExcept (checkLinkedMove [] pair true)
        | throw (IO.userError "missing mixed composition")
      checkPivotExport machine "token" (4+3*count)
      unless verdict.strength == .allOutcomes do throw (IO.userError "mixed move requires full proof")
    let bad ← IO.ofExcept (checkProbePair (before "token") (after "token"))
    if (checkLinkedMove [] bad true).isOk then throw (IO.userError "accepted TDZ")
    let .throw (.error .reference _) _ := Machine.runProgram World.probe [] (4+3*count) (before "token")
      | throw (IO.userError "expected TDZ")
    let .ok () _ := Machine.runProgram World.probe [] (4+3*count) (after "token")
      | throw (IO.userError "expected initialized token")

public def main : IO Unit := do
  mixed
  fourReads
  let a := (0,Stmt.decl .const "seed" (.num 7))
  let b := (1,Stmt.expr (.var "seed"))
  let c := (2,Stmt.expr (.seq (.num 0) (.var "seed")))
  let d := (3,Stmt.expr (.var "seed"))
  let r := (4,Stmt.decl .const "token" (.regexp ⟨"a",""⟩))
  let p := prog [a,b,c,d,r]
  let q := prog [a,r,b,c,d]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .exchanged _ verdict none plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "missing exact comparison")
  let .machine machine := plan | throw (IO.userError "missing all-budget pivot proof")
  checkPivotExport machine "token" 7
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  unless steps == some [3,2,1] && verdict.strength == .allOutcomes &&
      (plan.checkedFor? pair).isSome do throw (IO.userError "missing complete proof")
  let before (route : Option (MachineRoute p q)) := MachineRoute.before? [] pair.before pair.after 0 route
  unless (before (some (.script work steps))).isSome && (before none).isNone &&
      (before (some (.script work (some [3,2])))).isNone &&
      [none, some [1], some [2,1]].all (fun script => (before (some (.script work script))).isNone) do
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
    if (checkLinkedMove [] changed true).isOk then
      throw (IO.userError "accepted a changed captured read or target suffix")
