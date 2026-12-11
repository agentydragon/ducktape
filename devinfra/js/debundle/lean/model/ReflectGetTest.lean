module

import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
import EsmSplit.ESTree.Decode
import EsmSplit.ESTreeUnits

open CoreJS Lean

private def world := HostPremises.ecmascript.specialize World.probe

private def run (input : Json) : Except String Json := do
  let source ← ESTree.Decode.program input
  let decoded ← LinkedInput.decodeSingletonSourceNodes (← ESTreeUnits.nodes source) "reflect_get.mjs"
    (profile := .nodeRecording)
  match runProgram world [] 500 decoded.program with
  | .ok _ state =>
    return Json.mkObj [("out", toJson state.out)]
  | .unknown reason _ =>
    return Json.mkObj [("unknown", toJson reason.message)]
  | .throw _ _ =>
    throw "Reflect.get fixture unexpectedly threw"
  | .fuel =>
    throw "Reflect.get fixture exhausted fuel"
  | .violated promise =>
    throw s!"Reflect.get fixture violated {promise}"

def main : IO Unit := do
  let line ← (← IO.getStdin).getLine
  let result ← IO.ofExcept (Json.parse line >>= run)
  IO.println result.compress

end
