module

import Operations.StringAppendAudit
import Operations.Schedule
import Operations.StartupTransfer

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def exports := [("read", "read"), ("helper", "helper"), ("trace", "trace"), ("twin", "twin")]

private def graph (rows : List (Nat × Stmt)) : Program := ⟨"entry", [⟨"entry", [], rows, exports⟩]⟩

private def split (moved retained : List (Nat × Stmt)) : Program :=
  let names := [("read", "read"), ("helper", "helper")]
  ⟨"entry", [⟨"entry", [⟨"helpers", names⟩], retained, exports⟩, ⟨"helpers", [], moved, names⟩]⟩

/-- Exercise the linked startup consumer with its real boundary. A TDZ row
can prove an adjacent machine equality, but cannot supply two normal traces. -/
private def linkedCut (source target : Program) (blocked : Bool) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair source target)
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let plan := Thunk.mk fun _ => ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  let some [_] := plan.get | throw (IO.userError "expected one scheduled crossing")
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair work.rows).mapError (·.reason))
  let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
  unless (JointDecision.append? work plan boundary).isSome == !blocked do
    throw (IO.userError s!"unexpected linked append verdict: blocked={blocked}")
  if blocked then
    for units in [work.left, work.right] do
      let .throw _ _ := Machine.runUnits 16 units pair.before.ready |
        throw (IO.userError "the shared declaration did not throw")
  else
    for program in [source,target] do
      let .fuel := Machine.runProgram World.probe [] 7 program | throw (IO.userError "append finished early")
      let .ok () s := Machine.runProgram World.probe [] 8 program | throw (IO.userError "append did not finish")
      let some names := CoreJS.LinkedBehavior.exports World.probe program | throw (IO.userError "missing exports")
      let some cell := names.lookup "trace" | throw (IO.userError "missing trace")
      unless s.cellAt cell == some ⟨some (.str "start end"), true⟩ do throw (IO.userError "wrong exported trace")

public def main : IO Unit := do
  let reader := Expr.func (.mk (.fixed "") .arrow false [] [.ret (.var "helper")])
  let constant := Expr.func (.mk (.fixed "") .arrow false [] [.ret (.num 7)])
  let capture : Nat × Stmt := (0, .decl .const "read" reader)
  let seed : Nat × Stmt := (1, .decl .let_ "trace" (.str "start"))
  let append : Nat × Stmt := (2, .expr (.assignOp (.var "trace") .add (.str " end")))
  let helper : Nat × Stmt := (3, .decl .const "helper" constant)
  let twin : Nat × Stmt := (4, .decl .const "twin" constant)
  let tdz : Nat × Stmt := (capture.1, .decl .const "read" (.var "read"))
  for (first, blocked) in [(capture, false), (tdz, true)] do
    linkedCut (graph [first, seed, append, helper, twin])
      (graph [first, seed, helper, append, twin]) blocked
  let p := graph [capture, seed, append, helper, twin]
  let q := split [capture, helper] [seed, append, twin]
  let pair ← IO.ofExcept (checkProbePair p q)
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let plan := Thunk.mk fun _ => ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair work.rows).mapError (·.reason))
  let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
  unless (JointDecision.append? work plan boundary).isSome do
    throw (IO.userError "append comparison did not reach the shared placement")
  if (JointDecision.append? work plan (Thunk.mk fun _ => none)).isSome ||
      (JointDecision.append? work (Thunk.mk fun _ => some [0]) boundary).isSome then
    throw (IO.userError "append placement lost its checked boundary or script")
  -- This placement already received an unconditional machine plan at the
  -- production decision. Preserve that guarantee when selecting the new producer.
  let .ok (.exchanged _ _ _ (.machine _)) := checkLinkedMove [] pair true
    | throw (IO.userError "the projected capture lost its original machine plan")
  let some comparison := MachineStringAppendPlacement.check? pair.before.ready work.left work.right plan
    | throw (IO.userError "expected the checked append placement")
  let s := linkState World.probe [] pair.before.ready
  for n in [:9] do
    have _m := comparison.machine World.probe [] n
    have _a := comparison.runs World.probe [] n
    for units in [work.left, work.right] do
      match Machine.runUnits n units s with
      | .fuel => unless n < 8 do throw (IO.userError "machine exhausted at its threshold")
      | .ok () _ => unless n == 8 do throw (IO.userError "machine finished early")
      | _ => throw (IO.userError "unexpected machine result")
      match runUnits n units s with
      | .fuel => unless n < 3 do throw (IO.userError "audit exhausted at its threshold")
      | .ok () _ => unless n ≥ 3 do throw (IO.userError "audit finished early")
      | _ => throw (IO.userError "unexpected audit result")
  let changed := split [capture, helper] [seed, append, (twin.1, .decl .const "twin" (.num 7))]
  let changedPair ← IO.ofExcept (checkProbePair p changed)
  let changedWork := MachineFamily.prepare changedPair (OrderedMachine.scheduleRows changedPair)
  if changedWork.suffix.get.isOk then throw (IO.userError "accepted changed shared suffix")
  let check := MachineStringAppendPlacement.check? pair.before.ready work.left work.right
  if (check (Thunk.mk fun _ => some [0])).isSome then throw (IO.userError "accepted stale script")
  let [read, init, write, fn] := work.left | throw (IO.userError "missing displaced rows")
  let some cell := fn.env.vars.lookup "helper" | throw (IO.userError "missing control binding")
  let relink (vars : List (Name × Addr)) : LinkedUnit :=
    (write.id, write.stmt, {write.env with vars})
  let hit := fun altered => (MachineStringAppendPlacement.check? pair.before.ready
    [read, init, altered, fn] [read, fn, init, altered] plan).isSome
  if hit (relink (("trace", cell) :: write.env.vars)) then throw (IO.userError "accepted redirected append")
  if hit (relink []) then throw (IO.userError "accepted missing append binding")
  -- A saved script can also start from an already-initialized binding.
  -- Replacing that value invalidates the witness even if the address and
  -- both linked orders are unchanged.
  let .ok () reached := Machine.runUnits 8 [read, init] pair.before.ready
    | throw (IO.userError "setup did not initialize the string")
  let some addr := write.env.vars.lookup "trace" | throw (IO.userError "missing live binding")
  let replay := fun state => (MachineStringAppendPlacement.check? state [write, fn] [fn, write]
    (Thunk.mk fun _ => some [0])).isSome
  unless replay reached do throw (IO.userError "refused already-initialized text")
  if replay (reached.assign addr (.num 1)) then throw (IO.userError "reused a stale text binding")
  -- A hoisted var already contains undefined at link time. It must be
  -- writable when the initializer executes in either order.
  let hoisted : Nat × Stmt := (seed.1, .decl .var "trace" (.str "start"))
  let hoistedPair ← IO.ofExcept (checkProbePair (graph [capture, hoisted, append, helper, twin])
    (split [capture, helper] [hoisted, append, twin]))
  let hw := MachineFamily.prepare hoistedPair (OrderedMachine.scheduleRows hoistedPair)
  let hp := Thunk.mk fun _ => ExchangeScript.scriptFor hw.rows.before.units hw.rows.after.units
  let accepts := fun ready => (MachineStringAppendPlacement.check? ready hw.left hw.right hp).isSome
  unless accepts hoistedPair.before.ready do throw (IO.userError "refused a writable var initializer")
  let _ :: initVarRow :: _ := hw.left | throw (IO.userError "missing var initializer")
  let some varAddr := initVarRow.env.vars.lookup "trace" | throw (IO.userError "missing var binding")
  let .ok (.exchanged _ _ _ (.machine _)) := checkLinkedMove [] hoistedPair true
    | throw (IO.userError "hoisted string seed lost its original machine plan")
  let ready := hoistedPair.before.ready
  let locked := {ready with cells := ready.cells.modify varAddr.region (·.modify varAddr.index fun b => {b with mutable := false})}
  if accepts locked then throw (IO.userError "accepted an immutable var initializer")
  let stash : Nat × Stmt := (capture.1, .opaque 17 [("read", .const)] [] ["helper"]
    (.closures [("read", 0, false)]))
  let op ← IO.ofExcept (checkProbePair (graph [stash, seed, append, helper, twin])
    (split [stash, helper] [seed, append, twin]))
  let checked ← IO.ofExcept (checkLinkedMove [] op true)
  let .exchanged _ (.retained _) _ (.script ..) := checked | throw (IO.userError "lost retained-prefix script")
  let layout : CheckedSchedule [] _ _ := ⟨op, checked.proof⟩
  if layout.checkedFor?.isSome then throw (IO.userError "exposed unconditional retained-prefix startup")
  IO.println s!"historical opaque allOutcomes: {checked.proof.strength == .allOutcomes}"
  for n in [0, 2, 24] do
    let bounded := scheduleBefore? [] (op.before.forWorld World.probe []) (op.after.forWorld World.probe []) n (some layout)
    unless bounded.isSome do throw (IO.userError s!"opaque script refused at {n+8}")
  let ow := MachineFamily.prepare op (OrderedMachine.scheduleRows op)
  let perm := Thunk.mk fun _ => ExchangeScript.scriptFor ow.rows.before.units ow.rows.after.units
  let some proof := MachineStringAppendPlacement.checkRetained? op.before.ready ow.left ow.right perm
    | throw (IO.userError "refused a common retained closure prefix")
  for units in [ow.left, ow.right] do
    for n in [:9] do
      have _ := proof.machine World.probe [] n
      have _ := proof.runs World.probe [] n
      match Machine.runUnits n units op.before.ready with
      | .fuel => unless n < 8 do throw (IO.userError "retained prefix missed machine threshold")
      | .ok () _ => unless n ≥ 8 do throw (IO.userError "retained prefix finished early")
      | _ => throw (IO.userError "unexpected retained-prefix machine exit")
  let [opaqueRow, stringRow, appendRow, pivot] := ow.left | throw (IO.userError "missing retained row")
  let some foreign := stringRow.env.vars.lookup "trace" | throw (IO.userError "missing foreign binding")
  let redirected : LinkedUnit := (opaqueRow.id, opaqueRow.stmt,
    {opaqueRow.env with vars := ("read", foreign) :: opaqueRow.env.vars})
  let invalid := fun (head : LinkedUnit) => (MachineStringAppendPlacement.checkRetained? op.before.ready
    [head, stringRow, appendRow, pivot] [head, pivot, stringRow, appendRow] perm).isSome
  if invalid redirected then throw (IO.userError "retained prefix wrote outside its own region")
  if invalid (opaqueRow.id, .opaque 17 [("read", .const)] [] ["helper"] .world, opaqueRow.env) then
    throw (IO.userError "treated a world callback as retained closure creation")
