module

import Operations.PropertyReadAudit
import Operations.StartupTransfer
import Operations.JointPlacement

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def capture := Expr.get (.prim (.globalRef "Object") []) (.str "defineProperty")

private def program (flip : Bool) (peer : Stmt) (read := capture) : Program :=
  let a : Nat × Stmt := (0, peer)
  let b : Nat × Stmt := (1, .decl .var "saved" read)
  ⟨"entry", [⟨"entry", [], if flip then [b,a] else [a,b], [("out","saved")]⟩]⟩

public def main : IO Unit := do
  let w := HostPremises.ecmascript.specialize World.probe
  have admitted : HostPromise.Worlds [.ecmascript] w := by
    intro p hp
    obtain rfl := List.mem_singleton.mp hp
    exact HostPremises.ecmascript.satisfied_specialize World.probe
  let marker := Stmt.decl .const "marker" (.bool true)
  for flip in [false,true] do
    let pair ← IO.ofExcept (checkProbePair (program flip marker) (program (!flip) marker))
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
    let a := rows.before.units
    let b := rows.after.units
    let ready := pair.before.ready
    if (ExactProjectedSwap.checkSchedule ready a b (some [0])).isOk ||
        (StableRead.check [] ready a b (some [0])).isOk ||
        (JointDecision.capture? [.ecmascript] work boundary).isSome then
      throw (IO.userError "fixture no longer requires property projection")
    unless (StableRead.check [.ecmascript] ready a b (some [0])).isOk do
      throw (IO.userError "original projected exchange missing")
    if (PropertyRead.check? [] work boundary).isSome then throw (IO.userError "missing effective promise")
    let published ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
    let layout : CheckedSchedule [.ecmascript] _ _ := ⟨pair, published.proof⟩
    let .behavioral .allOutcomes _ (.script ..) := layout.proof
      | throw (IO.userError "property capture changed its startup route")
    if layout.checkedFor?.isSome then throw (IO.userError "published an unconditional budget")
    let l := pair.before.forWorld w []
    let r := pair.after.forWorld w []
    let _ ← IO.ofExcept (checkBeforeJobs admitted l r 40 (some layout))
    let some (saved, ⟨facts⟩) := PropertyRead.check? [.ecmascript] work boundary
      | throw (IO.userError "property proof missing")
    have _ := saved.extendRuns facts.runs w admitted []
    have _ := saved.checked.before w admitted []
    let some (_, env) := pair.before.linked.head? | throw (IO.userError "missing entry")
    let some addr := env.vars.lookup "saved" | throw (IO.userError "missing export")
    for units in [a,b] do
      let start := linkState w [] ready
      let .fuel := runUnits 3 units start | throw (IO.userError "property read finished at three")
      let .ok () final := runUnits 4 units start | throw (IO.userError "property read exhausted at four")
      let .fuel := Machine.runUnits 9 units start | throw (IO.userError "machine finished at nine")
      let .ok () done := Machine.runUnits 10 units start | throw (IO.userError "machine exhausted at ten")
      for cell in [done.cellAt addr, final.cellAt addr] do
        let some ⟨some (.host Object.definePropertyHandle), true⟩ := cell
          | throw (IO.userError "lost property identity or writable destination")
  let write := Stmt.expr (.assign (.member (.prim (.globalRef "Object") []) (.str "defineProperty")) (.num 0))
  for flip in [false,true] do
    let pair ← IO.ofExcept (checkProbePair (program flip write) (program (!flip) write))
    if let .ok checked := checkLinkedMove [.ecmascript] pair true then
      if checked.proof.strength == .allOutcomes then throw (IO.userError "crossed a conflicting host write")
