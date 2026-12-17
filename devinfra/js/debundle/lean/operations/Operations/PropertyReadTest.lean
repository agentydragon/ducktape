module

import Operations.PropertyReadAudit
import Operations.StartupTransfer
import Operations.JointPlacement

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def capture := Expr.get (.prim (.globalRef "Object") []) (.str "defineProperty")

private def program (flip : Bool) (peer : Stmt) (read := capture) (kind := DeclKind.var) : Program :=
  let a : Nat × Stmt := (0, peer)
  let b : Nat × Stmt := (1, .decl kind "saved" read)
  ⟨"entry", [⟨"entry", [], if flip then [b,a] else [a,b], [("out","saved")]⟩]⟩

private def prefixed (flip : Bool) : Program :=
  let seed : Nat × Stmt := (0, .decl .const "seed" (.num 7))
  let marker : Nat × Stmt := (1, .decl .const "marker" (.bool true))
  let saved : Nat × Stmt := (2, .decl .var "saved" capture)
  ⟨"entry", [⟨"entry", [], seed :: (if flip then [saved, marker] else [marker, saved]), [("out", "saved")]⟩]⟩

private def checkProjectedPrefix : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair (prefixed false) (prefixed true))
  let rows := OrderedMachine.scheduleRows pair
  let ready := pair.before.ready
  let a := rows.before.units
  let b := rows.after.units
  let plan := some [1]
  let .error original := StableRead.check [] ready a b plan | throw (IO.userError "unexpected raw exchange")
  let .ok (.projected _) := StableRead.check [.ecmascript] ready a b plan
    | throw (IO.userError "descriptor after active prefix needs projected exchange")
  -- The projected exchange can cross the pair, but cannot produce the original order.
  let .error refusal := StableRead.check [.ecmascript] ready a a plan
    | throw (IO.userError "accepted wrong target")
  unless original.units == [1, 2] && original.units == refusal.units && original.reason == refusal.reason do
    throw (IO.userError "projected retry masked the raw exchange refusal")
  let published ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
  let .exchanged _ (.ordinary _) _ _ := published
    | throw (IO.userError "prefixed descriptor was classified as a record rotation")
  let layout : CheckedSchedule [.ecmascript] _ _ := ⟨pair, published.proof⟩
  let .behavioral .allOutcomes _ (.script ..) := layout.proof
    | throw (IO.userError "prefixed descriptor lost its script route")

public def main : IO Unit := do
  checkProjectedPrefix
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

  -- The const capture uses its TDZ cell as an initializer, not a var write.
  let angle := Expr.get (.prim (.globalRef "Math") []) (.str "PI")
  let spacing := Stmt.decl .const "spacing" (.num 3)
  for flip in [false,true] do
    let pair ← IO.ofExcept (checkProbePair (program flip spacing angle .const) (program (!flip) spacing angle .const))
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
    let start := linkState w [] pair.before.ready
    let checked ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
    let layout : CheckedSchedule [.ecmascript] _ _ := ⟨pair, checked.proof⟩
    let .behavioral .allOutcomes _ (.script ..) := layout.proof
      | throw (IO.userError "lexical property changed its startup route")
    if layout.checkedFor?.isSome then throw (IO.userError "lexical property exposed all-fuel startup")
    if (PropertyRead.check? [] work boundary).isSome then throw (IO.userError "unpromised Math.PI")
    if (StableRead.check [] pair.before.ready work.left work.right (some [0])).isOk ||
        (ExactProjectedSwap.checkSchedule pair.before.ready work.left work.right (some [0])).isOk then
      throw (IO.userError "Math.PI exchange no longer requires projection")
    unless (StableRead.check [.ecmascript] pair.before.ready work.left work.right (some [0])).isOk do
      throw (IO.userError "missing lexical property projection")
    let some (saved, ⟨facts⟩) := PropertyRead.check? [.ecmascript] work boundary
      | throw (IO.userError "lexical property was not certified")
    have _ := saved.extendRuns facts.runs w admitted []
    let some (_, env) := pair.before.linked.head? | throw (IO.userError "missing entry")
    let some addr := env.vars.lookup "saved" | throw (IO.userError "missing angle")
    for units in [work.left,work.right] do
      let .fuel := Machine.runUnits 9 units start | throw (IO.userError "early lexical machine write")
      let .ok () t := Machine.runUnits 10 units start | throw (IO.userError "missing lexical machine write")
      let .fuel := runUnits 3 units start | throw (IO.userError "early lexical evaluator write")
      let .ok () u := runUnits 4 units start | throw (IO.userError "missing lexical evaluator write")
      for cell in [t.cellAt addr,u.cellAt addr] do
        unless (cell.bind Binding.value) == some StableIntrinsic.standardMathPI.property.value.val do
          throw (IO.userError "wrong value for Math.PI")
