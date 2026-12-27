module

public import Checker.Ownership.Moves

public section

open Debundle.Request

namespace Debundle.Checker.Receipt

open Lean (Json)

private def moveJson (move : MoveOperation) : Json :=
  Json.mkObj [("source", .str move.source), ("target", .str move.target),
    ("units", Lean.toJson move.units), ("importOrder", Lean.toJson move.importOrder)]

private def layoutJson (layout : Layout) : Json :=
  Json.mkObj [("op", .str "batch"), ("moves", Lean.toJson (layout.moves.map moveJson)),
    ("imports", Json.mkObj (layout.imports.map fun (name, order) => (name, Lean.toJson order)))]

structure Check where
  ids : List Nat
  layout : Layout

private def checkJson (n : Nat) (ids : List Nat) (request : Json) : Json :=
  Json.mkObj [("operation", Lean.toJson n), ("ids", Lean.toJson ids), ("request", request)]

def Check.toJson (c : Check) : Json :=
  checkJson 1 c.ids (layoutJson c.layout)

/-- One position per owner, or per import row when a chunk has no moves.
Keep the positions with the moves so an import-only row leaves a gap. -/
structure Batch where
  count : Nat
  moves : List (Nat × Resolved.Move)
  check : Check

def batch (steps : List Resolved.ChunkPlan) : Batch := Id.run do
  let mut count := 0
  let mut moves := #[]
  for step in steps do
    if step.moves.isEmpty then count := count + 1
    for move in step.moves do
      count := count + 1
      moves := moves.push (count, move)
  return ⟨count, moves.toList, ⟨List.range' 1 count, Resolved.ChunkPlan.layout steps⟩⟩

structure History where
  layoutDecisions : Option Json := none
  accepted : Option Check := none
  moves : List (Nat × Resolved.Move) := []
  renames : List Resolved.Rename := []
  rejected : Option Check := none

def Batch.history (b : Batch) (renames : List Resolved.Rename := []) : History :=
  { moves := b.moves, accepted := some b.check, renames }

def History.fields (h : History) : List (String × Json) := Id.run do
  let mut fields := h.layoutDecisions.toList.map fun decisions => ("layoutDecisions", decisions)
  let inventory := Lean.toJson <| h.moves.map fun (id, move) =>
    move.toJson.setObjVal! "id" (Lean.toJson id)
  if !h.moves.isEmpty then fields := fields ++ [("moves", inventory)]
  if !h.renames.isEmpty then fields := fields ++ [("renames", Lean.toJson (h.renames.map (·.toJson)))]
  if let some check := h.accepted then
    let edits := (h.renames.zipIdx (check.ids.length + 1)).map fun (rename, n) =>
      let r := rename.operation
      checkJson n [n] <| Json.mkObj [("op", .str "rename"), ("module", .str r.module),
        ("binding", .str r.binding), ("to", .str r.to)]
    fields := fields ++ [("checks", Lean.toJson (check.toJson :: edits))]
  if let some check := h.rejected then
    fields := fields ++ [("batchCheck", check.toJson), ("batchMoves", inventory)]
  return fields

end Debundle.Checker.Receipt

end
