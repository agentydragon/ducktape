module

import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.Runtime.ECMAScript.Premises

public section

open CoreJS

private def world := HostPremises.ecmascript.specialize World.probe
private def errorInspectionWorld : World :=
  { world with
    errorRealm := some .chromium,
    hostRef := fun ref state =>
      if ref == .binding "TypeError" then
        some (.identity (NativeErrorKind.identity .type), state)
      else
        world.hostRef ref state }
private def constructor := Expr.prim (.globalRef "Proxy") []

private def expect (message : String) (actual expected : Expr) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str message))

private def checkSetTrapArguments : IO Unit := do
  let trap := Expr.func (.mk (.fixed "") .normal true ["target", "key", "value", "receiver"] [
    expect "set trap this" .this (.var "handler"),
    expect "set trap target" (.var "target") (.var "targetObject"),
    expect "set trap key" (.var "key") (.str "answer"),
    expect "set trap value" (.var "value") (.num 2),
    expect "set trap receiver" (.var "receiver") (.var "wrapper"),
    .expr (.assign (.member .this (.str "called")) (.bool true)),
    .ret (.num 1)])
  let program : List Stmt := [
    .decl .const "targetObject" (.obj []),
    .decl .const "handler" (.obj [.init (.str "set") trap]),
    .decl .const "wrapper" (.new constructor [.var "targetObject", .var "handler"]),
    .expr (.assign (.member (.var "wrapper") (.str "answer")) (.num 2)),
    expect "set trap was called" (.get (.var "handler") (.str "called")) (.bool true)]
  match Machine.runProgram true world [] 1000 (.single program) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown reason _ => throw (IO.userError s!"Proxy set stopped: {reason}")
  | _ => throw (IO.userError "Proxy set trap did not complete")

private def checkForwarding : IO Unit := do
  let program : List Stmt := [
    .decl .const "targetObject" (.obj [.init (.str "answer") (.num 1)]),
    .decl .const "wrapper" (.new constructor [.var "targetObject", .obj []]),
    .expr (.assign (.member (.var "wrapper") (.str "answer")) (.num 2)),
    expect "proxy forwards writes to an existing property"
      (.get (.var "targetObject") (.str "answer")) (.num 2),
    .expr (.assign (.member (.var "wrapper") (.str "created")) (.num 3)),
    expect "proxy forwards new properties to its target"
      (.get (.var "targetObject") (.str "created")) (.num 3)]
  match Machine.runProgram true world [] 1000 (.single program) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown reason _ => throw (IO.userError s!"Proxy forwarding stopped: {reason}")
  | _ => throw (IO.userError "Proxy set did not forward to its target")

private def checkTargetPrototypeProxy : IO Unit := do
  let trap := Expr.func (.mk (.fixed "") .normal true ["target", "key", "value", "receiver"] [
    expect "inherited set trap receiver" (.var "receiver") (.var "wrapper"),
    .ret (.bool true)])
  let program : List Stmt := [
    .decl .const "protoHandler" (.obj [.init (.str "set") trap]),
    .decl .const "proxyProto" (.new constructor [.obj [], .var "protoHandler"]),
    .decl .const "targetObject" (.callMethod (.prim (.globalRef "Object") []) (.str "create") [
      .var "proxyProto"]),
    .decl .const "wrapper" (.new constructor [.var "targetObject", .obj []]),
    .expr (.assign (.member (.var "wrapper") (.str "answer")) (.num 2))]
  match Machine.runProgram true world [] 1000 (.single program) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown reason _ => throw (IO.userError s!"Proxy target prototype stopped: {reason}")
  | _ => throw (IO.userError "Proxy target prototype set trap did not complete")

private def checkInheritedHandlerSet : IO Unit := do
  let trap := Expr.func (.mk (.fixed "") .normal true ["target", "key", "value", "receiver"] [
    .expr (.assign (.member .this (.str "called")) (.bool true)),
    .ret (.bool true)])
  let program : List Stmt := [
    .decl .const "handlerPrototype" (.obj [.init (.str "set") trap]),
    .decl .const "handler" (.callMethod (.prim (.globalRef "Object") []) (.str "create") [
      .var "handlerPrototype"]),
    .decl .const "targetObject" (.obj []),
    .decl .const "wrapper" (.new constructor [.var "targetObject", .var "handler"]),
    .expr (.assign (.member (.var "wrapper") (.str "answer")) (.num 2)),
    expect "inherited set method is called with handler as this"
      (.get (.var "handler") (.str "called")) (.bool true)]
  match Machine.runProgram true world [] 1000 (.single program) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown reason _ => throw (IO.userError s!"Proxy handler lookup stopped: {reason}")
  | _ => throw (IO.userError "inherited Proxy set trap did not complete")

private def checkSetInvariants : IO Unit := do
  let trap := Expr.func (.mk (.fixed "") .normal true ["target", "key", "value", "receiver"] [
    .ret (.bool true)])
  let lock := Expr.prim .defineProperty [.var "targetObject", .str "fixed", .obj [
    .init (.str "value") (.num 1), .init (.str "writable") (.bool false),
    .init (.str "configurable") (.bool false)]]
  let program : List Stmt := [
    .decl .const "targetObject" (.obj [.init (.str "fixed") (.num 1)]),
    .expr lock,
    .decl .const "handler" (.obj [.init (.str "set") trap]),
    .decl .const "wrapper" (.new constructor [.var "targetObject", .var "handler"]),
    .expr (.assign (.member (.var "wrapper") (.str "fixed")) (.num 2))]
  match Machine.runProgram true world [] 1000 (.single program) with
  | .throw (.error .type "Proxy set violates target property invariants") _ => pure ()
  | _ => throw (IO.userError "Proxy set did not enforce a fixed target value")

/-- A caught invariant error retains its internal kind and message, but is not yet an inspectable JS Error object. -/
private def checkCaughtInvariantErrorInspection : IO Unit := do
  let trap := Expr.func (.mk (.fixed "") .normal true ["target", "key", "value", "receiver"] [
    .ret (.bool true)])
  let define := Expr.prim .defineProperty [
    .var "targetObject", .str "fixed", .obj [
      .init (.str "value") (.num 1), .init (.str "writable") (.bool false),
      .init (.str "configurable") (.bool false)]]
  let setup : List Stmt := [
    .decl .const "targetObject" (.obj [.init (.str "fixed") (.num 1)]),
    .expr define,
    .decl .const "handler" (.obj [.init (.str "set") trap]),
    .decl .const "wrapper" (.new constructor [.var "targetObject", .var "handler"])]
  let observations : List (String × Expr × String) := [
    ("name", .get (.var "caught") (.str "name"), "a property of an engine error"),
    ("instanceof", .prim .instanceOf [.var "caught", .prim (.globalRef "TypeError") []],
      "instanceof on an unmodeled object")]
  for (label, observation, expected) in observations do
    let program := setup ++ [.tryCatch
      (.expr (.assign (.member (.var "wrapper") (.str "fixed")) (.num 2)))
      (some "caught") (.expr observation)]
    match Machine.runProgram true errorInspectionWorld [] 1000 (.single program) with
    | .unknown (.model why) _ =>
      unless why == expected do
        throw (IO.userError s!"caught Proxy TypeError {label} stopped for an unexpected reason: {why}")
    | .unknown why _ =>
      throw (IO.userError s!"caught Proxy TypeError {label} stopped outside the model: {why}")
    | .throw (.error kind message) _ =>
      throw (IO.userError s!"caught Proxy TypeError {label} escaped as {reprStr kind}: {message}")
    | .throw _ _ => throw (IO.userError s!"caught Proxy TypeError {label} escaped as a non-error value")
    | .ok _ _ => throw (IO.userError s!"caught Proxy TypeError {label} completed instead of stopping as unknown")
    | .fuel => throw (IO.userError s!"caught Proxy TypeError {label} exhausted evaluation fuel")
    | .violated promise => throw (IO.userError s!"caught Proxy TypeError {label} violated {promise}")

private def checkFalseTrapResult : IO Unit := do
  let trap := Expr.func (.mk (.fixed "") .normal true ["target", "key", "value", "receiver"] [
    .ret (.num 0)])
  let program : List Stmt := [
    .decl .const "targetObject" (.obj []),
    .decl .const "handler" (.obj [.init (.str "set") trap]),
    .decl .const "wrapper" (.new constructor [.var "targetObject", .var "handler"]),
    .expr (.assign (.member (.var "wrapper") (.str "answer")) (.num 2))]
  match Machine.runProgram true world [] 1000 (.single program) with
  | .throw (.error .type _) _ => pure ()
  | _ => throw (IO.userError "a falsy Proxy set result did not reject strict assignment")

private def nestedProxy : Nat → Expr
  | 0 => .obj []
  | n + 1 => .new constructor [
      .callMethod (.prim (.globalRef "Object") []) (.str "create") [nestedProxy n], .obj []]

private def checkSetDispatchLimit : IO Unit := do
  let program : List Stmt := [
    .expr (.assign (.member (nestedProxy (proxySetDispatchLimit + 1)) (.str "answer")) (.num 1))]
  match Machine.runProgram true world [] 1000 (.single program) with
  | .unknown (.model "Proxy set dispatch limit exceeded") _ => pure ()
  | _ => throw (IO.userError "Proxy set did not report the nested dispatch limit")

def main : IO Unit := do
  checkSetTrapArguments
  checkForwarding
  checkTargetPrototypeProxy
  checkInheritedHandlerSet
  checkSetInvariants
  checkCaughtInvariantErrorInspection
  checkFalseTrapResult
  checkSetDispatchLimit

end
