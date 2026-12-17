module

import Operations.RecordScalarAudit
import Operations.StartupTransfer
import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def prior : Nat × Stmt := (0,.decl .const "first" (.num 7))
private def r : Nat × Stmt := (1,.decl .const "r" (.obj [.init (.str "x") (.num 3)]))
private def m : Nat × Stmt := (2,.decl .const "marker" (.bool true))
private def names := [("first","first"),("r","r"),("marker","marker")]
private def source (p : Nat × Stmt) := Program.mk "entry" [⟨"entry",[],[p,r,m],names⟩]
private def target (p : Nat × Stmt) := Program.mk "entry" [
  ⟨"provider",[],[p,m],[("first","first"),("marker","marker")]⟩,
  ⟨"entry",[⟨"provider",[("first","first"),("marker","marker")]⟩],[r],names⟩]

public def main : IO Unit := do
  for (p,q) in [(source prior,target prior),(target prior,source prior)] do
    let pair ← IO.ofExcept (checkProbePair p q)
    let rows := OrderedMachine.scheduleRows pair
    let plan := ExactProjectedSwap.scriptFor rows.before.units rows.after.units
    unless plan == some [1] && (ExactProjectedSwap.checkSchedule pair.before.ready rows.before.units rows.after.units plan).isOk do
      throw (IO.userError "expected original [1] raw replay")
    let checked ← IO.ofExcept (checkLinkedMove [] pair true)
    let .behavioral .allOutcomes _ (.machine _) := checked.proof
      | throw (IO.userError "nonempty-prefix record exchange lost its unconditional machine route")
