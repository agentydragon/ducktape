module

import EsmSplit.CoreJS.Eval

public section

open CoreJS

private structure Slots where
  content : Option Nat := none
  ready : Bool := false

private def host : World where
  σ := Slots
  init := {}
  step := fun _ _ _ s => (.unknown "unexpected host function", s)
  talk := fun _ s => (.unknown "unexpected opaque code", s)
  hostRef := fun
    | .binding "container", s => some (.identity "container", s)
    | .property "container" "reserved", s => some (.undef, s)
    | _, _ => none
  hostSet := fun
    | "container", "ready", .bool ready, s => some (.ret .undef, {s with ready})
    | _, _, _, _ => none
  hostSetHandle := fun
    | "container", "content", _, true, s => some (.error .type "expected an ordinary object", s)
    | "container", "content", handle, false, s =>
      some (.ret (.bool false), {s with content := some handle})
    | _, _, _, _, _ => none
  hostGetValue := fun
    | "container", "content", s => some ((s.content.map WVal.handle).getD (.prim .undef), s)
    | "container", "ready", s => some (.prim (.bool s.ready), s)
    | "container", "reserved", s => some (.prim (.bool true), s)
    | "container", "badHandle", s => some (.handle 0, s)
    | _, _, _ => none

private def container := Expr.prim (.globalRef "container") []

private def get (key : String) : Expr := .get container (.str key)

private def assign (key : String) (value : Expr) : Expr :=
  .assign (.member container (.str key)) value

private def expect (label : String) (actual expected : Expr) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str label))

private def checkRoundTrip : IO Unit := do
  let payload := Expr.var "payload"
  let body := [
    expect "absent content" (get "content") .undef,
    expect "ambient observation takes precedence" (get "reserved") .undef,
    .decl .const "payload" (.obj [.init (.str "count") (.num 1)]),
    expect "assignment result" (assign "content" payload) payload,
    .expr (assign "content" payload),
    expect "read identity" (get "content") payload,
    .expr (.assign (.member (get "content") (.str "count")) (.num 2)),
    expect "mutation through the read value" (.get payload (.str "count")) (.num 2),
    .expr (assign "ready" (.bool true)),
    expect "primitive readback" (get "ready") (.bool true)]
  match runProgram host [] 1000 (.single body) with
  | .ok _ s =>
    unless s.world.handed.size == 1 && s.world.state.content == some 0 && s.world.state.ready do
      throw (IO.userError "host assignments did not reuse the handle and preserve private state")
  | .throw (.str label) _ => throw (IO.userError s!"host assignment assertion failed: {label}")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "host assignment run failed")

private def checkStops : IO Unit := do
  let state : State host := { initialState host 1 [] with region := 1 }
  let run (e : Expr) : Res host Val := evalExpr 50 ⟨[], .undef, none⟩ e state
  match run (assign "unmodeled" (.obj [])) with
  | .unknown (.model "an object is written to a property of host value container") s =>
    unless s.world.state.content.isNone do
      throw (IO.userError "a declined write changed the host slot")
  | _ => throw (IO.userError "an unmodeled object write was accepted")
  match run (get "unmodeled") with
  | .unknown (.unansweredHostRef (.property "container" "unmodeled")) _ => pure ()
  | _ => throw (IO.userError "an unmodeled read was accepted")
  match run (get "badHandle") with
  | .unknown (.model "the world names an object it was not handed") _ => pure ()
  | _ => throw (IO.userError "a host read forged a heap handle")
  let callback := Expr.func (.mk (.fixed "callback") .normal false [] [.ret .undef])
  match run (assign "content" callback) with
  | .throw (.error .type "expected an ordinary object") s =>
    unless s.world.state.content.isNone do
      throw (IO.userError "a throwing setter changed the host slot")
  | _ => throw (IO.userError "the world did not receive the callable object metadata")

def main : IO Unit := do
  checkRoundTrip
  checkStops

end
