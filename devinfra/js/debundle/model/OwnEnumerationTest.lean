module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.OwnEnumeration
public import EsmSplit.ESTree.Decode
public import EsmSplit.ESTreeUnits

public section

open CoreJS Lean

private def advance (rest : List OwnEnumeration.Pending) (next : OwnEnumeration.Next) :
    Request × List OwnEnumeration.Pending :=
  (next.1, next.2.toList ++ rest)

private def start (pending : List OwnEnumeration.Pending) (kind : OwnEnumeration.Kind) (args : List WVal) :
    Request × List OwnEnumeration.Pending :=
  match OwnEnumeration.start kind args with
  | some next => advance pending next
  | none => (.unknown "own enumeration requires one modeled object", pending)

private def world : World where
  σ := List OwnEnumeration.Pending
  init := []
  step := fun _ _ _ pending => (.ret .undef, pending)
  hostRef := fun
    | .binding "Symbol", pending => some (.identity "%Symbol%", pending)
    | .property "Object" "entries", pending => some (.identity "Object.entries", pending)
    | .property "Object" "keys", pending => some (.identity "Object.keys", pending)
    | .property "Object" "values", pending => some (.identity "Object.values", pending)
    | _, _ => none
  talk := fun
    | .host "Object.entries" _ args false, pending => start pending .entries args
    | .host "Object.keys" _ args false, pending => start pending .keys args
    | .host "Object.values" _ args false, pending => start pending .values args
    | result, pending :: rest => advance rest (OwnEnumeration.resume pending result)
    | _, [] => (.unknown "unexpected own enumeration conversation", [])

private def run (input : Json) : Except String Json := do
  let source ← ESTree.Decode.program input
  let decoded ← LinkedInput.decodeSingletonSourceNodes (← ESTreeUnits.nodes source) "fixture.mjs"
    (profile := .nodeRecording)
  match Machine.runProgram world [] 300 decoded.program with
  | .ok _ state =>
    unless state.world.state.isEmpty do throw "unfinished own enumeration request"
    return Json.mkObj [("out", toJson state.out)]
  | .unknown reason _ => return Json.mkObj [("unknown", toJson reason.message)]
  | .throw _ _ => throw "own enumeration fixture threw"
  | .fuel => throw "own enumeration fixture exhausted fuel"
  | .violated promise => throw s!"own enumeration fixture violated {promise}"

def main : IO Unit := do
  let line ← (← IO.getStdin).getLine
  let result ← IO.ofExcept (Json.parse line >>= run)
  IO.println result.compress
