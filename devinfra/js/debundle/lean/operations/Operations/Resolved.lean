module

public import Operations.Graph
public import Operations.Placement
public import EsmSplit.Bundle
public import EsmSplit.ResolverExport
import Selector.Source

public section

/-!
# Moves from authored selector ownership

Freeze one step per chunk. The author supplies the final entry row, so
moving only a prefix of its owners would require inventing intermediate
rows. Even sequential execution checks the whole chunk together.
-/

open Lean (Json)

namespace EsmSplit.Approaches.Operations.Resolved

open EsmSplit.PlacementError

/-- One batched move of an owner's units. `members` maps each moved unit to the
authored readable names for bindings it declares, `(source, readable)`. -/
structure Move where
  chunk : String
  owner : String
  operation : MoveOperation
  members : List (Nat × List (String × String))

def Move.toJson (move : Move) : Json :=
  let op := move.operation
  Json.mkObj [
    ("chunk", .str move.chunk), ("owner", .str move.owner), ("source", .str op.source),
    ("target", .str op.target), ("units", Lean.toJson op.units), ("importOrder", Lean.toJson op.importOrder.order),
    ("members", Json.mkObj (move.members.map fun (unit, names) =>
      (toString unit, Json.mkObj (names.map fun (source, readable) => (source, .str readable)))))]

structure Step where
  moves : List Move
  imports : List (String × List String)

def Step.operation (step : Step) : Operation :=
  .batch (step.moves.map (·.operation)) step.imports

def Step.toJson (step : Step) : Json :=
  match step.moves with
  | [move] => move.toJson
  | moves => Json.mkObj [("moves", .arr (moves.map Move.toJson).toArray),
      ("imports", Json.mkObj (step.imports.map fun (m, order) => (m, Lean.toJson order)))]

/-- A rename of a moved binding to the authored readable name. -/
structure Rename where
  chunk : String
  owner : String
  operation : RenameOperation

def Rename.toJson (rename : Rename) : Json :=
  let op := rename.operation
  Json.mkObj [
    ("op", .str "rename"), ("chunk", .str rename.chunk), ("owner", .str rename.owner),
    ("module", .str op.module), ("binding", .str op.binding), ("to", .str op.to)]

/-- One rename per `members` entry of each move, in move order, naming the
binding in the move's target. A member already spelled as its readable name
needs none. -/
def renames (moves : List Move) : List Rename :=
  moves.flatMap fun move => move.members.flatMap fun (_, names) => names.filterMap fun (binding, readable) =>
    if binding == readable then none
    else some { chunk := move.chunk, owner := move.owner,
                operation := { module := move.operation.target, binding, to := readable } }

/-- Keep the requests for each readable name in reverse order so a refusal can name every owner. -/
abbrev RenameClaims := Std.HashMap (String × String) (List Rename)

def renameClaims (renames : List Rename) : RenameClaims :=
  renames.foldl (init := ∅) fun claims r =>
    claims.alter (r.chunk, r.operation.to) fun requests => some (r :: requests.getD [])

/-- Refuse every rename whose readable name another rename also claims in the
same chunk. A chunk is one original module, which has one display table, so
accepting the first claim would make the outcome depend on order. -/
def distinct (claims : RenameClaims) (r : Rename) : Except RenameRefusal Unit := do
  let requests := claims.getD (r.chunk, r.operation.to) []
  if requests.length > 1 then
    let sources := requests.reverse.map fun req => s!"`{req.operation.binding}` in `{req.owner}`"
    throw { category := .duplicateName
            reason := s!"`{r.operation.to}` is the readable name of {requests.length} bindings of chunk {r.chunk}: " ++
              ", ".intercalate sources ++ ". Choose distinct readable names across all owners in this chunk." }

structure ChunkPlacement where
  chunk : String
  file : String
  placement : Placement
  /-- The logical residual owner whose source intervals may move separately. -/
  intervalCatchall : Option String := none

structure ChunkModule where
  chunk : String
  module : String
  deriving Repr, BEq

def ChunkModule.lookup (chunkModules : List ChunkModule) (chunk : String) : Option String :=
  (chunkModules.find? (·.chunk == chunk)).map (·.module)

private def directory (file : String) : String :=
  String.join ((file.splitOn "/").dropLast.map (· ++ "/"))

/-- Output route of an owner within the named source chunk. -/
def moduleTarget (file chunk owner : String) : String :=
  directory file ++ chunk ++ "/" ++ owner ++ ".mjs"

/-- An authored `imports:` entry as a graph module path. -/
private def importPath (chunk file : String) (chunkModules : List ChunkModule) (entry : ImportEntry) :
    Except String String := do
  match entry with
  | .module owner => return moduleTarget file chunk owner
  | .chunk id | .qualified id _ =>
    let some module := ChunkModule.lookup chunkModules id
      | throw s!"chunk {chunk}: imports: chunk `{id}` has no --chunk binding"
    if let .qualified _ owner := entry then
      return moduleTarget module id owner
    return module

/-- Partition the sorted residual ordinals before computing dependencies. Keep
the original route for the first run, including the single-run case. -/
def intervals (owner : String) (units : List Nat) : List (String × List Nat) := Id.run do
  let mut runs : Array (String × List Nat) := #[]
  let mut current : List Nat := []
  let mut name := owner
  for i in units do
    if let last :: _ := current then
      if last + 1 != i then
        runs := runs.push (name, current.reverse)
        current := []
        name := s!"{owner}-part-{i}"
    current := i :: current
  if !current.isEmpty then runs := runs.push (name, current.reverse)
  return runs.toList

/-- Resolve names to graph paths once, before checking any move. -/
def steps (input : GraphInput) (chunks : List ChunkPlacement) (chunkModules : List ChunkModule)
    (excluded : List ChunkOwner) : Except String (List Step) := do
  let mut result := #[]
  for excludedOwner in excluded do
    unless chunks.any fun chunkPlacement =>
        chunkPlacement.chunk == excludedOwner.chunk &&
          chunkPlacement.placement.ownership.owners.contains excludedOwner.owner do
      throw s!"excluded owner {excludedOwner.chunk}::{excludedOwner.owner} is not in any resolved import order"
  for chunkPlacement in chunks do
    let chunk := chunkPlacement.chunk
    let file := chunkPlacement.file
    let placement := chunkPlacement.placement
    let some index := input.files.findIdx? (·.1.name == file)
      | throw s!"chunk {chunk}: module {file} is not reached from the entry"
    if input.standIns.contains file then throw s!"chunk {chunk}: module {file} was read as an opaque stand-in"
    let some (module, original, _) := input.files[index]? | throw s!"chunk {chunk}: missing module {file}"
    let base := GraphUnitId.ofNat <| (input.files.extract 0 index).foldl (· + ·.1.nodes.size) 0
    let spec ← (resolvedOwnershipSpec placement.ownership chunk file module.nodes.size).mapError
      EsmSplit.PlacementError.display
    let rows ← (graphUnitsToFileOrdinals base module.nodes.size original.body).mapError fun why =>
      s!"chunk {chunk}: {why}"
    let rows := Std.HashMap.ofList rows
    let summaries := module.nodes.mapIdx fun i node =>
      (rows[FileUnitOrdinal.ofNat i]?.map (summarizeUnit [] node)).getD default
    let members ← placement.members.mapIdxM fun i names => do
      for (source, _) in names do
        unless summaries[i]!.defs.contains source do
          let imported := match module.nodes[i]!.item with
            | .import_ decl => decl.specifiers.any (fun spec => Selector.Source.importName spec == source)
            | _ => false
          let reason := if imported then
              s!"cannot move import binding `{source}`; select the declaration that uses it instead"
            else
              s!"the resolver and the operations CLI disagree on source unit {i}: it does not declare `{source}`"
          (field "units" <| EsmSplit.PlacementError.index i <| field "members" <| key source <|
            invalid reason)
            |>.mapError EsmSplit.PlacementError.display
      return names
    if chunkPlacement.intervalCatchall.isSome then
      throw s!"chunk {chunk}: split_intervals requires separately named owners with explicit imports"
    let some requests := placement.chunkImports
      | throw s!"missing chunk_imports.{chunk}; write [] for no requests"
    let imports ← requests.mapM (importPath chunk file chunkModules)
    let mut moves := #[]
    for owner in placement.ownership.owners do
      if excluded.contains { chunk, owner } then continue
      let some entries := placement.imports.lookup owner
        | throw s!"{chunk}::{owner}: missing imports; write [] for no requests"
      let order ← entries.mapM (importPath chunk file chunkModules)
      let selected := (spec.modules.lookup (owner ++ ".mjs")).getD []
      moves := moves.push ({
        chunk, owner
        operation := { source := file, target := moduleTarget file chunk owner, units := selected,
                       importOrder := .declared order }
        members := selected.filterMap fun i => let names := members[i]!; if names.isEmpty then none else some (i, names)
      } : Move)
    result := result.push ({ moves := moves.toList, imports := [(file, imports)] } : Step)
  return result.toList

/-- What the operation log has done with owners that did not move: `(chunk ID, owner)`
pairs, with the refusal reason for `refused`. -/
structure Progress where
  excluded : List ChunkOwner := []
  refused : List (ChunkOwner × String) := []

/-- Explain each back edge of a refusal (`Graph.BackEdge`) with the resolver's
ownership: for each reading module, its owner, the binding's readable name,
the declaring unit and where its owner stands. Returns the structured form
and a sentence per reading owner. Diagnostics only: nothing here is checked. -/
def explain (chunks : List ChunkPlacement) (moves : List Move) (progress : Progress)
    (edges : List BackEdge) : Except String (List DependencyRow × List String) := do
  let mut rows := #[]
  let mut sentences : Array (String × Array String) := #[]
  for edge in edges do
    let some chunkPlacement := chunks.find? (·.file == edge.module) | continue
    let chunk := chunkPlacement.chunk
    let placement := chunkPlacement.placement
    let some declaring := edge.declaring.head? | continue
    let some unit := placement.ownership.units[declaring.toNat]? |
      throw s!"chunk {chunk}: no unit {declaring.toNat}"
    let readable := placement.members[declaring.toNat]?.bind (·.lookup edge.binding)
    let standing : Standing := match unit.owner with
      | some owner =>
        if progress.excluded.contains { chunk, owner } then .excluded owner
        else match progress.refused.lookup ({ chunk, owner } : ChunkOwner) with
          | some reason => .refused owner reason
          -- An owner that reads a later one moves in the same step, so every other owner has moved.
          | none => .owned owner
      | none => .unclaimed
    for (reader, readers) in edge.readers do
      let move := moves.find? (·.operation.target == reader)
      let label := (move.map fun m => s!"{m.chunk}::{m.owner}").getD reader
      let name := (readable.map fun r => s!"`{edge.binding}` ({r})").getD s!"`{edge.binding}`"
      let sentence := s!"{name}, unit {declaring.toNat}, {standing.describe}"
      sentences := match sentences.findIdx? (·.1 == label) with
        | some i => sentences.modify i fun (l, xs) => (l, xs.push sentence)
        | none => sentences.push (label, #[sentence])
      rows := rows.push {
        readerModule := reader,
        readerOwner := move.map fun m => ({ chunk := m.chunk, owner := m.owner } : ChunkOwner),
        readerUnits := readers,
        binding := edge.binding,
        readable,
        chunk,
        module := edge.module,
        declaringUnit := declaring,
        standing }
  return (rows.toList, sentences.toList.map fun (label, xs) =>
    s!"{label} reads {xs.size} binding(s) left in its chunk: {"; ".intercalate xs.toList}")

/-- `refusal` with its back edges explained (`explain`): the sentences lead
its reason, which keeps the checker's own wording after them. -/
def Progress.explainRefusal (progress : Progress) (chunks : List ChunkPlacement) (moves : List Move)
    (refusal : Refusal) : Except String Refusal := do
  if refusal.backEdges.isEmpty then return refusal
  let (rows, sentences) ← explain chunks moves progress refusal.backEdges
  if rows.isEmpty then return refusal
  return { refusal with
    reason := s!"{". ".intercalate sentences} (checker: {refusal.reason})"
    missingDependencies := some rows }

/-- Chunk rows and target rows have distinct authors. Never override either. -/
def Step.batch (steps : List Step) : Operation :=
  .batch (steps.flatMap fun step => step.moves.map (·.operation)) (steps.flatMap (·.imports))

end EsmSplit.Approaches.Operations.Resolved

end
