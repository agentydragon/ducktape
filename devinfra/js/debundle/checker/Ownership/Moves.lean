module

public import Checker.Graph.Transition
public import Checker.Graph.SourceIndex
public import Checker.Ownership.Placement
public import SplitPlan.Bundle
public import SplitPlan.ResolverExport
import Selector.Source

public section

open Debundle.Request

/-!
# Moves from authored selector ownership

Freeze one plan per chunk. The author supplies the final entry row, so
moving only a prefix of its owners would require inventing intermediate
rows. Check all chunks together in one batch.
-/

open Lean (Json)

namespace Debundle.Checker.Resolved

open SplitPlan.PlacementError

/-- One batched move of an owner's units. `members` maps each moved unit to the
authored readable names for bindings it declares, `(source, readable)`. -/
structure MemberClaim where
  source : String
  readable : String
  deriving Repr, DecidableEq, BEq, Hashable

structure UnitClaims where
  ordinal : Nat
  claims : List MemberClaim
  deriving Repr, DecidableEq, BEq

structure Move where
  chunk : String
  owner : String
  operation : MoveOperation
  members : List UnitClaims

@[expose] def Move.claimsFor (move : Move) (ordinal : Nat) : List MemberClaim :=
  (move.members.find? (·.ordinal == ordinal)).map (·.claims) |>.getD []

@[expose] def Move.hasClaim (move : Move) (ordinal : Nat) (source readable : String) : Bool :=
  (move.claimsFor ordinal).any fun claim => claim.source == source && claim.readable == readable

def Move.toJson (move : Move) : Json :=
  let op := move.operation
  Json.mkObj [
    ("chunk", .str move.chunk), ("owner", .str move.owner), ("source", .str op.source),
    ("target", .str op.target), ("units", Lean.toJson (op.units.map (·.toNat))),
    ("importOrder", Lean.toJson op.importOrder),
    ("members", Json.mkObj (move.members.map fun row =>
      (toString row.ordinal, Json.mkObj (row.claims.map fun claim => (claim.source, .str claim.readable)))))]

structure ChunkPlan where
  moves : List Move
  imports : ModuleImports

/-- The resolved proposal is the single source for move metadata and graph
layout. Receipts and execution consume projections of this value. -/
structure Proposal where
  chunks : List ChunkPlan

def Proposal.moves (proposal : Proposal) : List Move :=
  proposal.chunks.flatMap (·.moves)

/-- The complete graph request, including chunks that only declare imports. -/
def Proposal.layout (proposal : Proposal) : Layout :=
  { moves := proposal.moves.map (·.operation), imports := proposal.chunks.map (·.imports) }

theorem Proposal.selections (proposal : Proposal) :
    (proposal.moves.map (·.operation)).map Debundle.Checker.PlacementIntent.selection =
      proposal.layout.moves.map Debundle.Checker.PlacementIntent.selection := by
  rfl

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
  moves.flatMap fun move => move.members.flatMap fun row => row.claims.filterMap fun claim =>
    if claim.source == claim.readable then none
    else some { chunk := move.chunk, owner := move.owner,
                operation := { module := move.operation.target, binding := claim.source, to := claim.readable } }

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

/-- An authored `imports:` entry as a graph module path. -/
def importPath (chunk file : String) (chunkModules : List ChunkModule) (entry : ImportEntry) :
    Except String String := do
  match entry with
  | .module owner => return moduleTarget file chunk owner
  | .chunk id | .qualified id _ =>
    let some module := ChunkModule.lookup chunkModules id
      | throw s!"chunk {chunk}: imports: chunk `{id}` has no file; add `chunks.{id}.file` or pass --chunk"
    if let .qualified _ owner := entry then
      return moduleTarget module id owner
    return module

/-- An owner cannot enter planning without its ordered requests. -/
structure OwnerRow where
  owner : String
  requests : List String

structure CompleteChunk where
  chunk : String
  file : String
  ownership : SplitPlan.ResolvedOwnership
  members : Array (List (String × String))
  requests : List String
  owners : List OwnerRow

abbrev CompleteLayout := List CompleteChunk

/-- Resolve every mandatory row before planning even the first move. -/
def complete (chunks : List ChunkPlacement) (bindings : List ChunkModule) : Except String CompleteLayout :=
  chunks.mapM fun c => do
    let resolve := importPath c.chunk c.file bindings
    let some row := c.placement.chunkImports
      | throw s!"missing chunks.{c.chunk}.imports; write [] for no requests"
    let requests ← row.mapM resolve
    let owners ← c.placement.ownership.owners.mapM fun owner => do
      let some entries := c.placement.imports.lookup owner
        | throw s!"{c.chunk}::{owner}: missing imports; write [] for no requests"
      return ({ owner, requests := ← entries.mapM resolve } : OwnerRow)
    return { chunk := c.chunk, file := c.file, ownership := c.placement.ownership,
             members := c.placement.members, requests, owners }

def planProposal (input : GraphInput) (lookup : String → Option SourceEntry)
    (layout : CompleteLayout) : Except String Proposal := do
  let mut result := #[]
  for placement in layout do
    let chunk := placement.chunk
    let file := placement.file
    let some ⟨module, original, base⟩ := lookup file
      | throw s!"chunk {chunk}: module {file} is not reached from the entry"
    if input.standIns.contains file then throw s!"chunk {chunk}: module {file} was read as an opaque stand-in"
    let spec ← (SplitPlan.resolvedOwnershipSpec placement.ownership chunk file module.nodes.size).mapError
      SplitPlan.PlacementError.display
    unless placement.members.size == module.nodes.size do
      throw s!"chunk {chunk}: member row count differs from source unit count"
    let rows ← (graphUnitsToFileOrdinals base module.nodes.size original.body).mapError fun why =>
      s!"chunk {chunk}: {why}"
    let rows := Std.HashMap.ofList rows
    -- Only claimed names need declarations. Reads, writes and effects are
    -- computed later by GraphPart when it builds the layout.
    for h : i in [:placement.members.size] do
      let names := placement.members[i]
      if names.isEmpty then continue
      let defs := match rows[FileUnitOrdinal.ofNat i]? with
        | some stmt => stmt.bindings.map Prod.fst
        | none => []
      for (source, _) in names do
        unless defs.contains source do
          let some node := module.nodes[i]? | throw s!"chunk {chunk}: missing source unit {i}"
          let imported := match node.item with
            | .import_ decl => decl.specifiers.any (fun spec => Selector.Source.importName spec == source)
            | _ => false
          let reason := if imported then
              s!"cannot move import binding `{source}`; select the declaration that uses it instead"
            else
              s!"the resolver and the debundle CLI disagree on source unit {i}: it does not declare `{source}`"
          (field "units" <| SplitPlan.PlacementError.index i <| field "members" <| key source <|
            invalid reason)
            |>.mapError SplitPlan.PlacementError.display
    let mut moves := #[]
    for row in placement.owners do
      let owner := row.owner
      let selected := (spec[owner]?).getD []
      let claims ← selected.filterMapM fun i => do
        let some names := placement.members[i]? | throw s!"chunk {chunk}: missing member row for unit {i}"
        return if names.isEmpty then none else some {
          ordinal := i
          claims := names.map fun (source, readable) => { source, readable }
        }
      moves := moves.push ({
        chunk, owner
        operation := { source := file, target := moduleTarget file chunk owner,
                       units := selected.map FileUnitOrdinal.ofNat,
                       importOrder := row.requests }
        members := claims
      } : Move)
    result := result.push ({ moves := moves.toList, imports := { module := file, requests := placement.requests } } : ChunkPlan)
  return ⟨result.toList⟩

def propose (input : GraphInput) (chunks : List ChunkPlacement) (bindings : List ChunkModule) :
    Except String Proposal := do
  let sources := input.sourceIndex
  planProposal input (fun name => sources[name]?) (← complete chunks bindings)

/-- Explain each back edge of a refusal (`Graph.BackEdge`) with the resolver's
ownership: for each reading module, its owner, the binding's readable name,
the declaring unit and its owner. Returns the structured form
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
    let standing := (unit.owner.map (s!"owned by {·}")).getD "unclaimed"
    for (reader, readers) in edge.readers do
      let move := moves.find? (·.operation.target == reader)
      let label := (move.map fun m => s!"{m.chunk}::{m.owner}").getD reader
      let name := (readable.map fun r => s!"`{edge.binding}` ({r})").getD s!"`{edge.binding}`"
      let sentence := s!"{name}, unit {declaring.toNat}, {standing}"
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
        owner := unit.owner }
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

end Debundle.Checker.Resolved

end
