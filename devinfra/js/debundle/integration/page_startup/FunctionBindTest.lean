module

public import PageStartup.Page
import CoreJS.Machine.Basic

public section

open CoreJS

private def machineExpr (expression : Expr) : M (PageStartup.page "https://example.test" {}) Val :=
  Machine.run 200 (.expr ⟨[], .undef, none⟩ expression, []) >>= Machine.Ret.val?

private def listener : Expr :=
  .func (.mk (.fixed "listener") .normal false ["type", "flags", "target", "event"] [
    .ret <| .logical .and
      (.binary .strictEq .this .null)
      (.logical .and
        (.binary .strictEq (.var "type") (.str "click"))
        (.logical .and
          (.binary .strictEq (.var "flags") (.num 4))
          (.logical .and
            (.binary .strictEq (.var "target") (.var "targetObject"))
            (.binary .strictEq (.var "event") (.str "event")))))] )

private def reactListenerBind : Expr :=
  .callMethod (.var "listener") (.str "bind")
    [.null, .str "click", .num 4, .var "targetObject"]

private def program : Program :=
  .single [
    .decl .const "targetObject" (.obj []),
    .decl .const "listener" listener,
    .decl .const "bound" reactListenerBind,
    .ite (.call (.var "bound") [.str "event"])
      (.block [])
      (.throw (.str "bound listener lost its null receiver or i.bind(null, t, a, e) arguments")),
    .expr (.prim .defineProperty [
      .var "listener", .str "name", .obj [.init (.str "value") (.num 42)]]),
    .decl .const "boundAgain" reactListenerBind,
    .ite (.binary .strictEq (.get (.var "boundAgain") (.str "name")) (.str "bound "))
      (.block [])
      (.throw (.str "bind coerced a non-string target name")),
    .ite (.binary .strictNe (.var "bound") (.var "boundAgain"))
      (.block [])
      (.throw (.str "bind did not produce a fresh callable identity")),
    .ite (.binary .strictEq (.get (.var "bound") (.str "name")) (.str "bound listener"))
      (.block [])
      (.throw (.str "bound function name")),
    .ite (.binary .strictEq (.get (.var "bound") (.str "length")) (.num 1))
      (.block [])
      (.throw (.str "bound function length")),
    .expr (.callMethod (.host (.embedder "window")) (.str "addEventListener") [.str "click", .var "bound"])]

private def boundApply : M (PageStartup.page "https://example.test" {}) Val := do
  let function ← machineExpr (.func (.mk (.fixed "add") .normal false ["first", "second"]
    [.ret (.binary .add (.var "first") (.var "second"))]))
  let bound ← Machine.call 200 (.host (.intrinsic .«%Function.prototype.bind%»)) function [.null, .num 4]
  let arguments ← machineExpr (.arr [.num 3])
  Machine.call 200 (.host (.intrinsic .«%Function.prototype.apply%»)) bound [.undef, arguments]

private def bindSetPrototypeOf : M (PageStartup.page "https://example.test" {}) (List Val) := do
  let call := Machine.call 200
  let object := Expr.get (.host (.embedder "window")) (.str "Object")
  let target ← machineExpr (.logical .or (.get object (.str "setPrototypeOf")) .null)
  let receiver ← machineExpr (.obj [])
  let parent ← machineExpr (.obj [.init (.str "inherited") (.str "from prototype")])
  let bind ← getProp call target (.str "bind")
  let bound ← call bind target [.undef, receiver]
  let name ← getProp call bound (.str "name")
  let length ← getProp call bound (.str "length")
  let result ← call bound .undef [parent]
  unless result == receiver do
    unknown "bound Object.setPrototypeOf returned a different receiver"
  let inherited ← getProp call receiver (.str "inherited")
  return [name, length, inherited]

private def readReplacedNativeBind : M (PageStartup.page "https://example.test" {}) Val := do
  let call := Machine.call 200
  let prototype ← machineExpr (.prim .getPrototypeOf [listener])
  setProp call prototype (.str "bind") (.num 42)
  let replaced ← getProp call prototype (.str "bind")
  unless replaced == .num 42 do unknown "could not replace Function.prototype.bind"
  let object := Expr.get (.host (.embedder "window")) (.str "Object")
  machineExpr (.get (.get object (.str "setPrototypeOf")) (.str "bind"))

def main : IO Unit := do
  let state := {initialState (PageStartup.page "https://example.test" {}) 1 [] with region := 1}
  match boundApply state with
  | .ok (.num sum) _ =>
    unless sum == 7 do throw (IO.userError "apply lost the bound or supplied argument")
  | .unknown reason _ => throw (IO.userError s!"bound apply was not modeled: {reason}")
  | _ => throw (IO.userError "expected bound apply to return a number")

  match bindSetPrototypeOf state with
  | .ok values _ =>
    unless values == [.str "bound setPrototypeOf", .num 1, .str "from prototype"] do
      throw (IO.userError "bound Object.setPrototypeOf lost its metadata or forwarded arguments")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "bound Object.setPrototypeOf did not return normally")

  match readReplacedNativeBind state with
  | .unknown reason _ =>
    unless reason.message == "cannot verify %Object.setPrototypeOf%.bind after Function.prototype.bind changed" do
      throw (IO.userError reason.message)
  | _ => throw (IO.userError "native bind lookup ignored the replacement on Function.prototype")

  match Machine.runProgram (PageStartup.page "https://example.test" {}) [] 1000 program with
  | .ok _ state =>
    unless state.world.state.base.base.events.calls.size == 1 do
      throw (IO.userError "bound listener was not retained")
    unless state.world.state.base.base.events.arguments[0]?.map (·.listenerKind) == some "function" do
      throw (IO.userError "bound listener was not classified as a function")
  | .throw _ _ => throw (IO.userError "bound listener test threw")
  | .unknown reason _ => throw (IO.userError s!"bound listener test was not modeled: {reason}")
  | .fuel => throw (IO.userError "bound listener test exhausted fuel")
  | .violated promise => throw (IO.userError s!"bound listener test violated: {promise}")
