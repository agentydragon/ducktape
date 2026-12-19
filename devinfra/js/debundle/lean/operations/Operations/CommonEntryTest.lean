module

import Operations.CommonEntry
import Operations.AlignedScalarFixture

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
  schedules
  aliases
  let idle : Nat × Stmt := (13, .varDecl "x")
  let pause : Nat × Stmt := (41, .expr (.prim (.await .discard) [.var "x"]))
  let p := prog [pause,idle]
  let q := prog [idle,pause]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .error "different first machine transition" := CommonValidator.check pair |
    throw (IO.userError "projected away the original machine start")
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
