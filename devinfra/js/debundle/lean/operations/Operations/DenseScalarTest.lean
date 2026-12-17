module

import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (rows : List (Nat × Stmt)) : Program :=
  ⟨"main", [⟨"main", [], rows, []⟩]⟩

private def compare (a b : Program) (expected : Bool) (positions : List Nat := [1]) : IO Unit := do
  let ps := [HostPromise.nativeArrayIteration]
  let pair ← IO.ofExcept (checkProbePair a b)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let some ⟨ready⟩ := work.initial | throw (IO.userError "different initial stores")
  let plan := ExactProjectedSwap.scriptFor rows.before.units rows.after.units
  unless plan == some positions do throw (IO.userError "unexpected scalar exchange")
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
  let dense := fun promises => checkDensePlacement? promises pair rows work.initial (Thunk.mk fun _ => plan)
  let joint := DenseDecision.joint? ps work plan ⟨exported, empty⟩
  let legacy := checkDenseExchange? ps pair.before pair.after ready plan
  let published := checkLinkedMove ps pair true
  -- Machine equality also holds for discarded scalars. It cannot
  -- stand in for the original exchange or the production caller.
  unless (MachineFamily.checkPair work ps).isOk do throw (IO.userError "lost machine comparison")
  unless legacy.isSome == expected && joint.isSome == expected && (dense ps).isSome == expected do
    throw (IO.userError "changed scalar admission")
  unless published.isOk == expected &&
      (published.toOption.any fun c => c.proof.strength == .allOutcomes) == expected do
    throw (IO.userError "changed linked move")
  if (checkDensePlacement? ps pair rows work.initial (Thunk.mk fun _ => some [0])).isSome then
    throw (IO.userError "accepted the wrong script")
  for wrong in [positions.dropLast, positions ++ [positions.headD 0, positions.headD 0]] do
    if (DenseDecision.joint? ps work (some wrong) ⟨exported, empty⟩).isSome then
      throw (IO.userError "accepted a truncated or redundant script")
  if (dense []).isSome then throw (IO.userError "accepted without native iteration")

public def main : IO Unit := do
  let table := (0, Stmt.decl .const "table" (.arr [.str "entry"]))
  let discarded := (3, Stmt.expr (.arr [.str "unused"]))
  let copy := (4, Stmt.decl .const "copy" (.arr [.spreadArg (.var "table")]))
  for (x, y, expected) in [(Stmt.expr (.str "ignored"), Stmt.expr (.num 7), false),
      (Stmt.decl .const "text" (.str "ignored"), Stmt.decl .const "number" (.num 7), true)] do
    let src := program [table, (1,x), (2,y), discarded, copy]
    let dst := program [table, (2,y), (1,x), discarded, copy]
    compare src dst expected
    compare dst src expected

  let x := (1, Stmt.decl .const "text" (.str "ignored"))
  let y := (2, Stmt.decl .const "number" (.num 7))
  let z := (5, Stmt.decl .const "another" (.num 9))
  let src := program [table, x, y, z, discarded, copy]
  let dst := program [table, z, y, x, discarded, copy]
  compare src dst true [2,1,2]
  compare dst src true [2,1,2]

  -- The unchanged copy can also have run before the first swap.
  let before := program [table, copy, x, y, z, discarded]
  let after := program [table, copy, z, y, x, discarded]
  compare before after true [3,2,3]
  compare after before true [3,2,3]

  -- A discarded literal array still allocates and must be checked.
  let late := program [table, x, discarded, copy]
  let early := program [table, discarded, x, copy]
  compare late early true
  compare early late true

  let other := (2, Stmt.expr (.arr [.str "other"]))
  let one := program [table, discarded, other, copy]
  let two := program [table, other, discarded, copy]
  let pair ← IO.ofExcept (checkProbePair one two)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
  if (DenseDecision.joint? [.nativeArrayIteration] work (some [1]) ⟨exported, empty⟩).isSome then
    throw (IO.userError "accepted two discarded arrays without a declaration")
