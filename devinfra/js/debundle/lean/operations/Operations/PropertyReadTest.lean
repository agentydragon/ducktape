module

import Operations.PropertyRead
import Operations.StartupTransfer
import Operations.JointPlacement
import EsmSplit.CoreJS.AppendExchangeReplay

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
  unless layout.checkedFor?.isSome && layout.proof.strength == .allOutcomes do
    throw (IO.userError "missing admitted transfer after the shared seed")

public def main : IO Unit := do
  checkProjectedPrefix
  let w := HostPremises.ecmascript.specialize World.probe
  have admitted : HostPromise.Worlds [.ecmascript] w := by
    intro p hp
    obtain rfl := List.mem_singleton.mp hp
    exact HostPremises.ecmascript.satisfied_specialize World.probe
  let marker := Stmt.decl .const "marker" (.bool true)
  let angle := Expr.get (.prim (.globalRef "Math") []) (.str "PI")
  let spacing := Stmt.decl .const "spacing" (.num 3)
  for (read, kind, peer, value) in [(capture, DeclKind.var, marker, Val.host Object.definePropertyHandle),
      (angle, DeclKind.const, spacing, StableIntrinsic.standardMathPI.property.value.val)] do
    for flip in [false,true] do
      let pair ← IO.ofExcept (checkProbePair (program flip peer read kind) (program (!flip) peer read kind))
      let rows := OrderedMachine.scheduleRows pair
      let work := MachineFamily.prepare pair rows
      let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
      let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
      let a := rows.before.units
      let b := rows.after.units
      let ready := pair.before.ready
      if (ExactProjectedSwap.checkSchedule ready a b (some [0])).isOk ||
          (StableRead.check [] ready a b (some [0])).isOk ||
          (JointDecision.capture? [] work boundary).isSome then
        throw (IO.userError "fixture no longer requires property projection")
      unless (StableRead.check [.ecmascript] ready a b (some [0])).isOk do
        throw (IO.userError "original projected exchange missing")
      if (PropertyRead.check? [] work boundary).isSome then throw (IO.userError "missing effective promise")
      let published ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
      let layout : CheckedSchedule [.ecmascript] _ _ := ⟨pair, published.proof⟩
      unless layout.checkedFor?.isSome && layout.proof.strength == .allOutcomes do
        throw (IO.userError "missing admitted property transfer")
      let _ ← IO.ofExcept (checkBeforeJobs admitted (pair.before.forWorld w []) (pair.after.forWorld w []) 40 (some layout))
      let some (saved, ⟨facts⟩) := PropertyRead.check? [.ecmascript] work boundary
        | throw (IO.userError "property proof missing")
      have _prefix := facts.comparison.machine w admitted []
      have _drained (n : Nat) := MachineCheckpoint.transfer (saved.checked.before w admitted [] n)
      let some (_, env) := pair.before.linked.head? | throw (IO.userError "missing entry")
      let some addr := env.vars.lookup "saved" | throw (IO.userError "missing export")
      -- Each order is the source once. The all-fuel exchange covers its partner.
      let start := linkState w [] ready
      let .fuel := Machine.runUnits 9 a start | throw (IO.userError "machine finished at nine")
      let .ok () done := Machine.runUnits 10 a start | throw (IO.userError "machine exhausted at ten")
      unless done.cellAt addr == some ⟨some value, kind == .var⟩ do
        throw (IO.userError "wrong captured property or destination mutability")
  let write := Stmt.expr (.assign (.member (.prim (.globalRef "Object") []) (.str "defineProperty")) (.num 0))
  for flip in [false,true] do
    let pair ← IO.ofExcept (checkProbePair (program flip write) (program (!flip) write))
    if let .ok checked := checkLinkedMove [.ecmascript] pair true then
      if checked.proof.strength == .allOutcomes then throw (IO.userError "crossed a conflicting host write")
