module

public import Operations.Resolved

public section

namespace EsmSplit.Approaches.Operations.Receipt

open Lean (Json)

private def targetFields (move : MoveOperation) : List (String × Json) :=
  [("target", .str move.target), ("units", Lean.toJson move.units)] ++
    match move.importOrder with
    | .exact _ => []
    | .declared order => [("importOrder", Lean.toJson order)]

private def moveJson (move : MoveOperation) : Json :=
  Json.mkObj (("source", .str move.source) :: targetFields move)

def requestJson : Operation → Json
  | .move move => moveJson move
  | .rename r => Json.mkObj [("op", .str "rename"), ("module", .str r.module),
      ("binding", .str r.binding), ("to", .str r.to)]
  -- Keep the exact-order request replayable with the original CLI spelling.
  | .batch (first :: rest) imports .preserve => Json.mkObj [("op", .str "phases"), ("source", .str first.source),
      ("imports", Json.mkObj (imports.map fun (name, order) => (name, Lean.toJson order))),
      ("phases", Lean.toJson ((first :: rest).map fun p => Json.mkObj (targetFields p)))]
  | .batch moves imports _ => Json.mkObj [("op", .str "batch"), ("moves", Lean.toJson (moves.map moveJson)),
      ("imports", Json.mkObj (imports.map fun (name, order) => (name, Lean.toJson order)))]

/-- One checked transition, potentially covering several authored requests.
The first request ID indexes the corresponding layout guarantee. -/
structure Check where
  ids : List Nat
  request : Operation

def Check.toJson (c : Check) : Json :=
  Json.mkObj [("operation", Lean.toJson c.ids.head!), ("ids", Lean.toJson c.ids),
    ("request", requestJson c.request)]

/-- One position per owner, or per import row when a chunk has no moves.
Keep the positions with the moves so an import-only row leaves a gap. -/
structure Batch where
  count : Nat
  moves : List (Nat × Resolved.Move)
  check : Option Check

def batch (steps : List Resolved.Step) : Batch := Id.run do
  let mut count := 0
  let mut moves := #[]
  for step in steps do
    if step.moves.isEmpty then count := count + step.imports.length
    for move in step.moves do
      count := count + 1
      moves := moves.push (count, move)
  let check := if steps.isEmpty then none else
    some (⟨List.range' 1 count, Resolved.Step.batch steps⟩ : Check)
  return ⟨count, moves.toList, check⟩

structure History where
  layoutDecisions : Option Json := none
  checks : List Check := []
  refused : List Json := []
  moves : List (Nat × Resolved.Move) := []
  renames : List Resolved.Rename := []
  rejected : Option Check := none

def Batch.history (b : Batch) (renames : List Resolved.Rename := []) : History :=
  let edits := (renames.zipIdx (b.count + 1)).map fun (r, n) =>
    ({ ids := [n], request := .rename r.operation } : Check)
  { moves := b.moves, checks := b.check.toList ++ edits, renames }

def History.accepted (h : History) : List Nat := h.checks.flatMap (·.ids)

def History.fields (h : History) (keepGoing : Bool) : List (String × Json) := Id.run do
  let mut fields := h.layoutDecisions.toList.map fun decisions => ("layoutDecisions", decisions)
  let inventory := Lean.toJson <| h.moves.map fun (id, move) =>
    move.toJson.setObjVal! "id" (Lean.toJson id)
  if !h.moves.isEmpty then fields := fields ++ [("moves", inventory)]
  if !h.renames.isEmpty then fields := fields ++ [("renames", Lean.toJson (h.renames.map (·.toJson)))]
  if !h.checks.isEmpty then fields := fields ++ [("checks", Lean.toJson (h.checks.map Check.toJson))]
  if let some check := h.rejected then
    fields := fields ++ [("batchCheck", check.toJson), ("batchMoves", inventory)]
  if keepGoing then
    fields := fields ++ [("accepted", Lean.toJson h.accepted), ("refused", Lean.toJson h.refused)]
  return fields

end EsmSplit.Approaches.Operations.Receipt

end
