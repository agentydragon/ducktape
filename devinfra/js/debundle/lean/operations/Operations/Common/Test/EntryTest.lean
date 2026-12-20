module

import Operations.Common.Entry
import Operations.Test.Fixtures.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def link (rows : List (Nat × String)) :=
  AlignedScalarFixture.decode [("main.mjs", rows.map Prod.fst, String.join (rows.map Prod.snd))]

private def verdict (src dst : List (Nat × String)) (reason : Option String) : IO Unit := do
  let p ← IO.ofExcept (link src)
  let q ← IO.ofExcept (link dst)
  let pair ← IO.ofExcept (checkProbePair p q)
  -- The same ordinary and mixed schedules must still work with a fixed
  -- family, and opaque crossings must keep the same refusal.
  let promised := CommonValidator.checkFor [.ecmascript] pair
  unless promised.toOption.isSome == reason.isNone do
    throw (IO.userError "fixed promises changed the schedule verdict")
  match CommonValidator.check pair, reason with
  | .ok c, none =>
    have _full := (c.exactLayout []).allOutcomes
    have _zero := c.checkpoint World.probe [] 0
    have _normalBound := c.checkpoint World.probe [] 128
    pure ()
  | .error got, some want => unless got == want do throw (IO.userError s!"expected {want}, got {got}")
  | .error e, none => throw (IO.userError e)
  | .ok _, some e => throw (IO.userError s!"expected {e}")

/-- Check IDs against the original occurrences, not array positions. An
intervening independent row can have a higher rank than the actual writer. -/
private def blockers : IO Unit := do
  let a := (41, "const a = 2;")
  let b := (99, "const b = 3;")
  let read := (7, "const c = a;")
  let hostRow := (104, "queueMicrotask(() => 2);")
  for (src,dst,prior,later,kind) in [
      ([a,b,read],[read,a,b],41,7,0),
      ([a,hostRow,b],[b,hostRow,a],41,104,1),
      ([hostRow,a,b],[a,hostRow,b],104,41,2)] do
    let p ← IO.ofExcept (link src)
    let q ← IO.ofExcept (link dst)
    let pair ← IO.ofExcept (checkProbePair p q)
    let .error (.conflict "conflicting schedule" w) := CommonValidator.checkDetailed pair |
      throw (IO.userError "missing frontier conflict")
    let keys := src.map Prod.fst
    let target := dst.map Prod.fst
    unless w.priorKey == prior && w.currentKey == later && w.priorSlot == keys.idxOf prior &&
        w.hit.slot == keys.idxOf later && w.hit.priorRank == target.idxOf prior + 1 &&
        w.hit.rank == target.idxOf later + 1 do throw (IO.userError s!"wrong frontier witness {repr w}")
    match kind, w.hit.hazard with
    | 0, .writeRead key =>
      let some cell := (AlignedScalarRows.row pair prior).env.vars.lookup "a" | throw (IO.userError "missing a")
      unless key == ScalarSchedule.key cell do throw (IO.userError "wrong conflicting cell")
    | 1, .currentOpaque | 2, .priorOpaque => pure ()
    | _, _ => throw (IO.userError s!"wrong frontier hazard {repr w}")

/-- In a forced mixed view, the first inert row is absent from both index
tables. The payload still names the original sparse occurrences. -/
private def projected : IO Unit := do
  let idle := (101, "var idle;")
  let host := (72, "queueMicrotask(() => 0);")
  let lit := (9, "const a = 2;")
  let p ← IO.ofExcept (link [idle,host,lit])
  let q ← IO.ofExcept (link [idle,lit,host])
  let pair ← IO.ofExcept (checkProbePair p q)
  let .error (.conflict "active order conflict" b) :=
      CommonValidator.checkViewDetailed pair (fun _ => .ok (.literal .mixed)) |
    throw (IO.userError "expected an active-order conflict")
  unless (b.priorSlot,b.priorKey,b.hit.priorRank) == (0,72,2) &&
      (b.hit.slot,b.currentKey,b.hit.rank) == (1,9,1) && b.hit.hazard == .priorOpaque do
    throw (IO.userError s!"wrong mixed-view coordinates {repr b}")

/-- A writer in one module and a renamed import in another resolve to the
same cell. Use their actual linked summaries in a proposed inversion; a
reader of the distinct import is the adjacent safe control. -/
private def aliasBounds : IO Unit := do
  let p ← IO.ofExcept (AlignedScalarFixture.decode [
    ("main.mjs", [90,6], "import {source as alias, twin} from './dep.mjs'; const r = alias; const t = twin;"),
    ("dep.mjs", [43,29,71], "export let source = 0; export let twin = 0; const changed = (source = 3);")])
  let pair ← IO.ofExcept (checkProbePair p p)
  -- The identity order passes the scan. Even a continuation that returns
  -- the same message as a frontier failure cannot manufacture a blocker.
  let .error (.other "conflicting schedule") := CommonValidator.checkViewDetailed pair
      (fun _ => .ok (.guarded ⟨fun _ => none, fun _ => .error "conflicting schedule"⟩)) |
    throw (IO.userError "misclassified a proof failure as a scan conflict")
  let row := AlignedScalarRows.row pair
  let some cell := (row 71).env.vars.lookup "source" | throw (IO.userError "missing source binding")
  unless (row 90).env.vars.lookup "alias" == some cell && (row 6).env.vars.lookup "twin" != some cell do
    throw (IO.userError "unexpected alias bindings")
  for (left,right,hazard) in [
      (90,71,some (.readWrite (ScalarSchedule.key cell))),
      (71,90,some (.writeRead (ScalarSchedule.key cell))),
      (43,71,some (.writeWrite (ScalarSchedule.key cell))),
      (6,71,none)] do
    let idx := ScheduleFrontier.ScheduleIndex.ofKeys [left,right] [right,left]
    let ⟨keys⟩ ← IO.ofExcept idx.checkKeys
    let fx := ArithmeticScan.footprint ∘ row ∘ ScheduleFrontier.ScheduleIndex.slot idx.sourceKeys
    match res : idx.scanChecked keys fx "conflict", hazard with
    | .error (.conflict _ b), some want =>
      have _ := ScheduleFrontier.ScheduleIndex.scanChecked_sound res
      unless b.priorKey == left && b.currentKey == right && b.hit.hazard == want do
        throw (IO.userError s!"wrong aliased key {repr b}")
    | .ok _, none => pure ()
    | _, _ => throw (IO.userError "wrong alias verdict")

private def schedules : IO Unit := do
  let a := (41, "const a = 2;")
  let b := (7, "const b = 3;")
  let stop := (29, "throw 'done';")
  let host := (0, "queueMicrotask(() => 2);")
  verdict [a,b,host,stop] [b,a,host,stop] none
  verdict [host,a,b,stop] [host,b,a,stop] none
  let t := (41, "const a = true;")
  let f := (7, "const b = false;")
  let idle := (13, "var idle;")
  verdict [t,f,stop] [f,t,stop] none
  verdict [a,idle,b,stop] [b,a,idle,stop] none
  let read := (7, "const b = a;")
  verdict [a,idle,read,stop] [read,a,idle,stop] (some "conflicting schedule")
  -- The host remains at position 1, but both literal rows cross it.
  verdict [a,host,b,stop] [b,host,a,stop] (some "conflicting schedule")
  verdict [host,a,b,stop] [a,host,b,stop] (some "conflicting schedule")
  verdict [host,a,b,stop] [a,host,b,(29,"throw 'changed';")] (some "candidate row mismatch")
  -- An unchanged named call is opaque even when its source callee is unsupported.
  let call := (10, "const x = a();")
  verdict [a,b,call] [b,a,call] none
  verdict [a,call] [a,call] none

  let mul := (41, "const a = 6 * 7;")
  verdict [mul,b] [b,mul] none
  -- This swap needs arithmetic. Searching for a call past the split would
  -- select an unsupported producer, even though the tail never moves.
  verdict [mul,b,call] [b,mul,call] none
  verdict [mul,b,stop] [b,mul,(29,"throw 'changed';")] (some "candidate row mismatch")
  verdict [mul,b,host,stop] [b,mul,host,stop] none
  verdict [mul,host,b,stop] [b,host,mul,stop] (some "conflicting schedule")

private def aliases : IO Unit := do
  let p ← IO.ofExcept AlignedScalarFixture.sourceProgram
  for redirect in [false,true] do
    let q ← IO.ofExcept (AlignedScalarFixture.targetProgram redirect)
    let pair ← IO.ofExcept (checkProbePair p q)
    let exports ← IO.ofExcept (EntryExports.resolve q.entry pair.after.linked)
    let some cell := exports.lookup "result" | throw (IO.userError "missing result")
    let .ok () s := Machine.runProgram World.probe [] 128 q | throw (IO.userError "startup failed")
    let .ok (.num n) _ := readCell cell s | throw (IO.userError "missing result value")
    unless n == (if redirect then 21 else 14) do throw (IO.userError "wrong import alias")
    if redirect then
      let .error "candidate row mismatch" := CommonValidator.check pair |
        throw (IO.userError "accepted a redirected import in the fixed tail")
    else
      discard <| IO.ofExcept (CommonValidator.check pair)

private def prog (xs : List (Nat × Stmt)) : Program := ⟨"entry", [⟨"entry",[],xs,[]⟩]⟩

public def main : IO Unit := do
  blockers
  projected
  aliasBounds
  schedules
  aliases
  let idle : Nat × Stmt := (13, .varDecl "x")
  let pause : Nat × Stmt := (41, .expr (.prim (.await .discard) [.var "x"]))
  let p := prog [pause,idle]
  let q := prog [idle,pause]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .error "different first machine transition" := CommonValidator.check pair |
    throw (IO.userError "projected away the original machine start")
  let .error (.other "different first machine transition") := CommonValidator.checkDetailed pair |
    throw (IO.userError "reported a scan conflict before checking the original start")
  let .unknown .. := beforeJobs World.probe [] 1 p | throw (IO.userError "expected original pause")
  let .fuel := beforeJobs World.probe [] 1 q | throw (IO.userError "expected one-tick exhaustion")

  let stop : Nat × Stmt := (29, .throw (.num 7))
  let pair ← IO.ofExcept (checkProbePair (prog [stop,idle]) (prog [idle,stop]))
  let cert ← IO.ofExcept (CommonValidator.check pair)
  have _all := (cert.exactLayout []).allOutcomes
  have _one := cert.checkpoint World.probe [] 1
  for x in [prog [stop,idle],prog [idle,stop]] do
    let .throw (.num 7) s := beforeJobs World.probe [] 128 x | throw (IO.userError "lost throw")
    unless s.region == 30 do throw (IO.userError "lost throw region")

  let other : Nat × Stmt := (7,.varDecl "y")
  let pair ← IO.ofExcept (checkProbePair (prog [idle,other]) (prog [other,idle]))
  discard <| IO.ofExcept (CommonValidator.check pair)
  let .fuel := beforeJobs World.probe [] 0 (prog [idle,other]) | throw (IO.userError "lost nonempty source")
