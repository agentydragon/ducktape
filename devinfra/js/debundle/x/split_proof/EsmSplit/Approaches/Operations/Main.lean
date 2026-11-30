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

private def checked (source : Json) (request : MoveOperation) : Except String CoreJS.Program := do
  let program ← CoreJS.LinkedInput.decodeSingletonSource source request.source
  return (← applyChecked (initial program) request).program

private def publish (ast : Json) (source : String) (input out work : System.FilePath)
    (program : CoreJS.Program) : IO Unit := do
  let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes ast source)
  let programs ← IO.ofExcept (ESTreeEmit.corePrograms program nodes source)
  let part : OutputPart := { programs, source, input, work }
  let result ← certifyOutput [part] out work false false fun files => pure <|
    match CoreJS.ConstructedOutput.checkConstructedOutput files program with
    | .ok _ => .ok ()
    | .error why => .error { reason := why }
  if let .error refusal := result then throw (IO.userError refusal.reason)

def main (args : List String) : IO UInt32 := do
  try
    let (sourcePath, operationPath, output) ←
      match args with
      | [ast, op] => pure (ast, op, none)
      | [js, op, out] => pure (js, op, some out)
      | _ => throw (IO.userError "usage: operations SOURCE.js OPERATION.json OUT or operations AST.json OPERATION.json")
    let request ← IO.ofExcept (operation (← readJson operationPath))
    let program ← IO.FS.withTempDir fun work => do
      match output with
      | none => IO.ofExcept (checked (← readJson sourcePath) request)
      | some path =>
        let out ← IO.ofExcept (outputDirectory path)
        let source ← IO.FS.readFile sourcePath
        let input := work / "input.mjs"
        IO.FS.writeFile input source
        let ast ← loadProgram input work true
        let program ← IO.ofExcept (checked ast request)
        publish ast source input out work program
        return program
    IO.println (verdict "accepted" [("source", .str request.source), ("target", .str request.target),
      ("modules", Lean.toJson (program.modules.map (·.name)))]).compress
    pure 0
  catch e =>
    IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
    pure 1

end EsmSplit.Approaches.Operations

def main (args : List String) : IO UInt32 :=
  EsmSplit.Approaches.Operations.main args
