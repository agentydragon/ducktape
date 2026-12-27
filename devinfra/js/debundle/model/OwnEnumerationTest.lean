module

public import CoreJS.HostContract.NodeGlobals
public import CoreJS.Machine.Basic
public import CoreJS.Modules.LinkedInput
public import CoreJS.Runtime.ECMAScript.Object.OwnEnumeration
public import ESTree.Decode
public import ESTree.Units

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
  talk := fun
    | .host (.intrinsic .«%Object.entries%») _ args false, pending => start pending .entries args
    | .host (.intrinsic .«%Object.keys%») _ args false, pending => start pending .keys args
    | .host (.intrinsic .«%Object.values%») _ args false, pending => start pending .values args
    | result, pending :: rest => advance rest (OwnEnumeration.resume pending result)
    | _, [] => (.unknown "unexpected own enumeration conversation", [])

private def run (input : Json) : Except String Json := do
  let source ← ESTree.Decode.program input
  let decoded ← LinkedInput.decodeSingletonSourceNodes (← ESTree.Units.nodes source) "fixture.mjs"
    (profile := .openWorldReferences)
  match Machine.runProgram (NodeGlobals.extend world) [] 300 decoded.program with
  | .ok _ state =>
    unless state.world.state.base.1.isEmpty do throw "unfinished own enumeration request"
    return Json.mkObj [("out", toJson state.out)]
  | .unknown reason _ => return Json.mkObj [("unknown", toJson reason.message)]
  | .throw _ _ => throw "own enumeration fixture threw"
  | .fuel => throw "own enumeration fixture exhausted fuel"
  | .violated promise => throw s!"own enumeration fixture violated {promise}"

def main : IO Unit := do
  let line ← (← IO.getStdin).getLine
  let result ← IO.ofExcept (Json.parse line >>= run)
  IO.println result.compress
