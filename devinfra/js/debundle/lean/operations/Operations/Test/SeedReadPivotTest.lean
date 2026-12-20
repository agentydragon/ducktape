module

import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (rows : List (Nat × Stmt)) (out : Name := "token") : Program :=
  ⟨"entry", [⟨"entry", [], rows, [("token",out)]⟩]⟩

public def main : IO Unit := do
  let seed := (0, Stmt.decl .const "seed" (.num 7))
  let read := (1, Stmt.expr (.var "seed"))
  let pivot := (2, Stmt.decl .const "token" (.regexp ⟨"a",""⟩))
  let p := program [seed,read,pivot]
  let q := program [seed,pivot,read]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .exchanged _ verdict failure (.machine machine) ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected a saved exchange")
  let .machine checked := verdict.result.evidence
    | throw (IO.userError "missing machine evidence on the weaker verdict")
  have _before := checked.before World.probe (by simp [HostPromise.Worlds]) [] 1
  have _all := machine.run
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  unless verdict.strength == .upToStop && steps == some [1] && failure.isSome do
    throw (IO.userError "changed the exact refusal or published strength")
  let check := SeedReadPivot.check? work
  let index := Thunk.mk fun _ => IncomingRegions.prepare? work.pair.before.ready
  let some ⟨cert⟩ := check steps index | throw (IO.userError "missing checked seed/read pivot")
  have _machine := cert.rows.machine World.probe trivial [] 2
  if (check none index).isSome || (check (some [0]) index).isSome then
    throw (IO.userError "accepted a stale or missing script")
  for n in [3,4] do
    for prog in [p,q] do
      match Machine.runProgram World.probe [] n prog with
      | .fuel => unless n == 3 do throw (IO.userError "exhausted at four")
      | .ok () s =>
        unless n == 4 do throw (IO.userError "completed below four")
        let some names := exports World.probe prog | throw (IO.userError "missing interface")
        let some c := names.lookup "token" | throw (IO.userError "missing export")
        let .ok (.obj a) _ := readCell c s | throw (IO.userError "uninitialized export")
        unless a.region == 3 && (s.objAt a).isSome do throw (IO.userError "missing pivot allocation")
      | _ => throw (IO.userError "unexpected startup outcome")
  let captured := (1, Stmt.expr (.var "token"))
  let changed ← IO.ofExcept (checkProbePair (program [seed,captured,pivot]) (program [seed,pivot,captured]))
  let targetOnly ← IO.ofExcept (checkProbePair p (program [seed,pivot,captured]))
  let badExport ← IO.ofExcept (checkProbePair p (program [seed,pivot,read] "seed"))
  let reject {a b : Program} (pair : CheckedProbePair a b) := Id.run do
    let w := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
    return (SeedReadPivot.check? w (some [1]) (Thunk.mk fun _ => IncomingRegions.prepare? pair.before.ready)).isNone
  unless reject changed && reject targetOnly && reject badExport do
    throw (IO.userError "accepted a changed capture or export")
  let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 8 (program [seed,captured,pivot])
    | throw (IO.userError "source no longer reads token in the TDZ")
