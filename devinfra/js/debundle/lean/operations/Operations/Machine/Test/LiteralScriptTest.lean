module

import Operations.Machine.LiteralScript
import Operations.Exchange.Transfer
import Operations.PreviewReceipt
import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (rows : List (Nat × Stmt)) : Program :=
  ⟨"main", [⟨"main", [], rows, [("out", "out")]⟩]⟩

public def main : IO Unit := do
  let scope := (0, Stmt.decl .const "seed" (.num 7))
  let plain := (1, Stmt.expr (.num 1))
  let comma := (2, Stmt.expr (.seq (.num 0) (.num 1)))
  let decl := (3, Stmt.decl .const "x" (.var "seed"))
  let suffix := (4, Stmt.decl .const "out" (.var "x"))
  let p := program [scope, plain, comma, decl, suffix]
  let q := program [scope, decl, plain, comma, suffix]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .exchanged _ verdict (some first) route ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "schedule was not admitted")
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let plan := Thunk.mk fun _ => ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  unless plan.get == some [2, 1] do throw (IO.userError "wrong insertion script")
  let ready := pair.before.ready
  let us := unitsOf pair.before.linked
  let vs := unitsOf pair.after.linked
  let some ⟨_comparison⟩ := MachineLiteralScript.prepared? work plan | throw (IO.userError "missing prepared proof")
  for wrong in [none, some [], some [2], some [1, 2], some [2, 0], some [2, 2], some [2, 1, 0, 0]] do
    if (MachineLiteralScript.prepared? work (Thunk.mk fun _ => wrong)).isSome then
      throw (IO.userError "accepted a missing or stale script")
  unless verdict.strength == .upToStop do throw (IO.userError "changed the admitted schedule strength")
  let .conditional _ w k := route | throw (IO.userError "missing saved literal family")
  let .machine _ := verdict.result.evidence | throw (IO.userError "lost the machine comparison")
  let some inventory := first.get.exchangeInventory.get | throw (IO.userError "missing failure inventory")
  unless inventory.checked == 1 && inventory.refusals == #[(2,3)] && inventory.untested == #[(1,3)] do
    throw (IO.userError "changed the refused crossing or the untested suffix")
  unless k.materialize == plan.get do throw (IO.userError "wrong saved script")
  if (MachineRoute.before? [] pair.before pair.after 0 (some (.script w k))).isSome then
    throw (IO.userError "existing route already proves the eight-tick checkpoint")
  let proofFor := fun (plan : ExchangePlan [] p q) =>
    MoveProof.behavioral verdict.strength verdict.result.evidence plan
  let scriptOnly : CheckedSchedule [] p q := ⟨pair, proofFor (.script w k)⟩
  if scriptOnly.checkedFor?.isSome || scriptOnly.preview?.isSome then
    throw (IO.userError "script alone supplied preview evidence")
  let saved : CheckedSchedule [] p q := ⟨pair, proofFor route⟩
  let some preview := saved.preview? | throw (IO.userError "lost the certified preview")
  let some ⟨checked⟩ := preview.family? | throw (IO.userError "lost deployment checkpoints")
  have _reported : Machine.Suspending.Equivalent verdict.strength (HostPromise.Worlds []) p q :=
    checked.preview verdict.strength
  let changedQ := program [scope, decl, plain, comma, (4, .decl .const "out" (.num 8))]
  let changedPair ← IO.ofExcept (checkProbePair p changedQ)
  let changedWork := MachineFamily.prepare changedPair (OrderedMachine.scheduleRows changedPair)
  if (MachineFamily.checkedLift changedWork none).isOk then
    throw (IO.userError "accepted a different declaration in the common suffix")
  let [seed, a, b, x, out] := us | throw (IO.userError "missing original rows")
  let observe (rows : List LinkedUnit) : IO Unit := do
    for n in [:7] do
      let .fuel := Machine.runUnits n rows ready | throw (IO.userError "completed below seven")
    let .ok () s := Machine.runUnits 7 rows ready | throw (IO.userError "exhausted at seven")
    let .ok (.num 7) _ := readVar out.env "out" s | throw (IO.userError "suffix missed the original write")
    unless s.region == 0 do throw (IO.userError "region not reset after suffix")
  observe us
  observe vs
  let [seed', x', a', b', out'] := vs | throw (IO.userError "missing target rows")
  let some alias := out'.env.vars.lookup "seed" | throw (IO.userError "missing seed")
  let changed : LinkedUnit := (out'.id, out'.stmt, {out'.env with vars := [("x", alias)] ++ out'.env.vars})
  if (MachineLiteralScript.check? ready us [seed', x', a', b', changed] 5 plan.get).isSome then
    throw (IO.userError "accepted the target's changed suffix capture")
  -- Move the seed's initialization to the suffix so the same declaration throws.
  let left := [a, b, x, seed, out]
  let right := [x, a, b, seed, out]
  let script := some [1, 0]
  let .fuel := Machine.runUnits 6 left ready | throw (IO.userError "expected the comma to exhaust")
  for (n, rows) in [(6, right), (7, left), (7, right)] do
    let .throw (.error .reference _) s := Machine.runUnits n rows ready | throw (IO.userError "expected TDZ")
    unless s.region == x.id+1 && s.cells == ready.cells do throw (IO.userError "wrong throw state")
  if (MachineLiteralScript.check? ready left right 4 script).isSome then
    throw (IO.userError "accepted an exposed TDZ at six ticks")
  unless (MachineLiteralScript.check? ready left right 5 script).isSome do
    throw (IO.userError "refused the identical throw at seven ticks")
  -- Use the actual prepared plans for the same TDZ control. The bounded
  -- seven-tick equality above cannot stand in for an all-bounds comparison.
  let unsafeP := program [plain, comma, decl, scope, suffix]
  let unsafeQ := program [decl, plain, comma, scope, suffix]
  let unsafePair ← IO.ofExcept (checkProbePair unsafeP unsafeQ)
  let unsafeWork := MachineFamily.prepare unsafePair (OrderedMachine.scheduleRows unsafePair)
  let unsafePlan := Thunk.mk fun _ => ExchangeScript.scriptFor unsafeWork.rows.before.units unsafeWork.rows.after.units
  unless unsafePlan.get == script do throw (IO.userError "expected the same TDZ script")
  if (MachineLiteralScript.prepared? unsafeWork unsafePlan).isSome then
    throw (IO.userError "prepared comparison hid the six-tick TDZ discrepancy")
  if (checkLinkedMove [] unsafePair true).isOk then
    throw (IO.userError "schedule checker admitted the TDZ declaration")

  let reversePair ← IO.ofExcept (checkProbePair q p)
  let .exchanged _ reverseVerdict _ (.conditional _ revWork revSteps) ← IO.ofExcept (checkLinkedMove [] reversePair true)
    | throw (IO.userError "missing saved rightward family")
  unless reverseVerdict.strength == .upToStop && revSteps.materialize == some [1, 2] do
    throw (IO.userError "changed the rightward schedule strength or script")
  if (MachineRoute.before? [] reversePair.before reversePair.after 0 (some (.script revWork revSteps))).isSome then
    throw (IO.userError "existing route already proves the rightward checkpoint")
  let some ⟨reverseRuns⟩ := MachineLiteralScript.prepared? revWork (Thunk.mk fun _ => revSteps.materialize)
    | throw (IO.userError "refused the original rightward script")
  let ⟨reverseLift⟩ ← IO.ofExcept (MachineFamily.checkedLift revWork none)
  have _fullReverse := reverseLift.lift (fun _ => True) reverseRuns
  if (MachineLiteralScript.prepared? revWork plan).isSome then
    throw (IO.userError "accepted swap positions from the opposite orientation")
  let unsafeReverse ← IO.ofExcept (checkProbePair unsafeQ unsafeP)
  let unsafeRevWork := MachineFamily.prepare unsafeReverse (OrderedMachine.scheduleRows unsafeReverse)
  let revTDZ := some [0, 1]
  if (checkLinkedMove [] unsafeReverse true).isOk ||
      (MachineLiteralScript.prepared? unsafeRevWork (Thunk.mk fun _ => revTDZ)).isSome ||
      (MachineLiteralScript.check? ready right left 4 revTDZ).isSome then
    throw (IO.userError "accepted the rightward six-tick TDZ discrepancy")
  unless (MachineLiteralScript.check? ready right left 5 revTDZ).isSome do
    throw (IO.userError "refused the identical rightward throw at seven ticks")
