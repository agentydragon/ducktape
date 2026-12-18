module

import Operations.RecordScalarAudit
import Operations.StartupTransfer
import Operations.Schedule
import EsmSplit.CoreJS.AppendExchangeReplay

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
  let check (width : Nat) (p q : Program) : IO Unit := do
    let pair ← IO.ofExcept (checkProbePair p q)
    let rows := OrderedMachine.scheduleRows pair
    let plan := ExactProjectedSwap.scriptFor rows.before.units rows.after.units
    unless plan == some [width] && (ExactProjectedSwap.checkSchedule pair.before.ready
        rows.before.units rows.after.units plan).isOk do
      throw (IO.userError "expected original literal-prefix replay")
    let checked ← IO.ofExcept (checkLinkedMove [] pair true)
    let .exchanged _ (.recordScalar _) _ _ := checked | throw (IO.userError "prefix bypassed record witness")
    let .behavioral .allOutcomes _ (.machine _) := checked.proof
      | throw (IO.userError "nonempty-prefix record exchange lost its unconditional machine route")
    let work := MachineFamily.prepare pair rows
    let ⟨empty,_,exports⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exports empty))
    let some (saved,⟨seen⟩) := RecordScalar.check? work plan boundary | throw (IO.userError "missing prefix witness")
    have _ := seen.runs World.probe []
    have _ := saved.checked.before World.probe trivial []
    for wrong in [[width-1], [width+1], [0,width]] do
      if (RecordScalar.check? work (some wrong) boundary).isSome then
        throw (IO.userError "accepted wrong cut or multiple exchanges")
    if (RecordScalar.check? work plan (Thunk.mk fun _ => none)).isSome then throw (IO.userError "lost boundary gate")
    if width != 1 then return
    have same := (Res.ok.inj ((link_from_probe pair.before World.probe []).symm.trans pair.before.equation)).2
    for us in [work.left,work.right] do
      let [head,_,_] := us | throw (IO.userError "wrong prefix length")
      let some cell := head.env.vars.lookup "first" | throw (IO.userError "missing prefix destination")
      let .fuel := Machine.runUnits 3 [head] pair.before.ready | throw (IO.userError "prefix finished too early")
      let .ok () mid := Machine.runUnits 4 [head] pair.before.ready | throw (IO.userError "prefix failed")
      let some budget := MachinePrefix.lexicalBudget? pair.before.ready [head]
        | throw (IO.userError "missing lexical prefix budget")
      let other := linkState World.probe [] budget.next
      have runs := LexicalExchange.lexicalRun budget.lexical World.probe []
      have _short : runUnits 1 [head] pair.before.ready = .fuel := by
        simpa [same] using runs 1
      have _first : runUnits 2 [head] pair.before.ready = .ok () other := by
        simpa [same, other] using runs 2
      let .fuel := Machine.runUnits 11 us pair.before.ready | throw (IO.userError "early full run")
      let .ok () last := Machine.runUnits 12 us pair.before.ready | throw (IO.userError "full run failed")
      for state in [mid,other,last] do
        unless (state.cellAt cell).bind Binding.value == some (.num 7) do throw (IO.userError "lost prefix write")
  check 1 (source prior) (target prior)
  check 1 (target prior) (source prior)
  let refused (p q : Program) := do
    let pair ← IO.ofExcept (checkProbePair p q)
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let ⟨empty,_,exports⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exports empty))
    if (RecordScalar.check? work (some [1]) boundary).isSome then throw (IO.userError "accepted mismatched prefix")
  refused (source prior) (target (0,.decl .const "first" (.num 8)))
  let late : Nat × Stmt := (0,.decl .const "first" (.var "marker"))
  refused (source late) (target late)

  -- Each module sees a different scope; the common declarations still write
  -- the same cells. Vary the displacement so no fixed head count can pass.
  for width in [2,4] do
    let pre : List (Nat × Stmt) := (List.range width).map fun i =>
      (i+10, .decl .const s!"seed{i}" (.str "seed"))
    let exports := [("r","r"),("marker","marker")]
    let single : Program := ⟨"entry",[⟨"entry",[],pre ++ [r,m],exports⟩]⟩
    let extracted : Program := ⟨"entry",[
      ⟨"provider",[],pre ++ [m],[("marker","marker")]⟩,
      ⟨"entry",[⟨"provider",[("marker","marker")]⟩],[r],exports⟩]⟩
    check width single extracted
    check width extracted single
