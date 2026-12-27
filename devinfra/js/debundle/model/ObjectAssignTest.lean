module

public import CoreJS.HostContract.NodeGlobals
public import CoreJS.Machine.Basic
public import CoreJS.Modules.LinkedInput
public import CoreJS.Runtime.ECMAScript.Object.Assign
public import ESTree.Decode
public import ESTree.Units

public section

open CoreJS Lean

private def advance (rest : List ObjectAssign.Pending) (next : ObjectAssign.Next) :
    Request × List ObjectAssign.Pending :=
  (next.1, next.2.toList ++ rest)

private def world : World where
  σ := List ObjectAssign.Pending
  init := []
  step := fun _ _ _ pending => (.ret .undef, pending)
  talk := fun
    | .host (.intrinsic .«%Object.assign%») _ args false, pending =>
      match ObjectAssign.start args with
      | some next => advance pending next
      | none => (.unknown "Object.assign needs a modeled target object", pending)
    | result, pending :: rest => advance rest (ObjectAssign.resume pending result)
    | _, [] => (.unknown "unexpected Object.assign conversation", [])

private def run (input : Json) : Except String Json := do
  let source ← ESTree.Decode.program input
  let decoded ← LinkedInput.decodeSingletonSourceNodes (← ESTree.Units.nodes source) "fixture.mjs"
    (profile := .openWorldReferences)
  match Machine.runProgram (NodeGlobals.extend world) [] 400 decoded.program with
  | .ok _ state =>
    unless state.world.state.base.1.isEmpty do throw "unfinished Object.assign request"
    return Json.mkObj [("out", toJson state.out)]
  | .throw (.error .type _) state =>
    unless state.world.state.base.1.isEmpty do throw "unfinished Object.assign request after throw"
    return Json.mkObj [("out", toJson state.out), ("threw", toJson "TypeError")]
  | .unknown reason _ => return Json.mkObj [("unknown", toJson reason.message)]
  | .throw _ _ => throw "unexpected uncaught throw in Object.assign fixture"
  | .fuel => throw "Object.assign fixture exhausted fuel"
  | .violated promise => throw s!"Object.assign fixture violated {promise}"

def main : IO Unit := do
  let line ← (← IO.getStdin).getLine
  let result ← IO.ofExcept (Json.parse line >>= run)
  IO.println result.compress
