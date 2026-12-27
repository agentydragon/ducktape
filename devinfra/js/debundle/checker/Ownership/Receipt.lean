module

public import Checker.Ownership.Moves

public section

open Debundle.Request

namespace Debundle.Checker.Receipt

open Lean (Json)

private def moveJson (move : MoveOperation) : Json :=
  Json.mkObj [("source", .str move.source), ("target", .str move.target),
    ("units", Lean.toJson (move.units.map (·.toNat))), ("importOrder", Lean.toJson move.importOrder)]

private def layoutJson (layout : Layout) : Json :=
  Json.mkObj [("op", .str "batch"), ("moves", Lean.toJson (layout.moves.map moveJson)),
    ("imports", Json.mkObj (layout.imports.map fun row => (row.module, Lean.toJson row.requests)))]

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

def batch (proposal : Resolved.Proposal) : Batch := Id.run do
  let mut count := 0
  let mut moves := #[]
  for step in proposal.chunks do
    if step.moves.isEmpty then count := count + 1
    for move in step.moves do
      count := count + 1
      moves := moves.push (count, move)
  return ⟨count, moves.toList, ⟨List.range' 1 count, proposal.layout⟩⟩

/-- The layout check is independent of the final verdict: a rename, startup,
or publication can fail after the checker accepts the layout. -/
inductive Outcome where
  | notChecked
  | refused (batch : Batch)
  | accepted (batch : Batch) (renames : List Resolved.Rename)

private def Batch.inventory (b : Batch) : Json :=
  Lean.toJson <| b.moves.map fun (id, move) =>
    move.toJson.setObjVal! "id" (Lean.toJson id)

private def Batch.moveFields (b : Batch) (inventory : Json) : List (String × Json) :=
  if b.moves.isEmpty then [] else [("moves", inventory)]

def Outcome.fields : Outcome → List (String × Json)
  | .notChecked => []
  | .refused b =>
    let inventory := b.inventory
    b.moveFields inventory ++ [("batchCheck", b.check.toJson), ("batchMoves", inventory)]
  | .accepted b renames =>
    let names := if renames.isEmpty then [] else [("renames", Lean.toJson (renames.map (·.toJson)))]
    let edits := (renames.zipIdx (b.count + 1)).map fun (rename, n) =>
      let r := rename.operation
      checkJson n [n] <| Json.mkObj [("op", .str "rename"), ("module", .str r.module),
        ("binding", .str r.binding), ("to", .str r.to)]
    b.moveFields b.inventory ++ names ++ [("checks", Lean.toJson (b.check.toJson :: edits))]

end Debundle.Checker.Receipt

end
