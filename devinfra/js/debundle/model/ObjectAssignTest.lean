module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Assign
public import EsmSplit.ESTree.Decode
public import EsmSplit.ESTreeUnits

public section

open CoreJS Lean

private def advance (rest : List ObjectAssign.Pending) (next : ObjectAssign.Next) :
    Request × List ObjectAssign.Pending :=
  (next.1, next.2.toList ++ rest)

private def world : World where
  σ := List ObjectAssign.Pending
  init := []
  step := fun _ _ _ pending => (.ret .undef, pending)
  hostRef := fun
    | .binding "Symbol", pending => some (.identity "%Symbol%", pending)
    | .property "Object" "assign", pending => some (.identity "Object.assign", pending)
    | _, _ => none
  talk := fun
    | .host "Object.assign" _ args false, pending =>
      match ObjectAssign.start args with
      | some next => advance pending next
      | none => (.unknown "Object.assign needs a modeled target object", pending)
    | result, pending :: rest => advance rest (ObjectAssign.resume pending result)
    | _, [] => (.unknown "unexpected Object.assign conversation", [])

private def run (input : Json) : Except String Json := do
  let source ← ESTree.Decode.program input
  let decoded ← LinkedInput.decodeSingletonSourceNodes (← ESTreeUnits.nodes source) "fixture.mjs"
    (profile := .nodeRecording)
  match Machine.runProgram world [] 400 decoded.program with
  | .ok _ state =>
    unless state.world.state.isEmpty do throw "unfinished Object.assign request"
    return Json.mkObj [("out", toJson state.out)]
  | .throw (.error .type _) state =>
    unless state.world.state.isEmpty do throw "unfinished Object.assign request after throw"
    return Json.mkObj [("out", toJson state.out), ("threw", toJson "TypeError")]
  | .unknown reason _ => return Json.mkObj [("unknown", toJson reason.message)]
  | .throw _ _ => throw "unexpected uncaught throw in Object.assign fixture"
  | .fuel => throw "Object.assign fixture exhausted fuel"
  | .violated promise => throw s!"Object.assign fixture violated {promise}"

def main : IO Unit := do
  let line ← (← IO.getStdin).getLine
  let result ← IO.ofExcept (Json.parse line >>= run)
  IO.println result.compress
