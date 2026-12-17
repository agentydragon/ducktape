module

import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (rows : List (Nat × Stmt)) : Program :=
  ⟨"main", [⟨"main", [], rows, []⟩]⟩

private def compare (a b : Program) (expected : Bool) : IO Unit := do
  let ps := [HostPromise.nativeArrayIteration]
  let pair ← IO.ofExcept (checkProbePair a b)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let some ⟨ready⟩ := work.initial | throw (IO.userError "different initial stores")
  let plan := ExactProjectedSwap.scriptFor rows.before.units rows.after.units
  unless plan == some [1] do throw (IO.userError "unexpected scalar exchange")
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
  let dense := fun promises => checkDensePlacement? promises pair rows work.initial (Thunk.mk fun _ => plan)
  let joint := DenseDecision.joint? ps work plan ⟨exported, empty⟩
  let legacy := checkDenseExchange? ps pair.before pair.after ready plan
  let published := checkLinkedMove ps pair true
  IO.println s!"expected {expected}, caller {(dense ps).isSome}, joint {joint.isSome}, legacy {legacy.isSome}, machine {(MachineFamily.checkPair work ps).isOk}, published {published.isOk}, exact {published.toOption.any fun c => c.proof.strength == .allOutcomes}"
  unless (dense ps).isSome == expected do throw (IO.userError "changed scalar admission")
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
