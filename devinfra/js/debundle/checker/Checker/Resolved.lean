module

public import Checker.Graph
import Checker.Graph.SourceIndex
import Checker.ImportProviders
public import Checker.Placement
public import EsmSplit.Bundle
public import EsmSplit.ResolverExport
import Selector.Source

public section

open Debundle.Request

/-!
# Moves from authored selector ownership

Freeze one step per chunk. The author supplies the final entry row, so
moving only a prefix of its owners would require inventing intermediate
rows. Check all chunks together in one batch.
-/

open Lean (Json)

namespace Debundle.Checker.Resolved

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

/-- What `bundle_files` stands for in each list of one chunk, in source order. -/
structure FileImports where
  /-- Every file that the original module requested. -/
  entry : List String
  /-- For each owner, the files whose imported names its units use. -/
  owners : Std.HashMap String (List String)

/-- Read the original imports of `file` against the ownership of its units. A module whose names
no owned unit uses is requested by the entry alone, as is a side-effect import. -/
def fileImports (input : GraphInput) (file : String) (ownership : EsmSplit.ResolvedOwnership) :
    Except String FileImports := do
  let some ⟨module, original, base⟩ := input.sourceIndex[file]?
    | throw s!"chunk {ownership.chunk}: module {file} is not reached from the entry"
  let rows ← (graphUnitsToFileOrdinals base module.nodes.size original.body).mapError fun why =>
    s!"chunk {ownership.chunk}: {why}"
  let mut used : Std.HashMap String (Std.HashSet CoreJS.Name) := {}
  for (ordinal, stmt) in rows do
    let some owner := ownership.units[ordinal.toNat]?.bind (·.owner) | continue
    used := used.alter owner fun names => some ((names.getD {}).insertMany stmt.free)
  let providers := ImportProviders.index original.imports
  return {
    entry := (original.imports.map (·.source)).eraseDups
    owners := used.map fun _ names => ((ImportProviders.usedBy providers names).map (·.source)).eraseDups }

/-- An authored `imports:` row as graph module paths. Only `bundle_files` stands for several,
the given `bundleFiles`. -/
def importPaths (chunk file : String) (chunkModules : List ChunkModule) (bundleFiles : List String) :
    ImportEntry → Except String (List String)
  | .module owner => return [moduleTarget file chunk owner]
  | .chunk id => return [← bound id]
  | .qualified id owner => return [moduleTarget (← bound id) id owner]
  | .bundleFiles => return bundleFiles
where
  bound (id : String) : Except String String := do
    let some module := ChunkModule.lookup chunkModules id
      | throw s!"chunk {chunk}: imports: chunk `{id}` has no --chunk binding"
    return module

/-- Resolve an authored list. A list that leaves its bundle files to the source cannot also
name another chunk. -/
def importList (chunk file : String) (chunkModules : List ChunkModule) (bundleFiles : List String)
    (rows : List ImportEntry) : Except String (List String) := do
  if rows.contains .bundleFiles then
    for row in rows do
      match row with
      | .chunk id | .qualified id _ =>
        if id != chunk then
          throw s!"chunk {chunk}: imports: `bundle_files` cannot share a list with a row for another chunk (`{id}`)"
      | .module _ | .bundleFiles => pure ()
  return (← rows.mapM (importPaths chunk file chunkModules bundleFiles)).flatten

/-- An owner cannot enter planning without its ordered requests. -/
structure OwnerRow where
  owner : String
  requests : List String

structure CompleteChunk where
  chunk : String
  file : String
  ownership : EsmSplit.ResolvedOwnership
  members : Array (List (String × String))
  requests : List String
  owners : List OwnerRow

abbrev CompleteLayout := List CompleteChunk

/-- Resolve every mandatory row before planning even the first move. -/
def complete (input : GraphInput) (chunks : List ChunkPlacement) (bindings : List ChunkModule) :
    Except String CompleteLayout :=
  chunks.mapM fun c => do
    let files ← fileImports input c.file c.placement.ownership
    let resolve := importList c.chunk c.file bindings
    let some row := c.placement.chunkImports
      | throw s!"missing chunk_imports.{c.chunk}; write [] for no requests"
    let requests ← resolve files.entry row
    let owners ← c.placement.ownership.owners.mapM fun owner => do
      let some entries := c.placement.imports.lookup owner
        | throw s!"{c.chunk}::{owner}: missing imports; write [] for no requests"
      let requests ← resolve (files.owners.getD owner []) entries
      return ({ owner, requests } : OwnerRow)
    return { chunk := c.chunk, file := c.file, ownership := c.placement.ownership,
             members := c.placement.members, requests, owners }

def planSteps (input : GraphInput) (layout : CompleteLayout) : Except String (List Step) := do
  let mut result := #[]
  let sources := input.sourceIndex
  for placement in layout do
    let chunk := placement.chunk
    let file := placement.file
    let some ⟨module, original, base⟩ := sources[file]?
      | throw s!"chunk {chunk}: module {file} is not reached from the entry"
    if input.standIns.contains file then throw s!"chunk {chunk}: module {file} was read as an opaque stand-in"
    let spec ← (EsmSplit.resolvedOwnershipSpec placement.ownership chunk file module.nodes.size).mapError
      EsmSplit.PlacementError.display
    unless placement.members.size == module.nodes.size do
      throw s!"chunk {chunk}: member row count differs from source unit count"
    let rows ← (graphUnitsToFileOrdinals base module.nodes.size original.body).mapError fun why =>
      s!"chunk {chunk}: {why}"
    let rows := Std.HashMap.ofList rows
    let summaries := module.nodes.mapIdx fun i node =>
      (rows[FileUnitOrdinal.ofNat i]?.map (summarizeUnit [] node)).getD default
    let members ← placement.members.mapIdxM fun i names => do
      let some summary := summaries[i]? | throw s!"chunk {chunk}: missing summary for unit {i}"
      let some node := module.nodes[i]? | throw s!"chunk {chunk}: missing source unit {i}"
      for (source, _) in names do
        unless summary.defs.contains source do
          let imported := match node.item with
            | .import_ decl => decl.specifiers.any (fun spec => Selector.Source.importName spec == source)
            | _ => false
          let reason := if imported then
              s!"cannot move import binding `{source}`; select the declaration that uses it instead"
            else
              s!"the resolver and the debundle CLI disagree on source unit {i}: it does not declare `{source}`"
          (field "units" <| EsmSplit.PlacementError.index i <| field "members" <| key source <|
            invalid reason)
            |>.mapError EsmSplit.PlacementError.display
      return names
    let mut moves := #[]
    for row in placement.owners do
      let owner := row.owner
      let selected := (spec.modules.lookup (owner ++ ".mjs")).getD []
      let claims ← selected.filterMapM fun i => do
        let some names := members[i]? | throw s!"chunk {chunk}: missing member row for unit {i}"
        return if names.isEmpty then none else some (i, names)
      moves := moves.push ({
        chunk, owner
        operation := { source := file, target := moduleTarget file chunk owner, units := selected,
                       importOrder := .declared row.requests }
        members := claims
      } : Move)
    result := result.push ({ moves := moves.toList, imports := [(file, placement.requests)] } : Step)
  return result.toList

def steps (input : GraphInput) (chunks : List ChunkPlacement) (bindings : List ChunkModule) :
    Except String (List Step) := do
  planSteps input (← complete input chunks bindings)

/-- Explain each back edge of a refusal (`Graph.BackEdge`) with the resolver's
ownership: for each reading module, its owner, the binding's readable name,
the declaring unit and where its owner stands. Returns the structured form
and a sentence per reading owner. Diagnostics only: nothing here is checked. -/
def explain (chunks : List ChunkPlacement) (moves : List Move)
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
      | some owner => .owned owner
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
def explainRefusal (chunks : List ChunkPlacement) (moves : List Move)
    (refusal : Refusal) : Except String Refusal := do
  if refusal.backEdges.isEmpty then return refusal
  let (rows, sentences) ← explain chunks moves refusal.backEdges
  if rows.isEmpty then return refusal
  return { refusal with
    reason := s!"{". ".intercalate sentences} (checker: {refusal.reason})"
    missingDependencies := some rows }

/-- Chunk rows and target rows have distinct authors. Never override either. -/
def Step.batch (steps : List Step) : Operation :=
  .batch (steps.flatMap fun step => step.moves.map (·.operation)) (steps.flatMap (·.imports))

end Debundle.Checker.Resolved

end
