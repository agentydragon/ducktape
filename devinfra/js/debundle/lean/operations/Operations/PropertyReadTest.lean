module

import Operations.StableRead
import Operations.PropertyRead
import Operations.StartupTransfer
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

private def checkReachedPrefix : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair (prefixed false) (prefixed true))
  let rows := OrderedMachine.scheduleRows pair
  let ready := pair.before.ready
  let a := rows.before.units
  let b := rows.after.units
  let plan := some [1]
  let .error original := StableRead.check [] ready a b plan | throw (IO.userError "unexpected raw exchange")
  let .ok (.raw _) := StableRead.check [.ecmascript] ready a b plan
    | throw (IO.userError "descriptor after active prefix used substituted rows")
  unless original.units == [1,2] do throw (IO.userError "wrong denied crossing")
  if (StableRead.check [.ecmascript] ready a a plan).isOk then throw (IO.userError "accepted wrong target")
  let published ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
  let .exchanged _ (.ordinary _) _ _ := published
    | throw (IO.userError "prefixed descriptor was classified as a record rotation")
  let layout : CheckedSchedule [.ecmascript] _ _ := ⟨pair, published.proof⟩
  unless layout.checkedFor?.isSome && layout.proof.strength == .allOutcomes do
    throw (IO.userError "missing admitted transfer after the shared seed")

private def checkRotation : IO Unit := do
  let rotate (flip : Bool) : Program :=
    let a : Nat × Stmt := (0, .decl .const "seed" (.num 7))
    let b : Nat × Stmt := (1, .decl .const "marker" (.bool true))
    let c : Nat × Stmt := (2, .decl .var "saved" capture)
    ⟨"entry", [⟨"entry", [], if flip then [c,a,b] else [a,b,c], [("out", "saved")]⟩]⟩
  for flip in [false, true] do
    let pair ← IO.ofExcept (checkProbePair (rotate flip) (rotate !flip))
    let rows := OrderedMachine.scheduleRows pair
    let work := MachineFamily.prepare pair rows
    let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
    let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
    let positions := if flip then [0,1] else [1,0]
    let check := fun promises steps => JointDecision.capture? promises work
      (Thunk.mk fun _ => some (.ofList steps)) boundary
    let .ok (.raw _) := StableRead.check [.ecmascript] pair.before.ready rows.before.units rows.after.units (some positions)
      | throw (IO.userError "rotation used substituted rows")
    let some placed := check [.ecmascript] positions | throw (IO.userError "missing rotation")
    let replay := fun ps steps =>
      StableRead.check ps pair.before.ready rows.before.units rows.after.units (some steps)
    for wrong in [[], [0], [1], positions.reverse, positions ++ [2]] do
      if (check [.ecmascript] wrong).isSome || (replay [.ecmascript] wrong).isOk then
        throw (IO.userError s!"accepted {wrong}")
    let owner := StableIntrinsic.objectDefineProperty.binding.identity.handle
    for write in [HostRef.binding "Object", .property owner "defineProperty"] do
      let ⟨filtered, _⟩ := HostPromise.withoutReads [write] [.ecmascript]
      if filtered.isEmpty then throw (IO.userError "filter removed even unrelated observations")
      for ps in [[], filtered] do
        if (check ps positions).isSome || (replay ps positions).isOk then
          throw (IO.userError "rotation without the effective property promise")
        if let .ok published := checkLinkedMove ps pair true then
          let denied : CheckedSchedule ps _ _ := ⟨pair, published.proof⟩
          if denied.checkedFor?.isSome || denied.proof.strength == .allOutcomes then
            throw (IO.userError "installed a rotation without its promise")
    let move ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
    let layout : CheckedSchedule [.ecmascript] _ _ := ⟨pair, move.proof⟩
    unless layout.checkedFor?.isSome && layout.proof.strength == .allOutcomes do
      throw (IO.userError "missing installed all-budget rotation")
    have _drained := fun w hw d fuel => MachineCheckpoint.transfer (placed.checked.before w hw d fuel)

private def checkMixed : IO Unit := do
  -- The first two scalars cross without a host read. Moving seed past
  -- saved then requires the descriptor in the state reached after marker.
  let rotate (flip : Bool) : Program :=
    let a : Nat × Stmt := (0, .decl .const "seed" (.num 7))
    let b : Nat × Stmt := (1, .decl .const "marker" (.bool true))
    let c : Nat × Stmt := (2, .decl .var "saved" capture)
    ⟨"entry", [⟨"entry", [], if flip then [b,c,a] else [a,b,c], [("out", "saved")]⟩]⟩
  for flip in [false, true] do
    let pair ← IO.ofExcept (checkProbePair (rotate flip) (rotate !flip))
    let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
    let positions := if flip then [1,0] else [0,1]
    let replay := fun ps steps => MachineCapture.script? ps pair.before.ready work.left work.right steps
    unless (replay [.ecmascript] positions).isSome do throw (IO.userError "missing mixed rotation")
    let ⟨filtered, _⟩ := HostPromise.withoutReads [.binding "Object"] [.ecmascript]
    if (replay filtered positions).isSome || (replay [.ecmascript] positions.reverse).isSome then
      throw (IO.userError "mixed rotation lost its promise or target")
    let move ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
    let .behavioral .allOutcomes (.machine _) (.conditional family ..) := move.proof
      | throw (IO.userError "mixed rotation lost the admitted machine proof")
    have _drained := fun w hw d fuel => MachineCheckpoint.transfer (family.before w hw d fuel)

public def main : IO Unit := do
  checkReachedPrefix
  checkRotation
  checkMixed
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
          (JointDecision.capture? [] work (Thunk.mk fun _ => some (.ofList [0])) boundary).isSome then
        throw (IO.userError "accepted property read without the required promise")
      unless (StableRead.check [.ecmascript] ready a b (some [0])).isOk do
        throw (IO.userError "missing exchange on original property rows")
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
