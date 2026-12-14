module

import Operations.EnumCrossing
import Operations.Graph
import NativeJs.Input

open CoreJS EsmSplit.Approaches.Operations

private def check (text : String) (move : MoveOperation) (keys : List String) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST move.source parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init (EnumCrossing.promises keys) move.source input)
  let moved ← IO.ofExcept ((graph.apply (.move move) []).mapError (·.reason))
  let some ⟨_proof⟩ := EnumCrossing.refute? keys graph.installed moved.layout.installed "Kind" 128
    | throw (IO.userError "expected the console stop to preserve undefined versus the enum object")

public def main (args : List String) : IO Unit := do
  let entry :: log :: keys := args | throw (IO.userError "expected entry, operations and absent keys")
  let json ← IO.ofExcept (Lean.Json.parse (← IO.FS.readFile log))
  let [move] := (← IO.ofExcept json.getArr?).toList | throw (IO.userError "expected one move")
  let source ← IO.ofExcept (move.getObjValAs? String "source")
  let target ← IO.ofExcept (move.getObjValAs? String "target")
  let units ← IO.ofExcept (move.getObjValAs? (List Nat) "units")
  check (← IO.FS.readFile entry) {source, target, units} keys
