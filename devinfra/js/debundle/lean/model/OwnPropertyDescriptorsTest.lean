module

import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Runtime.ECMAScript.Premises

public section

open CoreJS

private def world := HostPremises.ecmascript.specialize World.probe
private def objectCtor := Expr.prim (.globalRef "Object") []
private def method := Expr.get objectCtor (.str "getOwnPropertyDescriptors")
private def direct (source : Expr) := Expr.callMethod objectCtor (.str "getOwnPropertyDescriptors") [source]
private def result := Expr.var "descriptors"

private def expect (label : String) (actual expected : Expr) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str label))

private def check (label : String) (body : List Stmt) : IO Unit := do
  match Machine.runProgram world [] 1000 (.single body) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{label}: {reason}")
  | .unknown reason _ => throw (IO.userError s!"{label}: {reason.message}")
  | _ => throw (IO.userError s!"{label}: evaluation did not complete")

private def checkOwnProperties : IO Unit := do
  let source := Expr.var "source"
  let getter := Expr.var "getter"
  let symbol := Expr.get (Expr.prim (.globalRef "Symbol") []) (.str "iterator")
  let accessor := Expr.get result (.str "accessor")
  let original := Expr.obj [
    .proto (.obj [.init (.str "inherited") (.num 99)]),
    .init symbol (.num 7)]
  check "bulk descriptor lookup" [
    .decl .const "source" original,
    .decl .const "getter" (.func (.mk (.fixed "") .normal false [] [.throw (.str "getter ran")])),
    .expr (.prim .defineProperty [source, .str "accessor", .obj [.init (.str "get") getter]]),
    .expr (.prim .defineProperty [source, .str "__proto__", .obj [.init (.str "value") (.num 8)]]),
    .decl .const "saved" method,
    .decl .const "descriptors" (.call (.var "saved") [source]),
    expect "descriptor value of symbol" (.get (.get result symbol) (.str "value")) (.num 7),
    expect "accessor getter identity" (.get accessor (.str "get")) getter,
    expect "accessor setter absence" (.get accessor (.str "set")) .undef,
    expect "non-enumerable property descriptor" (.get accessor (.str "enumerable")) (.bool false),
    expect "inherited property was copied" (.get result (.str "inherited")) .undef,
    expect "result prototype changed"
      (.prim .getPrototypeOf [result]) (.prim .getPrototypeOf [.obj []]),
    expect "missing __proto__ data entry" (.get (.get result (.str "__proto__")) (.str "value")) (.num 8),
    expect "result entry must be enumerable"
      (.get (.prim .getOwnPropertyDescriptor [result, .str "__proto__"]) (.str "enumerable")) (.bool true)]

private def checkOrder : IO Unit := do
  let symbol := Expr.get (Expr.prim (.globalRef "Symbol") []) (.str "iterator")
  let source := Expr.obj [.init (.str "b") (.num 1), .init (.str "20") (.num 2),
    .init symbol (.num 3), .init (.str "a") (.num 4), .init (.str "2") (.num 5)]
  match (Machine.hooks world 100).expr ⟨[], .undef, none⟩ (direct source) (initialState world 1 []) with
  | .ok (.obj addr) state =>
    let expected : List PropertyKey := [.str "2", .str "20", .str "b", .str "a", .symbol (.wellKnown .iterator)]
    unless ((state.objAt addr).map fun o => o.props.map Prod.fst) == some expected do
      throw (IO.userError "result properties were not created in own-key order")
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "own-key order fixture did not return an object")

private def checkPrimitiveInputs : IO Unit := do
  check "boxed string descriptors" [
    .decl .const "descriptors" (direct (.str "😀")),
    expect "first UTF-16 code unit"
      (.get (.get result (.str "0")) (.str "value")) (.str (JSString.ofUnits [0xd83d])),
    expect "second UTF-16 code unit"
      (.get (.get result (.str "1")) (.str "value")) (.str (JSString.ofUnits [0xde00])),
    expect "boxed string length" (.get (.get result (.str "length")) (.str "value")) (.num 2),
    expect "boxed string length is non-enumerable"
      (.get (.get result (.str "length")) (.str "enumerable")) (.bool false)]
  let eval (arg : Expr) :=
    (Machine.hooks world 100).expr ⟨[], .undef, none⟩ (direct arg) (initialState world 1 [])
  for arg in [Expr.null, .undef] do
    match eval arg with
    | .throw (.error .type _) _ => pure ()
    | _ => throw (IO.userError "nullish argument did not throw TypeError")
  for arg in [Expr.num 1, .bool false] do
    match eval arg with
    | .ok (.obj addr) state =>
      unless (state.objAt addr).any (fun o => o.props.isEmpty) do
        throw (IO.userError "a non-string primitive had own descriptors")
    | _ => throw (IO.userError "primitive boxing did not return an object")

def main : IO Unit := do
  checkOwnProperties
  checkOrder
  checkPrimitiveInputs

end
