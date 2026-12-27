module

import ModelMachineExpr
import CoreJS.Runtime.ECMAScript.Premises
import CoreJS.Runtime.ECMAScript.Startup.Basic

public section

open CoreJS

private def standard : World :=
  HostPremises.ecmascript.startupWorld ECMAScriptStartup.world

private def evaluate (expr : Expr) :=
  CoreJS.ModelTest.runExpr 100 ⟨[], .undef, none⟩ expr (initialState standard 0 [])

private def global (name : String) : Expr := .prim (.globalRef name) []

def main : IO Unit := do
  -- Lodash: `nativeGetSymbols ? ... : stubArray`, where the method has no own call handler here.
  let symbols := Expr.get (global "Object") (.str "getOwnPropertySymbols")
  for (what, expr, expected) in [
      ("!Object.getOwnPropertySymbols", Expr.unary .not symbols, Val.bool false),
      ("!Math", .unary .not (global "Math"), .bool false),
      ("Math == null", .binary .eq (global "Math") .null, .bool false),
      ("undefined == Object.getOwnPropertySymbols", .binary .eq .undef symbols, .bool false)] do
    match evaluate expr with
    | .ok (.ret value) _ => unless value == expected do throw (IO.userError s!"{what} gave the wrong value")
    | _ => throw (IO.userError s!"{what} did not complete")
  -- A host value the realm does not classify still stops.
  match evaluate (.unary .not (.host (.embedder "unclassified"))) with
  | .unknown (.model "host value unclassified is inspected") _ => pure ()
  | _ => throw (IO.userError "an unclassified host value was treated as an object")

end
