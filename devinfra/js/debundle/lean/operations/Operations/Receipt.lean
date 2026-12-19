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

/-- Reserve one ID for each owner or import-only step before any retries.
The latter has a single chunk declaration and no target module. -/
private def keys (step : Resolved.Step) : List (String × Option String) :=
  if step.moves.isEmpty then step.imports.map fun (source, _) => (source, none)
  else step.moves.map fun move => (move.chunk, some move.owner)

abbrev Index := Std.HashMap (String × Option String) Nat

def index (steps : List Resolved.Step) : Index :=
  Std.HashMap.ofList ((steps.flatMap keys).zipIdx 1)

def Index.ids (index : Index) (step : Resolved.Step) : List Nat :=
  (keys step).map fun key => index[key]!

def checks (index : Index) (sequential : Bool) (steps : List Resolved.Step) : List Check :=
  if sequential then steps.map fun s => ⟨index.ids s, s.operation⟩
  else if steps.isEmpty then []
  else [⟨steps.flatMap index.ids, Resolved.Step.batch steps⟩]

/-- Later steps can redeclare an earlier target's imports. Report the final
lists on the owner inventory, retaining intermediate lists in the checks. -/
def finalMoves (steps : List Resolved.Step) : List Resolved.Move :=
  let moves := steps.flatMap (·.moves)
  moves.zipWith (fun m op => { m with operation := op }) (Resolved.Step.batch steps).moveOps

/-- The rejected batch is indexed separately from any subsequent retries. -/
structure BatchAttempt where
  check : Check
  moves : List Resolved.Move

def attempt (index : Index) (steps : List Resolved.Step) : Option BatchAttempt := do
  return ⟨← (checks index false steps).head?, finalMoves steps⟩

/-- State captured before startup. Replayed transitions and their layout
levels are per check; decisions are per original request. -/
structure History where
  checks : List Check := []
  refused : List Json := []
  levels : List (Nat × Level) := []
  index : Index := {}
  moves : List Resolved.Move := []
  renames : List Resolved.Rename := []
  batchAttempt : Option BatchAttempt := none
  batchRefusal : Option LogRefusal := none
  /-- Failed multi-owner attempts; only the retries decide their owners' status. -/
  cycleSteps : List (List ChunkOwner × String) := []

def History.accepted (h : History) : List Nat := h.checks.flatMap (·.ids)

def History.fields (h : History) (keepGoing : Bool) : List (String × Json) := Id.run do
  let mut fields := []
  let inventory (moves : List Resolved.Move) := Lean.toJson <| moves.map fun m =>
    m.toJson.setObjVal! "id" (Lean.toJson h.index[(m.chunk, some m.owner)]!)
  if !h.moves.isEmpty then fields := fields ++ [("moves", inventory h.moves)]
  if !h.renames.isEmpty then fields := fields ++ [("renames", Lean.toJson (h.renames.map (·.toJson)))]
  if !h.checks.isEmpty then fields := fields ++ [("checks", Lean.toJson (h.checks.map Check.toJson))]
  if let some batch := h.batchAttempt then
    fields := fields ++ [("batchCheck", batch.check.toJson), ("batchMoves", inventory batch.moves)]
  if keepGoing then
    fields := fields ++ [("accepted", Lean.toJson h.accepted), ("refused", Lean.toJson h.refused)]
    if !h.cycleSteps.isEmpty then
      let cycles := h.cycleSteps.map fun (members, reason) => Json.mkObj [
        ("owners", Lean.toJson (members.map fun (owner : ChunkOwner) => s!"{owner.chunk}::{owner.owner}")),
        ("reason", .str reason)]
      fields := fields ++ [("cycleStepRefusals", Lean.toJson cycles)]
  return fields

end EsmSplit.Approaches.Operations.Receipt

end
