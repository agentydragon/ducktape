module

public import Operations.Graph
import Operations.RequestFields

public section

namespace EsmSplit.Approaches.Operations.Operation

open Lean (Json)
open RequestFields (optionalField)

private def checkFields := RequestFields.checkFields "operation"

private def moveFields := ["op", "source", "target", "units", "importOrder"]

private def parseMove (json : Json) : Except String MoveOperation := do
  let source ← json.getObjValAs? String "source"
  let target ← json.getObjValAs? String "target"
  let units ← json.getObjValAs? (List Nat) "units"
  let order : Option (List String) ← optionalField "move" json "importOrder" Lean.fromJson?
  -- Even an empty declaration constrains later moves. Omission only checks this move.
  match order with
  | some names => return { source, target, units, importOrder := .declared names }
  | none => return { source, target, units }

private def parseChild (json : Json) : Except String MoveOperation := do
  if let .ok op := json.getObjVal? "op" then
    unless op == .str "move" do throw "a batch holds only moves"
  if let .ok _ := json.getObjVal? "imports" then
    throw "declare `imports` at the batch level, not on a child move"
  checkFields "move" moveFields json
  parseMove json

private def parsePhase (source : String) (json : Json) : Except String MoveOperation := do
  checkFields "phase" ["target", "units"] json
  return { source, target := ← json.getObjValAs? String "target", units := ← json.getObjValAs? (List Nat) "units" }

/-- Import lists for modules that exist before the request. -/
private def declaredImports (json : Json) : Except String (List (String × List String)) := do
  let imports ← optionalField "operation" json "imports" fun declared => do
    (← declared.getObj?).toList.mapM fun (name, order) => do
      let modules ← (order.getArr? >>= (·.toList.mapM Json.getStr?)).mapError fun why => s!"{name}: {why}"
      return (name, modules)
  return imports.getD []

private def numbered (kind : String) (items : Array Json) (parse : Json → Except String α) :
    Except String (List α) :=
  items.toList.zipIdx.mapM fun (item, i) =>
    (parse item).mapError fun why => s!"{kind} {i + 1}: {why}"

private def parse (json : Json) : Except String Operation := do
  let op ← match json.getObjVal? "op" with
    | .ok (.str value) => pure value
    | .ok _ => throw "operation `op` must be a string when present"
    | .error _ => pure "move"
  match op with
  | "move" =>
    checkFields "move" ("imports" :: moveFields) json
    let move ← parseMove json
    match ← declaredImports json with
    | [] => return .move move
    | imports => return .batch [move] imports
  | "rename" =>
    checkFields "rename" ["op", "module", "binding", "to"] json
    return .rename {
      module := ← json.getObjValAs? String "module"
      binding := ← json.getObjValAs? String "binding"
      to := ← json.getObjValAs? String "to" }
  | "phases" =>
    checkFields "phases" ["op", "source", "phases"] json
    let source ← json.getObjValAs? String "source"
    let phases ← json.getObjValAs? (Array Json) "phases"
    if phases.isEmpty then throw "expected at least one startup phase"
    return .batch (← numbered "phase" phases (parsePhase source)) [] .preserve
  | "batch" =>
    checkFields "batch" ["op", "moves", "imports"] json
    let moves ← json.getObjValAs? (Array Json) "moves"
    if moves.isEmpty then throw "a batch needs at least one move"
    let imports ← declaredImports json
    return .batch (← numbered "move" moves parseChild) imports
  | other => throw s!"unknown operation `{other}`"

/-- Decode the entire log before executing any step. Keep-going applies to
checker refusals only, never to malformed requests. -/
def parseLog (json : Json) : Except String (List Operation) := do
  let .arr rows := json | throw "expected a JSON array of operations"
  if rows.isEmpty then throw "expected at least one operation"
  numbered "operation" rows parse

end EsmSplit.Approaches.Operations.Operation

end
