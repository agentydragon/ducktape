module

import Operations.RecordScalarAudit
import Operations.StartupTransfer
import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def record (props : List PropDef) : Nat × Stmt := (0, .decl .const "record" (.obj props))
private def props : List PropDef := [.init (.str "x") (.num 1), .init (.str "flag") (.bool true)]
private def marker : Nat × Stmt := (1, .decl .const "moved" (.str "marker"))
private def names := [("record","record"),("moved","moved")]
private def entry (xs : List (Nat × Stmt)) : Program := ⟨"entry",[⟨"entry",[],xs,names⟩]⟩
private def split (r : Nat × Stmt) : Program :=
  ⟨"entry",[⟨"marker",[],[marker],[("moved","moved")]⟩,
    ⟨"entry",[⟨"marker",[("moved","moved")]⟩],[r],names⟩]⟩

private def refuses (p q : Program) (why : String) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair p q)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let boundary := Thunk.mk fun _ => do
    let ⟨empty, _, exports⟩ ← (checkLinkBoundary pair rows).toOption
    return ⟨MachineFamily.Boundary.mk exports empty⟩
  if (RecordScalar.check? work (ExactProjectedSwap.scriptFor rows.before.units rows.after.units) boundary).isSome then
    throw (IO.userError why)

public def main : IO Unit := do
  let r := record props
  let original := entry [r,marker]
  let extracted := split r
  for (p,q) in [(original,extracted),(extracted,original)] do
    let pair ← IO.ofExcept (checkProbePair p q)
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let steps := ExactProjectedSwap.scriptFor rows.before.units rows.after.units
    let ready := pair.before.ready
    unless steps == some [0] && (ExactProjectedSwap.checkSchedule ready work.left work.right steps).isOk do
      throw (IO.userError "not an original raw record exchange")
    let published ← IO.ofExcept (checkLinkedMove [] pair true)
    let .exchanged _ (.recordScalar _) _ _ := published | throw (IO.userError "record witness bypassed")
    let .behavioral .allOutcomes _ (.machine _) := published.proof
      | throw (IO.userError "changed the unconditional record route")
    let ⟨empty, _, exports⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exports empty))
    let some (saved,⟨witness⟩) := RecordScalar.check? work steps boundary | throw (IO.userError "record exchange missed")
    have _ := witness.runs World.probe []
    have _ := saved.checked.before World.probe trivial []
    if (RecordScalar.check? work (some []) boundary).isSome ||
        (RecordScalar.check? work steps (Thunk.mk fun _ => none)).isSome then
      throw (IO.userError "lost script or boundary check")
    for us in [work.left,work.right] do
      let .fuel := Machine.runUnits 17 us ready | throw (IO.userError "record finished early")
      let .ok () machine := Machine.runUnits 18 us ready | throw (IO.userError "record failed at 18")
      let .fuel := runUnits 4 us ready | throw (IO.userError "recursive record finished early")
      let .ok () evaluated := runUnits 5 us ready | throw (IO.userError "recursive record failed at 5")
      let some u := us.find? (·.id == 0) | throw (IO.userError "missing record row")
      let some dest := u.env.vars.lookup "record" | throw (IO.userError "missing record dest")
      for t in [machine,evaluated] do
        let some ⟨some (.obj addr),_⟩ := t.cellAt dest | throw (IO.userError "lost allocated record")
        let some f := ReachedRecord.field? t addr u.env "record" "x" | throw (IO.userError "lost own x")
        unless f.value == .num 1 do throw (IO.userError "wrong own x")
  let dup := record (props ++ [.init (.str "x") (.num 9)])
  refuses (entry [dup,marker]) (split dup) "accepted duplicate key outside the legacy literal-record rule"
  let dependent := record [.init (.str "x") (.var "moved")]
  refuses (entry [dependent,marker]) (split dependent) "accepted a read before its initializer"
  refuses original (split (record [.init (.str "x") (.num 2)])) "accepted changed candidate initializer"
  let before : Nat × Stmt := (2,.decl .const "prior" (.obj []))
  refuses (entry [before,r,marker]) (entry [before,marker,r]) "generalized a ready-state witness past an unchecked allocation"
