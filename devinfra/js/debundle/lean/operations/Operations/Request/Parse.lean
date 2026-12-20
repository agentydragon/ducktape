module

public import Lean.Data.Json
public import Operations.Request.Operation
import Operations.Request.Fields

public section

namespace EsmSplit.Approaches.Operations.Operation

open Lean (Json)
open RequestFields (optionalField)

private def checkFields := RequestFields.checkFields "operation"

private def moveFields := ["op", "source", "target", "units", "importOrder"]

private def parseTarget (source : String) (json : Json) : Except String MoveOperation := do
  let target ← json.getObjValAs? String "target"
  let units ← json.getObjValAs? (List Nat) "units"
  let context := s!"{source} units {units} → {target}"
  let some order ← optionalField context json "importOrder" (Lean.fromJson? (α := List String))
    | throw s!"{context}: missing importOrder for {target} (use [] for no requests)"
  return { source, target, units, importOrder := .declared order }

private def parseMove (json : Json) : Except String MoveOperation := do
  parseTarget (← json.getObjValAs? String "source") json

private def parseChild (json : Json) : Except String MoveOperation := do
  if let .ok op := json.getObjVal? "op" then
    unless op == .str "move" do throw "a batch holds only moves"
  if let .ok _ := json.getObjVal? "imports" then
    throw "declare `imports` at the batch level, not on a child move"
  checkFields "move" moveFields json
  parseMove json

private def parsePhase (source : String) (json : Json) : Except String MoveOperation := do
  checkFields "phase" ["target", "units", "importOrder"] json
  parseTarget source json

/-- Import lists for modules that exist before the request. -/
private def parseLayout (json : Json) (moves : List MoveOperation) (order : BatchOrder := .checked) :
    Except String Operation := do
  let imports ← optionalField "operation" json "imports" fun declared => do
    (← declared.getObj?).toList.mapM fun (name, order) => do
      let modules ← (order.getArr? >>= (·.toList.mapM Json.getStr?)).mapError fun why => s!"{name}: {why}"
      return (name, modules)
  let missing := fun (move : MoveOperation) =>
    s!"{move.source} units {move.units} → {move.target}: missing imports[{move.source}] (use [] for no requests)"
  let first :: _ := moves | throw "a layout needs at least one move"
  let some rows := imports | throw (missing first)
  let mut created : List String := []
  for move in moves do
    unless created.contains move.source || rows.any (·.1 == move.source) do
      throw (missing move)
    created := move.target :: created
  return .batch moves rows order

/-- The physical entry may differ from every move source. Check the entire log
once the input identifies it, before executing even a keep-going prefix. -/
def checkEntry (entry : String) (requests : List Operation) : Except String Unit := do
  for (request, i) in requests.zipIdx do
    if let .batch (first :: _) imports _ := request then
      unless imports.any (·.1 == entry) do
        throw s!"operation {i + 1}: {first.source} units {first.units} → {first.target}: missing imports[{entry}] for entry (use [] for no requests)"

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
    parseLayout json [← parseMove json]
  | "rename" =>
    checkFields "rename" ["op", "module", "binding", "to"] json
    return .rename {
      module := ← json.getObjValAs? String "module"
      binding := ← json.getObjValAs? String "binding"
      to := ← json.getObjValAs? String "to" }
  | "phases" =>
    checkFields "phases" ["op", "source", "phases", "imports"] json
    let source ← json.getObjValAs? String "source"
    let phases ← json.getObjValAs? (Array Json) "phases"
    if phases.isEmpty then throw "expected at least one startup phase"
    parseLayout json (← numbered "phase" phases (parsePhase source)) .preserve
  | "batch" =>
    checkFields "batch" ["op", "moves", "imports"] json
    let moves ← json.getObjValAs? (Array Json) "moves"
    if moves.isEmpty then throw "a batch needs at least one move"
    parseLayout json (← numbered "move" moves parseChild)
  | other => throw s!"unknown operation `{other}`"

/-- Decode the entire log before executing any step. Keep-going applies to
checker refusals only, never to malformed requests. -/
def parseLog (json : Json) : Except String (List Operation) := do
  let .arr rows := json | throw "expected a JSON array of operations"
  if rows.isEmpty then throw "expected at least one operation"
  numbered "operation" rows parse

end EsmSplit.Approaches.Operations.Operation

end
