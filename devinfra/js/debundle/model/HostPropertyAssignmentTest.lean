module

import CoreJS.Machine.Basic
import ModelMachineExpr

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
    | .binding "container", s => some (.identity (.embedder "container"), s)
    | .property (.embedder "container") "reserved", s => some (.undef, s)
    | _, _ => none
  hostSet := fun
    | .embedder "container", "ready", .prim (.bool ready), s => some (.ret .undef, {s with ready})
    | .embedder "container", "content", .handle _ true, s => some (.error .type "expected an ordinary object", s)
    | .embedder "container", "content", .handle handle false, s =>
      some (.ret (.bool false), {s with content := some handle})
    | _, _, _, _ => none
  hostGetValue := fun
    | .embedder "container", "content", s => some ((s.content.map WVal.handle).getD (.prim .undef), s)
    | .embedder "container", "ready", s => some (.prim (.bool s.ready), s)
    | .embedder "container", "reserved", s => some (.prim (.bool true), s)
    | .embedder "container", "badHandle", s => some (.handle 0, s)
    | _, _, _ => none

private def randomWorld (available : Bool) (reply : HostResult) : World where
  σ := Nat
  init := 0
  step := fun _ _ _ state => (reply, state + 1)
  talk := fun _ state => (.unknown "unexpected opaque code", state)
  hostRef := fun
    | .binding "Math", state => some (.identity IntrinsicName.math, state)
    | .property IntrinsicName.math "random", state =>
      if available then some (.identity IntrinsicName.mathRandom, state) else none
    | _, _ => none

private def fallbackWorld : World where
  σ := List HostRef
  init := []
  step := fun _ _ _ state => (.unknown "unexpected host function", state)
  talk := fun _ state => (.unknown "unexpected opaque code", state)
  hostGetValue := fun owner key state =>
    some (.prim .undef, state ++ [.property owner key])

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
  match Machine.runProgram host [] 1000 (.single body) with
  | .ok _ s =>
    unless s.world.handed.size == 1 && s.world.state.content == some 0 && s.world.state.ready do
      throw (IO.userError "host assignments did not reuse the handle and preserve private state")
  | .throw (.str label) _ => throw (IO.userError s!"host assignment assertion failed: {label}")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "host assignment run failed")

private def checkStops : IO Unit := do
  let state : State host := { initialState host 1 [] with region := 1 }
  let run (e : Expr) : Res host Val :=
    CoreJS.ModelTest.runValue 50 ⟨[], .undef, none⟩ e state
  match run (assign "unmodeled" (.obj [])) with
  | .unknown (.model "an object is written to a property of host value container") s =>
    unless s.world.state.content.isNone do
      throw (IO.userError "a declined write changed the host slot")
  | _ => throw (IO.userError "an unmodeled object write was accepted")
  match run (get "unmodeled") with
  | .unknown (.unansweredHostRef (.property (.embedder "container") "unmodeled")) _ => pure ()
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

private def checkReplyRoutes : IO Unit := do
  let world := fallbackWorld
  let initial := initialState world 1 []
  match readObservedRef (.binding "missing") initial with
  | .unknown (.unansweredHostRef (.binding "missing")) state =>
    unless (show List HostRef from state.world.state).isEmpty do
      throw (IO.userError "a property fallback answered a binding read")
  | _ => throw (IO.userError "a property fallback was accepted for a binding read")
  match readObservedRef (.property (.embedder "ambient") "value") initial with
  | .ok .undef state =>
    unless (show List HostRef from state.world.state) == [.property (.embedder "ambient") "value"] do
      throw (IO.userError "a legal property fallback lost its state update")
  | _ => throw (IO.userError "a legal property fallback was not accepted")

private def checkReadReplies : IO Unit := do
  let target : Expr := .obj []
  let random := Expr.callMethod (.prim (.globalRef "Math") []) (.str "random") []
  let getter := Expr.func (.mk (.fixed "readRandom") .normal false [] [.ret random])
  let descriptor := Expr.obj [.init (.str "get") getter]
  let body := [
    .decl .const "target" target,
    .expr (.prim .defineProperty [.var "target", .str "answer", descriptor]),
    .decl .const "answer" (.get (.var "target") (.str "answer")),
    expect "undefined is a value reply" (.var "answer") .undef]
  let run (available : Bool) (reply : HostResult) :=
    Machine.runProgram (randomWorld available reply) [] 1000 (.single body)
  match run false (.ret .undef) with
  | .unknown (.unansweredHostRef (.property owner key)) s =>
    unless owner == IntrinsicName.math && key == "random" && (show Nat from s.world.state) == 0 do
      throw (IO.userError "an unavailable getter read was accepted or called the host")
  | _ => throw (IO.userError "an unavailable host property was accepted")
  match run true (.unknown "Math.random was declined") with
  | .unknown (.world "Math.random was declined") s =>
    unless (show Nat from s.world.state) == 1 do
      throw (IO.userError "a declined host reply lost its state transition")
  | _ => throw (IO.userError "a declined host reply was accepted")
  match run true (.ret .undef) with
  | .ok () s =>
    unless (show Nat from s.world.state) == 1 do
      throw (IO.userError "an undefined return lost its state transition")
  | _ => throw (IO.userError "an explicit undefined host reply was not accepted")
  match run true (.throw (.str "random threw")) with
  | .throw (.str "random threw") s =>
    unless (show Nat from s.world.state) == 1 do
      throw (IO.userError "a throwing host reply lost its state transition")
  | _ => throw (IO.userError "a throwing host reply was accepted as a value")

/-- This host models a writable Object.hasOwn with a replacement
function. A fresh read must return its handle while the saved value still
dispatches the original intrinsic. -/
private def writableObject : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ s => (.unknown "unexpected primitive call", s)
  talk := fun _ s => (.unknown "unexpected opaque call", s)
  hostRef := fun
    | .binding "Object", s => some (.identity IntrinsicName.object, s)
    | _, _ => none
  hostGetValue := fun
    | IntrinsicName.object, "hasOwn", s => some ((s.map WVal.handle).getD (.host Object.hasOwnHandle), s)
    | _, _, _ => none
  hostSet := fun
    | IntrinsicName.object, "hasOwn", .handle handle true, _ => some (.ret .undef, some handle)
    | _, _, _, _ => none

private def checkSavedHasOwn : IO Unit := do
  let ctor := Expr.prim (.globalRef "Object") []
  let key := Expr.str "hasOwn"
  let replacement := Expr.func (.mk (.fixed "replacement") .normal false [] [.ret (.bool false)])
  let args := [Expr.obj [.init (.str "x") (.num 1)], .str "x"]
  let body := [
    .decl .const "owns" (.get ctor key),
    .expr (.assign (.member ctor key) replacement),
    expect "replacement ignored" (.callMethod ctor key args) (.bool false),
    expect "saved method lost" (.call (.var "owns") args) (.bool true)]
  match Machine.runProgram writableObject [] 1000 (.single body) with
  | .ok _ s =>
    unless (show Option Nat from s.world.state).isSome do
      throw (IO.userError "the replacement was never stored")
  | .throw (.str label) _ => throw (IO.userError s!"Object.hasOwn check failed for {label}")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "Object.hasOwn replacement run failed")
  for nullish in [Expr.null, .undef] do
    let call := Expr.callMethod ctor key [nullish, .obj []]
    match Machine.runProgram writableObject [] 1000 (.single [.expr call]) with
    | .throw (.error .type _) _ => pure ()
    | _ => throw (IO.userError "Object.hasOwn must throw TypeError before converting the key")

def main : IO Unit := do
  checkRoundTrip
  checkSavedHasOwn
  checkStops
  checkReplyRoutes
  checkReadReplies

end
