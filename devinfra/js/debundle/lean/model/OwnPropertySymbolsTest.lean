module

import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def world := HostPremises.ecmascript.specialize World.probe
private def objectCtor := Expr.prim (.globalRef "Object") []
private def method := Expr.get objectCtor (.str "getOwnPropertySymbols")
private def result := Expr.var "symbols"

private def expect (label : String) (actual expected : Expr) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str label))

private def checkOwnSymbols : IO Unit := do
  let source := Expr.var "source"
  let fresh := Expr.var "fresh"
  let registered := Expr.var "registered"
  let constructor := Expr.prim (.globalRef "Symbol") []
  let iterator := Expr.get constructor (.str "iterator")
  let inherited := Expr.get constructor (.str "toStringTag")
  let getter := Expr.func (.mk (.fixed "") .normal false [] [.throw (.str "getter ran")])
  let body : List Stmt := [
    .decl .const "fresh" (.call constructor [.str "fresh"]),
    .decl .const "registered" (.callMethod constructor (.str "for") [.str "registered"]),
    .decl .const "source" (.obj [
      .proto (.obj [.init inherited (.num 1)]),
      .init fresh (.num 2), .init (.str "0") (.num 3), .init iterator (.num 4)]),
    .expr (.prim .defineProperty [source, registered, .obj [.init (.str "get") getter]]),
    .decl .const "saved" method,
    expect "typeof the native method" (.unary .typeof (.var "saved")) (.str "function"),
    .decl .const "symbols" (.call (.var "saved") [source]),
    expect "only own symbol keys" (.get result (.str "length")) (.num 3),
    expect "fresh symbol identity and order" (.get result (.str "0")) fresh,
    expect "well-known symbol identity and order" (.get result (.str "1")) iterator,
    expect "non-enumerable registered symbol" (.get result (.str "2")) registered,
    expect "result is an array" (.callMethod (.prim (.globalRef "Array") []) (.str "isArray") [result]) (.bool true),
    expect "result is freshly allocated"
      (.binary .strictEq result (.callMethod objectCtor (.str "getOwnPropertySymbols") [source])) (.bool false)]
  match Machine.runProgram true world [] 1000 (.single body) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{reason}")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "own symbol lookup did not complete")

private def checkPrimitiveInputs : IO Unit := do
  let eval (args : List Expr) :=
    evalExpr 100 ⟨[], .undef, none⟩ (.call method args) (initialState world 1 [])
  for args in [[], [Expr.null], [.undef]] do
    match eval args with
    | .throw (.error .type _) _ => pure ()
    | _ => throw (IO.userError "nullish argument did not throw TypeError")
  for arg in [Expr.str "text", .num 1, .bool false] do
    match eval [arg] with
    | .ok (.obj a) state =>
      unless (state.objAt a).any (fun o => o.array && o.props.length == 1) do
        throw (IO.userError "primitive boxing did not return an empty array")
    | _ => throw (IO.userError "primitive boxing did not complete")

private def checkProxyReflection : IO Unit := do
  let proxy (handler : Expr) := Expr.new (.prim (.globalRef "Proxy") [])
    [.obj [.init (.str "ordinary") (.num 1)], handler]
  let names := Expr.get objectCtor (.str "getOwnPropertyNames")
  let ownKeys := Expr.get (.prim (.globalRef "Reflect") []) (.str "ownKeys")
  let token := Expr.get (.prim (.globalRef "Symbol") []) (.str "iterator")
  let trap := Expr.func (.mk (.fixed "") .normal true [] [.ret (.arr [token, .str "virtual"])])
  for (query, count, activeCount, first) in
      [(method, 0, 1, token), (names, 1, 1, Expr.str "virtual"), (ownKeys, 1, 2, token)] do
    let body := [
      Stmt.decl .const "symbols" (.call query [proxy (.obj [])]),
      expect "wrong key count" (.get result (.str "length")) (.num count),
      expect "wrong first key" (.get result (.str "0")) (if count == 0 then .undef else .str "ordinary")]
    match Machine.runProgram true world [] 1000 (.single body) with
    | .ok .. => pure ()
    | _ => throw (IO.userError "key reflection did not forward through an empty handler")
    let custom := proxy (.obj [.init (.str "ownKeys") trap])
    let active := [
      Stmt.decl .const "symbols" (.call query [custom]),
      expect "filtered count" (.get result (.str "length")) (.num activeCount),
      expect "filtered key" (.get result (.str "0")) first]
    match Machine.runProgram true world [] 1000 (.single active) with
    | .ok .. => pure ()
    | _ => throw (IO.userError "key reflection did not call the custom ownKeys trap")
  let frozen : Obj := { proto := none, props := [("locked", .data .undef false false false)], extensible := false }
  match checkProxyKeys frozen ["locked"], checkProxyKeys frozen ["locked", "extra"] with
  | .ok _, .error (.error .type _) => pure ()
  | _, _ => throw (IO.userError "a frozen target requires an exact key set")

def main : IO Unit := do
  checkOwnSymbols
  checkPrimitiveInputs
  checkProxyReflection

end
