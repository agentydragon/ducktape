import EsmSplit.Approaches.Operations.Move
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.ESTreeEmit
import EsmSplit.ESTreeUnits
import EsmSplit.SplitFiles

open Lean (Json)
open EsmSplit.SplitFiles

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

private def operations (json : Json) : Except String (List MoveOperation) := do
  let rows := match json with
    | .arr items => items.toList
    | item => [item]
  rows.zipIdx.mapM fun (item, i) =>
    (operation item).mapError fun why => s!"operation {i + 1}: {why}"

private def checked (nodes : Array Json) (requests : List MoveOperation) : Except String CoreJS.Program := do
  let first :: _ := requests | throw "expected at least one move"
  let source ← CoreJS.LinkedInput.decodeSingletonSourceNodes nodes first.source
    (profile := .openWorldReferences)
  let mut state ← initialDecoded source
  for (request, i) in requests.zipIdx do
    state ← (applyChecked state request).mapError fun why => s!"operation {i + 1}: {why}"
  return state.program

private def publish (nodes : Array Json) (source : String) (input out work : System.FilePath)
    (program : CoreJS.Program) : IO Unit := do
  let programs ← IO.ofExcept (ESTreeEmit.corePrograms program nodes source)
  let part : OutputPart := { programs, source, input, work }
  let result ← certifyOutput [part] out work false false fun files => do
    let verified : Except String Unit := do
      CoreJS.ConstructedOutput.checkNoWrittenImports files
      let _ ← CoreJS.ConstructedOutput.checkConstructedOutput files program .openWorldReferences
      return ()
    pure (verified.mapError fun reason => { reason })
  if let .error refusal := result then throw (IO.userError refusal.reason)

def main (args : List String) : IO UInt32 := do
  try
    let (sourcePath, operationPath, output) ←
      match args with
      | [ast, op] => pure (ast, op, none)
      | [js, op, out] => pure (js, op, some out)
      | _ => throw (IO.userError "usage: operations SOURCE.js OPERATION.json OUT or operations AST.json OPERATION.json")
    let requests ← IO.ofExcept (operations (← readJson operationPath))
    let program ← IO.FS.withTempDir fun work => do
      match output with
      | none =>
        let ast ← readJson sourcePath
        let nodes ← IO.ofExcept (ESTreeUnits.nodes ast)
        IO.ofExcept (checked nodes requests)
      | some path =>
        let out ← IO.ofExcept (outputDirectory path)
        let source ← IO.FS.readFile sourcePath
        let input := work / "input.mjs"
        IO.FS.writeFile input source
        let ast ← loadProgram input work true
        let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes ast source)
        let program ← IO.ofExcept (checked nodes requests)
        publish nodes source input out work program
        return program
    let single := match requests with
      | [request] => [("source", Json.str request.source), ("target", Json.str request.target)]
      | _ => []
    IO.println (verdict "accepted" (single ++ [("modules", Lean.toJson (program.modules.map (·.name)))])).compress
    pure 0
  catch e =>
    IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
    pure 1

end EsmSplit.Approaches.Operations

def main (args : List String) : IO UInt32 :=
  EsmSplit.Approaches.Operations.main args
