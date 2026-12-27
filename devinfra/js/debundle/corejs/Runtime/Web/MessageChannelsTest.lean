module

import CoreJS.Machine.Basic
import CoreJS.Runtime.Web.MessageChannels

public section

open CoreJS

private def host : World where
  σ := MessageChannels.State
  init := {}
  step := fun _ _ _ state => (.unknown "unexpected primitive host call", state)
  talk := fun message state =>
    (MessageChannels.talk message state).getD (.unknown "unsupported MessageChannel operation", state)
  hostRef := fun
    | .binding "MessageChannel", state => some (.identity (.embedder "MessageChannel"), state)
    | .property (.embedder owner) key, state => (MessageChannels.portRef state owner key).map (·, state)
    | _, _ => none
  hostObject := fun | .embedder name => MessageChannels.identity? name | _ => none
  hostGetValue := fun id key state => do
    let .embedder owner := id | none
    (MessageChannels.getHandler state owner key).map (·, state)
  hostSet := fun id key value state => do
    let .embedder owner := id | none
    MessageChannels.setHandler state owner key value

private def channel (name : String) : Stmt :=
  .decl .const name (.new (.prim (.globalRef "MessageChannel") []) [])

private def port (channel key : String) : Expr := .get (.var channel) (.str key)

private def onmessage (port : Expr) : Expr := .get port (.str "onmessage")

private def setOnmessage (port value : Expr) : Expr := .assign (.member port (.str "onmessage")) value

private def assertEq (label : String) (actual expected : Expr) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str label))

private def assertNe (label : String) (actual expected : Expr) : Stmt :=
  assertEq label (.binary .strictEq actual expected) (.bool false)

private def run (body : List Stmt) := Machine.runProgram host [] 1000 (.single body)

private def checkInitialPorts : IO Unit := do
  let first := port "a" "port1"
  let second := port "a" "port2"
  let fresh := [channel "a", channel "b",
      assertNe "distinct channels" (.var "a") (.var "b"),
      assertEq "port1 identity" first (port "a" "port1"),
      assertEq "port2 identity" second (port "a" "port2"),
      assertNe "ports of the same channel" first second,
      assertNe "ports of different channels" second (port "b" "port1"),
      assertEq "missing handler" (onmessage first) .null]
  let withNull := fresh ++ [.expr (setOnmessage first .null), assertEq "null assignment" (onmessage first) .null]
  for (body, started) in [(fresh, 0), (withNull, 1)] do
    match run body with
    | .ok _ s =>
      unless MessageChannels.count s.world.state == 2 && MessageChannels.started s.world.state == started do
        throw (IO.userError "incorrect port enabled state before or after the first null assignment")
    | .throw (.str label) _ => throw (IO.userError s!"MessageChannel identity assertion failed: {label}")
    | .unknown reason _ => throw (IO.userError reason.message)
    | _ => throw (IO.userError "MessageChannel identity evaluation failed")

private def callback (text : String) : Expr :=
  .func (.mk (.fixed text) .normal false [] [.ret (.str text)])

private def checkCallbacks : IO Unit := do
  let first := port "a" "port2"
  let second := port "b" "port1"
  match run [channel "a", channel "b", .decl .const "initial" (callback "initial"),
      .decl .const "replacement" (callback "replacement"),
      assertEq "assignment value" (setOnmessage first (.var "initial")) (.var "initial"),
      .expr (setOnmessage second (.var "initial")),
      assertEq "same callback on both ports" (onmessage first) (onmessage second),
      assertEq "stored callback is callable" (.call (onmessage first) []) (.str "initial"),
      .expr (setOnmessage first (.var "replacement")),
      assertEq "replacement callback identity" (onmessage first) (.var "replacement"),
      .expr (setOnmessage first .null),
      assertEq "callback removal" (onmessage first) .null,
      assertEq "different port keeps its handler" (onmessage second) (.var "initial")] with
  | .ok _ s =>
    let channels := s.world.state
    unless channels.ports.map (·.enabled) == #[false, true, true, false] &&
        channels.ports.map (·.handler) == #[none, none, some 0, none] && s.world.handed.size == 2 do
      throw (IO.userError "callback replacement or removal lost the port state or canonical handle")
  | .throw (.str label) _ => throw (IO.userError s!"MessagePort callback assertion failed: {label}")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "MessagePort callback evaluation failed")

private def checkUnsupportedWrites : IO Unit := do
  let receiver := port "a" "port1"
  for (value, expected) in [(Expr.num 1, "MessagePort.onmessage primitive assignment requires null"),
      (Expr.obj [], "MessagePort.onmessage needs a callable object")] do
    match run [channel "a", .expr (setOnmessage receiver value)] with
    | .unknown (.world reason) s =>
      unless reason == expected && MessageChannels.count s.world.state == 1 &&
          MessageChannels.started s.world.state == 0 &&
          s.world.state.ports.all (·.handler.isNone) do
        throw (IO.userError "an unsupported assignment changed port state")
    | _ => throw (IO.userError "an unsupported assignment was accepted")
  match run [channel "a", .expr (.callMethod receiver (.str "postMessage") [.str "queued"])] with
  | .unknown (.unansweredHostRef (.property _ "postMessage")) _ => pure ()
  | _ => throw (IO.userError "MessagePort.postMessage was modeled")

def main : IO Unit := do
  checkInitialPorts
  checkCallbacks
  checkUnsupportedWrites

end
