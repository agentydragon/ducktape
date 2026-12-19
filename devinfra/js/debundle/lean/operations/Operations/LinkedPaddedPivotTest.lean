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
  let .exchanged _ result (some first) plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "missing actual exchange")
  if mixed then
    let .seed _ := result | throw (IO.userError "two-read window fell back to the legacy checker")
  else
    let .seed _ := result | throw (IO.userError "padded-only read fell back to the legacy checker")
    let redirected := (2,Stmt.expr (.seq (.num 0) (.var "token")))
    let bad ← IO.ofExcept (checkProbePair (program [seed,redirected,pivot]) (program [seed,pivot,redirected]))
    if (checkLinkedMove [] bad true).isOk then throw (IO.userError "accepted a read of the uninitialized token")
  let .ok baseline := checkLinkedSchedules [] pair.before pair.after {}
    | throw (IO.userError "padded window was refused by the linked checker")
  unless baseline.strength == result.strength do throw (IO.userError "changed the padded verdict")
  let .machine machine := plan | throw (IO.userError "missing all-budget pivot proof")
  have _all := machine.run
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  let .error raw := StableRead.check [] pair.before.ready work.rows.before.units work.rows.after.units steps
    | throw (IO.userError "padded fixture no longer needs weak placement")
  unless raw.reason == first.get.reason do throw (IO.userError "lost the first padded refusal")
  if mixed then
    if (SeedReadPivot.check? work (some [3,2,1]) (Thunk.mk fun _ => IncomingRegions.prepare? work.pair.before.ready)).isSome then
      throw (IO.userError "three-step script accepted a two-read window")
  unless result.strength == .upToStop && (plan.checkedFor? pair).isSome &&
      steps == some (if mixed then [2,1] else [1]) do
    throw (IO.userError "unexpected padded read script")
  if (MachineRoute.before? [] pair.before pair.after 0 (some (.script work (some [0])))).isSome then
    throw (IO.userError "accepted a stale padded script")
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

/-- A spelling match at the interior read is insufficient. Keep the linked
import environment while moving its row into the proposed insertion window. -/
private def shadow : IO Unit := do
  let read := Stmt.expr (.var "seed")
  let data : RegExpData := ⟨"a",""⟩
  let outer : Module := ⟨"outer", [], [(0,.decl .const "seed" (.num 7)), (1,read), (3,read),
    (4,.decl .const "token" (.regexp data))], [("token","token")]⟩
  let inner : Module := ⟨"inner", [⟨"outer",[("token","seed")]⟩],
    [(2,.expr (.seq (.num 0) (.var "seed")))], []⟩
  let p : Program := ⟨"inner",[inner,outer]⟩
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link failed")
  let [seed,first,last,pivot,mid] := unitsOf linked | throw (IO.userError "missing linked import")
  let src (u : LinkedUnit) := [seed,first,u,last,pivot]
  let dst (u : LinkedUnit) := [seed,pivot,first,u,last]
  let accepts (u : LinkedUnit) := (LinkedPivotPlacement.compare? ready (src u) (dst u) (some [3,2,1])).isSome
  let live : LinkedUnit := (mid.id,mid.stmt,first.env)
  unless !accepts mid && accepts live do throw (IO.userError "missed the padded import's captured cell")
  let .throw (.error .reference _) stopped := Machine.runUnits 7 (src mid) ready
    | throw (IO.userError "expected the padded import to throw")
  unless stopped.region == mid.id+1 do throw (IO.userError "unexpected throw site")
  for rows in [dst mid,src live,dst live] do
    let .ok () t := Machine.runUnits 7 rows ready | throw (IO.userError "missing normal completion")
    let .ok (.obj a) _ := readVar mid.env "seed" t | throw (IO.userError "missing exported token")
    unless a.region == pivot.id+1 && (t.objAt a).bind Obj.regexp == some data do
      throw (IO.userError "missing allocated RegExp")

public def main : IO Unit := do
  shadow
  check false
  check true
