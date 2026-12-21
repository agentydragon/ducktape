module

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
  let .exchanged _ verdict none route ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "schedule was not admitted")
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let plan := Thunk.mk fun _ => ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  unless plan.get == some [2, 1] do throw (IO.userError "wrong insertion script")
  let ready := pair.before.ready
  let us := unitsOf pair.before.linked
  let vs := unitsOf pair.after.linked
  for wrong in [none, some [], some [2], some [1, 2], some [2, 0], some [2, 2], some [2, 1, 0, 0]] do
    if (Compose.compareScript? ready work.left work.right wrong).isSome then
      throw (IO.userError "accepted a missing or stale script")
  unless verdict.strength == .allOutcomes do throw (IO.userError "missing all-budget result")
  let .machine _ := route | throw (IO.userError "missing saved literal family")
  let proofFor := fun (plan : ExchangePlan [] p q) =>
    MoveProof.behavioral verdict.strength verdict.evidence plan
  let scriptOnly : CheckedSchedule [] p q := ⟨pair, proofFor (.script work ⟨Thunk.mk fun _ => plan.get.map .ofList⟩)⟩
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
  if (Compose.compareScript? ready us [seed', x', a', b', changed] plan.get).isSome then
    throw (IO.userError "accepted the target's changed suffix capture")
  -- Move the seed's initialization to the suffix so the same declaration throws.
  let left := [a, b, x, seed, out]
  let right := [x, a, b, seed, out]
  let script := some [1, 0]
  let .fuel := Machine.runUnits 6 left ready | throw (IO.userError "expected the comma to exhaust")
  for (n, rows) in [(6, right), (7, left), (7, right)] do
    let .throw (.error .reference _) s := Machine.runUnits n rows ready | throw (IO.userError "expected TDZ")
    unless s.region == x.id+1 && s.cells == ready.cells do throw (IO.userError "wrong throw state")
  -- At seven ticks, compare the thrown states as well as the exceptions.
  let .throw _ lhs := Machine.runUnits 7 left ready | throw (IO.userError "missing left throw")
  let .throw _ rhs := Machine.runUnits 7 right ready | throw (IO.userError "missing right throw")
  unless (StateMatch.probe lhs rhs).isSome do throw (IO.userError "throw states differ at seven")
  -- Use the actual prepared plans for the same TDZ control. The bounded
  -- seven-tick equality above cannot stand in for an all-bounds comparison.
  let unsafeP := program [plain, comma, decl, scope, suffix]
  let unsafeQ := program [decl, plain, comma, scope, suffix]
  let unsafePair ← IO.ofExcept (checkProbePair unsafeP unsafeQ)
  let unsafeWork := MachineFamily.prepare unsafePair (OrderedMachine.scheduleRows unsafePair)
  let unsafePlan := Thunk.mk fun _ => ExchangeScript.scriptFor unsafeWork.rows.before.units unsafeWork.rows.after.units
  unless unsafePlan.get == script do throw (IO.userError "expected the same TDZ script")
  if (Compose.compareScript? ready unsafeWork.left unsafeWork.right unsafePlan.get).isSome then
    throw (IO.userError "prepared comparison hid the six-tick TDZ discrepancy")
  if (checkLinkedMove [] unsafePair true).isOk then
    throw (IO.userError "schedule checker admitted the TDZ declaration")

  let reversePair ← IO.ofExcept (checkProbePair q p)
  let .exchanged _ reverseVerdict none (.machine reverse) ← IO.ofExcept (checkLinkedMove [] reversePair true)
    | throw (IO.userError "missing saved rightward family")
  unless reverseVerdict.strength == .allOutcomes do throw (IO.userError "weak rightward proof")
  have _fullReverse := reverse.run
  if (Compose.compareScript? ready vs us plan.get).isSome then
    throw (IO.userError "accepted swap positions from the opposite orientation")
  let unsafeReverse ← IO.ofExcept (checkProbePair unsafeQ unsafeP)
  let unsafeRevWork := MachineFamily.prepare unsafeReverse (OrderedMachine.scheduleRows unsafeReverse)
  let revTDZ := some [0, 1]
  if (checkLinkedMove [] unsafeReverse true).isOk ||
      (Compose.compareScript? ready unsafeRevWork.left unsafeRevWork.right revTDZ).isSome then
    throw (IO.userError "accepted the rightward six-tick TDZ discrepancy")
