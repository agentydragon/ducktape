module

import Operations.Machine.Capture
import Operations.Schedule.Capture
import Operations.PropertyRead
import Operations.Startup.Transfer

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
  let .error original := MachineExchange.checkStepsFor (LinkedExchange.step? ready) a b (some [1])
    | throw (IO.userError "unexpected unconditional exchange")
  unless (MachineCapture.script? [.ecmascript] ready a b [1]).isSome do
    throw (IO.userError "lost descriptor after active prefix")
  unless original.units == [1,2] do throw (IO.userError "wrong denied crossing")
  if (MachineCapture.script? [.ecmascript] ready a a [1]).isSome then throw (IO.userError "accepted wrong target")
  let published ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
  let .exchanged _ _ _ := published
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
    let check := fun promises => Compose.checkFor? promises (fun _ hw => hw) work boundary
    let replay := fun ps steps =>
      MachineCapture.script? ps pair.before.ready rows.before.units rows.after.units steps
    unless (replay [.ecmascript] positions).isSome do
      throw (IO.userError "lost rotation on original rows")
    let some placed := check [.ecmascript] | throw (IO.userError "missing rotation")
    for wrong in [[], [0], [1], positions.reverse, positions ++ [2]] do
      if (replay [.ecmascript] wrong).isSome then
        throw (IO.userError s!"accepted {wrong}")
    let owner := StableIntrinsic.objectDefineProperty.binding.identity.handle
    for write in [HostRef.binding "Object", .property owner "defineProperty"] do
      let ⟨filtered, _⟩ := HostPromise.withoutReads [write] [.ecmascript]
      if filtered.isEmpty then throw (IO.userError "filter removed even unrelated observations")
      for ps in [[], filtered] do
        if (check ps).isSome || (replay ps positions).isSome then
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
    let .behavioral (.conditional family ..) := move.proof
      | throw (IO.userError "mixed rotation lost the admitted machine proof")
    have _drained := fun w hw d fuel => MachineCheckpoint.transfer (family.before w hw d fuel)

private def checkEntryOutput : IO Unit := do
  let log := Expr.callMethod (.prim (.globalRef "console") []) (.str "log") [.str "first"]
  let input := Program.single [
    .expr (.assign (.member (.prim (.globalRef "console") []) (.str "log")) .undef),
    .expr log, .decl .var "saved" (.get (.prim (.globalRef "Math") []) (.str "min"))]
  let .ok linked _ := link input (initialState World.probe input.regions []) | throw (IO.userError "missing link")
  let [store,output,read] := unitsOf linked | throw (IO.userError "missing capture rows")
  let conflicts := Schedule.captureConflicts [.ecmascript]
  unless (conflicts [output,read] [read,output]).isEmpty do
    throw (IO.userError "lost a promised read across entry output")
  if (conflicts [store,output,read] [store,read,output]).isEmpty then
    throw (IO.userError "assumed a replaced logger was still an entry output")

private def checkIndependentReads : IO Unit := do
  let read := Expr.get (.prim (.globalRef "Object") []) (.str "freeze")
  let ps := [HostPromise.ecmascript, .intrinsic .objectDefineProperty, .intrinsic .objectFreeze]
  let peer := Stmt.expr (.prim (.globalRef "report") [])
  for flip in [false, true] do
    let pair ← IO.ofExcept (checkProbePair (program flip peer read) (program (!flip) peer read))
    let rows := OrderedMachine.scheduleRows pair
    let conflicts := Schedule.captureConflicts ps rows.before.full rows.after.full
    let remaining := (HostPromise.withoutReads (conflicts.map (·.read)) ps).1
    let methods := HostPromise.intrinsics remaining
    unless methods.contains .objectDefineProperty && !methods.contains .objectFreeze do
      throw (IO.userError "a displaced capture must invalidate only its own method")

private def checkAliasedStore : IO Unit := do
  let ps := [HostPromise.ecmascript, .intrinsic .objectDefineProperty, .intrinsic .objectFreeze]
  let read := Expr.get (.var "copy") (.str "freeze")
  let p := Program.single [
    .decl .var "root" (.prim (.globalRef "Object") []),
    .decl .var "copy" (.var "root"),
    .decl .var "before" read,
    .expr (.assign (.member (.var "root") (.str "freeze")) .undef),
    .decl .var "after" read]
  let .ok linked _ := link p (initialState World.probe p.regions []) | throw (IO.userError "missing link")
  let units := unitsOf linked
  let [root,copy,first,store,last] := units | throw (IO.userError "missing alias rows")
  let kept := fun id => HostPromise.intrinsics (HostPromise.withoutReads (writtenBefore ps units id) ps).1
  unless (kept first.id).contains .objectFreeze && !(kept last.id).contains .objectFreeze &&
      (kept last.id).contains .objectDefineProperty do
    throw (IO.userError "aliased write invalidated the wrong capture")
  let conflicts := Schedule.captureConflicts ps units [root,copy,store,first,last]
  unless conflicts.any (fun c => c.method == .objectFreeze) do
    throw (IO.userError "lost a capture crossing an aliased write")

public def main : IO Unit := do
  checkAliasedStore
  checkEntryOutput
  checkIndependentReads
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
      if (MachineCapture.script? [] ready a b [0]).isSome ||
          (Compose.checkFor? [] (fun _ hw => hw) work boundary).isSome then
        throw (IO.userError "accepted property read without the required promise")
      unless (MachineCapture.script? [.ecmascript] ready a b [0]).isSome do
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
