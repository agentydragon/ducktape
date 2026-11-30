import EsmSplit.Approaches.Operations.Move
import EsmSplit.CoreJS.LinkedInput

open Lean (Json)

namespace EsmSplit.Approaches.Operations

private def operation (json : Json) : Except String MoveOperation := do
  let source ← json.getObjValAs? String "source"
  let target ← json.getObjValAs? String "target"
  let units ← json.getObjValAs? (List Nat) "units"
  let importOrder ←
    match json.getObjVal? "importOrder" with
    | .ok value => value.getArr? >>= (·.toList.mapM (·.getStr?))
    | .error _ => pure []
  return { source, target, units, importOrder }

private def verdict (status : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("status", .str status) :: fields)

def main (args : List String) : IO UInt32 := do
  try
    let [sourcePath, operationPath] := args
      | throw (IO.userError "expected <annotated-estree.json> <operation.json>")
    let source ← IO.ofExcept (Json.parse (← IO.FS.readFile sourcePath))
    let operationJson ← IO.ofExcept (Json.parse (← IO.FS.readFile operationPath))
    let request ← IO.ofExcept (operation operationJson)
    let program ← IO.ofExcept (CoreJS.LinkedInput.decodeSingletonSource source request.source)
    match apply program request with
    | .ok transition =>
      IO.println
        (verdict "accepted"
            [("source", .str request.source), ("target", .str request.target),
              ("modules", Lean.toJson (transition.output.modules.map (·.name))) ]).compress
      pure 0
    | .error why =>
      IO.println (verdict "rejected" [("reason", .str why)]).compress
      pure 1
  catch e =>
    IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
    pure 1

end EsmSplit.Approaches.Operations

def main (args : List String) : IO UInt32 :=
  EsmSplit.Approaches.Operations.main args
