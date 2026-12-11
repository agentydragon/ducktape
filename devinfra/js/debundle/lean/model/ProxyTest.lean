module

import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def world := HostPremises.ecmascript.specialize World.probe
private def constructor := Expr.prim (.globalRef "Proxy") []
private def target := Expr.var "target"
private def handler := Expr.var "handler"
private def wrapper := Expr.var "wrapper"

private def expect (message : String) (actual expected : Expr) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str message))

private def withProxy (body : List Stmt) : List Stmt :=
  let fn : Expr := .func (.mk (.fixed "") .normal true ["arg"] [
    .ret (.binary .add (.get .this (.str "tag")) (.var "arg"))])
  let trap : Expr := .func (.mk (.fixed "") .normal true ["object", "key", "receiver"] [
    expect "get trap this" .this handler,
    expect "get trap target" (.var "object") target,
    expect "get trap key" (.var "key") (.str "answer"),
    expect "get trap receiver" (.var "receiver") wrapper,
    .ret (.num 42)])
  [.decl .const "target" fn, .decl .const "handler" (.obj [.init (.str "get") trap]),
    .decl .const "wrapper" (.new constructor [target, handler])] ++ body

private def checkResults : IO Unit := do
  let receiver := Expr.var "receiver"
  let readThis := Func.mk (.fixed "") .normal true [] [.ret .this]
  let targetWithGetter := Expr.obj [.getter (.str "self") readThis]
  let withoutTrap := Expr.var "withoutTrap"
  let isArray (v : Expr) := Expr.callMethod (.prim (.globalRef "Array") []) (.str "isArray") [v]
  let program := withProxy [
    expect "proxy around array" (isArray (.new constructor [.arr [], handler])) (.bool true),
    expect "proxy around function" (isArray wrapper) (.bool false),
    expect "proxy has a fresh identity" (.binary .strictEq wrapper target) (.bool false),
    expect "proxy preserves callable brand" (.unary .typeof wrapper) (.str "function"),
    expect "proxy property read" (.get wrapper (.str "answer")) (.num 42),
    .decl .const "receiver" (.obj [.init (.str "run") wrapper, .init (.str "tag") (.num 10)]),
    expect "call keeps receiver and argument" (.callMethod receiver (.str "run") [.num 2]) (.num 12),
    .decl .const "withoutTrap" (.new constructor [targetWithGetter, .obj []]),
    expect "forwarded getter keeps the proxy receiver" (.get withoutTrap (.str "self")) withoutTrap]
  match runProgram world [] 1000 (.single program) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown reason _ => throw (IO.userError s!"Proxy behavior stopped: {reason}")
  | _ => throw (IO.userError "Proxy behavior did not complete")

private def checkUnsupported : IO Unit := do
  let program := withProxy [.expr (.hasProp (.str "answer") wrapper)]
  match runProgram world [] 1000 (.single program) with
  | .unknown (.model "unsupported Proxy property operation") _ => pure ()
  | _ => throw (IO.userError "Proxy presence test did not stop")

private def checkGetInvariant : IO Unit := do
  let lock := Expr.prim .defineProperty [target, .str "key", .obj [
    .init (.str "value") (.num 1), .init (.str "configurable") (.bool false),
    .init (.str "writable") (.bool false)]]
  let trap := Expr.func (.mk (.fixed "") .normal true [] [.expr lock, .ret (.num 2)])
  let program : List Stmt := [
    .decl .const "target" (.obj [.init (.str "key") (.num 1)]),
    .decl .const "handler" (.obj [.init (.str "get") trap]),
    .decl .const "wrapper" (.new constructor [target, handler]),
    .expr (.get wrapper (.str "key"))]
  match runProgram world [] 1000 (.single program) with
  | .throw (.error .type "Proxy get violates target property invariants") _ => pure ()
  | _ => throw (IO.userError "Proxy get did not check the descriptor after the trap")

private def checkTargetDescriptors : IO Unit := do
  let displayKey : DisplayKey := ⟨0, "original"⟩
  let state := { initialState world 1 [(displayKey, "renamed")] with region := 1 }
  let targetName : Obj := {
    proto := some functionProto
    props := [(.str "name", .named displayKey false false false)] }
  let view : Obj := {
    proto := none
    integerView := some ⟨"bytes", 1, .uint8⟩
    props := [(.str "fixed", .data (.num 1) false false false)] }
  let check (target : Obj) (key : String) (result : Val) : M world Val := do
    proxyCheckGet (← alloc target) (.str key) result
  for (target, key, result) in [(targetName, "name", Val.str "renamed"),
      (view, "0", .num 9), (view, "1", .num 9)] do
    match check target key result state with
    | .ok v _ => unless v == result do throw (IO.userError s!"wrong trap result for {key}")
    | _ => throw (IO.userError s!"legal trap result rejected for {key}")
  for (target, key, result) in [(targetName, "name", Val.str "original"), (view, "fixed", .num 9)] do
    match check target key result state with
    | .throw (.error .type _) _ => pure ()
    | _ => throw (IO.userError s!"expected TypeError for {key}")

private def checkForwardedGetReachesProxyPrototype : IO Unit := do
  let protoTrap := Expr.func (.mk (.fixed "") .normal true ["target", "key", "receiver"] [
    .ret (.var "receiver")])
  let program : List Stmt := [
    .decl .const "proto" (.new constructor [.obj [], .obj [.init (.str "get") protoTrap]]),
    .decl .const "target" (.callMethod (.prim (.globalRef "Object") []) (.str "create") [
      .var "proto"]),
    .decl .const "wrapper" (.new constructor [.var "target", .obj []]),
    expect "forwarded get reaches proxy in target prototype"
      (.binary .strictEq (.get (.var "wrapper") (.str "answer")) (.var "wrapper")) (.bool true)]
  match runProgram world [] 1000 (.single program) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown reason _ => throw (IO.userError s!"Proxy prototype read stopped: {reason}")
  | _ => throw (IO.userError "Proxy prototype read did not complete")

private def checkHandlerGetReachesProxyPrototype : IO Unit := do
  let getMethod := Expr.func (.mk (.fixed "") .normal true ["target", "key", "receiver"] [
    .ret (.var "receiver")])
  let inheritedGet := Expr.func (.mk (.fixed "") .normal true ["target", "key", "receiver"] [
    .ret getMethod])
  let program : List Stmt := [
    .decl .const "proto" (.new constructor [.obj [], .obj [.init (.str "get") inheritedGet]]),
    .decl .const "handler" (.callMethod (.prim (.globalRef "Object") []) (.str "create") [
      .var "proto"]),
    .decl .const "target" (.obj []),
    .decl .const "wrapper" (.new constructor [.var "target", .var "handler"]),
    expect "handler get lookup reaches inherited proxy"
      (.binary .strictEq (.get (.var "wrapper") (.str "answer")) (.var "wrapper")) (.bool true)]
  match runProgram world [] 1000 (.single program) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown reason _ => throw (IO.userError s!"Proxy handler lookup stopped: {reason}")
  | _ => throw (IO.userError "Proxy handler lookup did not complete")

private def nestedProxy : Nat → Expr
  | 0 => .obj []
  | n + 1 => .new constructor [
      .callMethod (.prim (.globalRef "Object") []) (.str "create") [nestedProxy n], .obj []]

private def checkProxyGetDispatchLimit : IO Unit := do
  let program : List Stmt := [.expr (.get (nestedProxy (proxyGetDispatchLimit + 1)) (.str "answer"))]
  match runProgram world [] 1000 (.single program) with
  | .unknown (.model "Proxy get dispatch limit exceeded") _ => pure ()
  | _ => throw (IO.userError "Proxy get did not report the nested dispatch limit")

def main : IO Unit := do
  checkResults
  checkUnsupported
  checkGetInvariant
  checkTargetDescriptors

  checkForwardedGetReachesProxyPrototype
  checkHandlerGetReachesProxyPrototype
  checkProxyGetDispatchLimit

end
