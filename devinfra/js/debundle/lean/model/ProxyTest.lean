module

import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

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
  match Machine.runProgram true world [] 1000 (.single program) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown reason _ => throw (IO.userError s!"Proxy behavior stopped: {reason}")
  | _ => throw (IO.userError "Proxy behavior did not complete")

private def checkUnsupported : IO Unit := do
  let program := withProxy [.expr (.hasProp (.str "answer") wrapper)]
  match Machine.runProgram true world [] 1000 (.single program) with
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
  match Machine.runProgram true world [] 1000 (.single program) with
  | .throw (.error .type "Proxy get violates target property invariants") _ => pure ()
  | _ => throw (IO.userError "Proxy get did not check the descriptor after the trap")

private def checkTargetDescriptors : IO Unit := do
  let displayKey : DisplayKey := ⟨0, "original"⟩
  let initial := { initialState ECMAScriptStartup.world 1 [(displayKey, "renamed")] with region := 1 }
  let ctor := Val.obj (integerViewConstructor .uint8)
  let .ok (.obj addr) state := Machine.construct true 100 ctor ctor [.num 1] initial
    | throw (IO.userError "could not allocate the proxy target")
  let .ok () state := writeObj addr (fun o =>
      { o with props := setOwn o.props (.str "fixed") (.data (.num 1) false false false) }) state
    | throw (IO.userError "could not install fixed property")
  let targetName : Obj := {
    proto := some functionProto
    props := [(.str "name", .named displayKey false false false)] }
  let .ok named state := alloc targetName state | throw (IO.userError "could not allocate named target")
  for (target, key, result) in [(named, "name", Val.str "renamed"),
      (addr, "0", .num 9), (addr, "1", .num 9)] do
    match proxyCheckGet target (.str key) result state with
    | .ok v _ => unless v == result do throw (IO.userError s!"wrong trap result for {key}")
    | _ => throw (IO.userError s!"legal trap result rejected for {key}")
  for (target, key, result) in [(named, "name", Val.str "original"), (addr, "fixed", .num 9)] do
    match proxyCheckGet target (.str key) result state with
    | .throw (.error .type _) _ => pure ()
    | _ => throw (IO.userError s!"expected TypeError for {key}")

private def nestedProxy : Nat → Expr
  | 0 => .obj [.init (.str "answer") (.num 42)]
  | n + 1 => .new constructor [.obj [.proto (nestedProxy n)], .obj []]

private def checkGetDispatchLimit : IO Unit := do
  -- Proxy [[Get]] with an absent trap forwards to the target (ECMA-262
  -- #sec-proxy-object-internal-methods-and-internal-slots-get-p-receiver).
  -- Give the machine enough fuel to isolate the model's Proxy dispatch limit.
  let run := fun depth =>
    let read := Expr.get (nestedProxy depth) (.str "answer")
    Machine.run true 4096 (.expr ⟨[], .undef, none⟩ read, []) (initialState world 0 [])
  match run proxyGetDispatchLimit with
  | .ok (.val (.num n)) _ => unless n == 42 do throw (IO.userError "lost the inherited data property")
  | _ => throw (IO.userError "Proxy get exhausted its budget before the final ordinary read")
  match run (proxyGetDispatchLimit + 1) with
  | .unknown (.model "Proxy get dispatch limit exceeded") _ => pure ()
  | _ => throw (IO.userError "Proxy get did not report the nested dispatch limit")

def main : IO Unit := do
  checkGetDispatchLimit
  checkResults
  checkUnsupported
  checkGetInvariant
  checkTargetDescriptors

end
