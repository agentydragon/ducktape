module

import Operations.Machine.Compose
import Operations.Startup.Transfer
import Operations.Schedule
import EsmSplit.CoreJS.ExchangeScript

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
  if (Compose.check? work boundary).isSome then
    throw (IO.userError why)

public def main : IO Unit := do
  let r := record props
  let original := entry [r,marker]
  let extracted := split r
  for (p,q) in [(original,extracted),(extracted,original)] do
    let pair ← IO.ofExcept (checkProbePair p q)
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let steps := ExchangeScript.scriptFor rows.before.units rows.after.units
    let ready := pair.before.ready
    unless steps == some [0] do
      throw (IO.userError "unexpected record exchange position")
    let published ← IO.ofExcept (checkLinkedMove [] pair true)
    let .behavioral .allOutcomes _ (.machine _) := published.proof
      | throw (IO.userError "changed the unconditional record route")
    let ⟨empty, _, exports⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exports empty))
    let some saved := Compose.check? work boundary | throw (IO.userError "record exchange missed")
    have _ := saved.checked.before World.probe trivial []
    if (Compose.check? work (Thunk.mk fun _ => none)).isSome then
      throw (IO.userError "lost boundary check")
    for us in [work.left,work.right] do
      let .fuel := Machine.runUnits 17 us ready | throw (IO.userError "record finished early")
      let .ok () machine := Machine.runUnits 18 us ready | throw (IO.userError "record failed at 18")
      let some u := us.find? (·.id == 0) | throw (IO.userError "missing record row")
      let some dest := u.env.vars.lookup "record" | throw (IO.userError "missing record dest")
      let some ⟨some (.obj addr),_⟩ := machine.cellAt dest | throw (IO.userError "lost allocated record")
      let some f := ReachedRecord.field? machine addr u.env "record" "x" | throw (IO.userError "lost own x")
      unless f.value == .num 1 do throw (IO.userError "wrong own x")
  let dup := record (props ++ [.init (.str "x") (.num 9)])
  -- DataProperty redefinition keeps the last value. Check both the
  -- generalized acceptance and the live descriptor, not a syntax guard.
  let pair ← IO.ofExcept (checkProbePair (entry [dup,marker]) (split dup))
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let some ⟨_⟩ := Compose.compare? pair.before.ready work.left work.right
    | throw (IO.userError "lost duplicate data property")
  for us in [work.left,work.right] do
    let .ok () final := Machine.runUnits 24 us pair.before.ready | throw (IO.userError "duplicate data failure")
    let some u := us.find? (·.id == 0) | throw (IO.userError "missing duplicate row")
    let some dest := u.env.vars.lookup "record" | throw (IO.userError "missing record cell")
    let some ⟨some (.obj addr),_⟩ := final.cellAt dest | throw (IO.userError "missing object")
    let some field := ReachedRecord.field? final addr u.env "record" "x" | throw (IO.userError "missing x")
    unless field.value == .num 9 do throw (IO.userError "lost the final write to x")
  let dependent := record [.init (.str "x") (.var "moved")]
  refuses (entry [dependent,marker]) (split dependent) "accepted a read before its initializer"
  refuses original (split (record [.init (.str "x") (.num 2)])) "accepted changed candidate initializer"
  let before : Nat × Stmt := (2,.decl .const "prior" (.call (.var "marker") []))
  refuses (entry [before,r,marker]) (entry [before,marker,r]) "generalized a ready-state witness past an unchecked call"
