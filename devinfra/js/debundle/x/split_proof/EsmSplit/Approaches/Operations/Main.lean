import EsmSplit.Approaches.Operations.Graph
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
  let source ← CoreJS.LinkedInput.decodeOperationsSourceNodes nodes first.source
  let mut state ← initialDecoded source
  for (request, i) in requests.zipIdx do
    state ← (applyChecked state request).mapError fun why => s!"operation {i + 1}: {why}"
  return state.program

private def publish (parts : List OutputPart) (nodes : Array Json) (out work : System.FilePath)
    (program : CoreJS.Program) : IO Unit := do
  let result ← certifyOutput parts out work false false fun files => do
    let verified : Except String Unit := do
      CoreJS.ConstructedOutput.checkNoWrittenImports files
      let _ ← CoreJS.ConstructedOutput.checkConstructedOutput files program .openWorldReferences
        (sourceNodes := some nodes)
      return ()
    pure (verified.mapError fun reason => { reason })
  if let .error refusal := result then throw (IO.userError refusal.reason)

private def graphRun (manifest out work : System.FilePath) (requests : List MoveOperation) :
    IO CoreJS.Program := do
  let spec ← readJson manifest
  let entry ← IO.ofExcept (spec.getObjValAs? String "entry")
  let names ← IO.ofExcept (spec.getObjValAs? (List String) "modules")
  IO.ofExcept (validateModulePaths names)
  unless names.Nodup && names.contains entry && names.all (·.endsWith ".mjs") do
    throw (IO.userError "expected distinct .mjs input paths including the graph entry")
  let first :: _ := requests | throw (IO.userError "expected at least one move")
  unless names.contains first.source do throw (IO.userError "the first move must name a graph input")
  let root := manifest.parent.getD "."
  let files ← readModules root work names.toArray
  let provider ← IO.ofExcept (GraphModule.read files first.source)
  let fixed ← IO.ofExcept ((names.erase first.source).mapM (GraphModule.read files))
  let graph ← IO.ofExcept (checkedGraph entry provider fixed requests)
  let programs ← IO.ofExcept (ESTreeEmit.corePrograms graph.provider provider.nodes provider.source)
  let input := work / "provider.mjs"
  IO.FS.writeFile input provider.source
  let part : OutputPart := { programs, source := provider.source, input, work }
  let unchanged := fixed.map fun file => ({
    programs := Json.mkObj [(file.name, file.ast)]
    source := file.source
    input := root / file.name
    work
    verbatim := true } : OutputPart)
  publish (part :: unchanged) graph.nodes out work graph.program
  return graph.program

def main (args : List String) : IO UInt32 := do
  try
    let (sourcePath, operationPath, output, graphMode) ←
      match args with
      | [ast, op] => pure (ast, op, none, false)
      | [js, op, out] => pure (js, op, some out, false)
      | ["--graph", manifest, op, out] => pure (manifest, op, some out, true)
      | _ => throw (IO.userError "usage: operations SOURCE.js OPERATION.json OUT or operations AST.json OPERATION.json or operations --graph GRAPH.json OPERATION.json OUT")
    let requests ← IO.ofExcept (operations (← readJson operationPath))
    let program ← IO.FS.withTempDir fun work => do
      match output with
      | none =>
        let ast ← readJson sourcePath
        let nodes ← IO.ofExcept (ESTreeUnits.nodes ast)
        IO.ofExcept (checked nodes requests)
      | some path =>
        let out ← IO.ofExcept (outputDirectory path)
        if graphMode then return ← graphRun sourcePath out work requests
        let source ← IO.FS.readFile sourcePath
        let input := work / "input.mjs"
        IO.FS.writeFile input source
        let ast ← loadProgram input work true
        let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes ast source)
        let program ← IO.ofExcept (checked nodes requests)
        let programs ← IO.ofExcept (ESTreeEmit.corePrograms program nodes source)
        publish [{ programs, source, input, work }] nodes out work program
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
