module

public import Lean.Util.SCC
public import Operations.Graph
public import Operations.Placement
public import EsmSplit.Bundle
public import EsmSplit.ResolverExport
import Operations.ImportProviders
import Selector.Source

public section

/-!
# Moves from authored selector ownership

Converts in-memory selector ownership into graph moves: one move per owner, in
the authored
`import_order`, each declaring its target's import list (README § Import
order), grouped into steps (`stepOrder`): owners that read later owners move
together with them. Nothing here is trusted. Every move is checked exactly
like a hand-written one, so a wrong conversion can only yield a refused or
unwanted move, never an unsound one.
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
  /-- The import list `import_order` derives for the target; the declared one
  unless the spec authored `imports:` (`authored`). -/
  derived : List String
  authored : Bool

def Move.toJson (move : Move) : Json :=
  let op := move.operation
  Json.mkObj [
    ("chunk", .str move.chunk), ("owner", .str move.owner), ("source", .str op.source),
    ("target", .str op.target), ("units", Lean.toJson op.units), ("importOrder", Lean.toJson op.importOrder.order),
    ("members", Json.mkObj (move.members.map fun (unit, names) =>
      (toString unit, Json.mkObj (names.map fun (source, readable) => (source, .str readable)))))]

/-- The moves of one step (`stepOrder`), checked together, and the chunk's import list after them. -/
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

/-- The steps of owners in `import_order`, where row `k` lists the owners it reads: the
strongly connected components of the reads, so only owners in an import cycle move together.
Each step follows the steps it reads (an owner read from a later position moves first and
DFS evaluates it first); within one, owners keep `import_order`. -/
def stepOrder (reads : Array (List Nat)) : List (List Nat) :=
  (Lean.SCC.scc (List.range reads.size) fun k => reads[k]!).map List.mergeSort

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

/-- Convert each `(chunk ID, graph module path, export)` in order and pass
each step to `accept`, which returns its refusal, or `none` once applied. Even when a cycle fails on its first
move, retry each singleton to obtain its own refusal evidence. `excluded` lists
`(chunk ID, owner)` pairs whose units stay in their chunk. A step that `accept`
does not apply leaves its owners' units in the chunk too, so the rest of the
chunk converts exactly as with those owners in `excluded`. Targets are
`<chunk directory>/<chunk ID>/<owner>.mjs` either way. `chunkModules` binds
chunk IDs to module paths for `chunk:` entries of authored lists.

Each target declares an import list (README § Import order): the spec's
`imports:` when authored, else derived from `import_order`:
- within a step, each owner after the first imports its predecessor first;
- then the original providers whose bindings its units use, the other owners
  it reads in `import_order`, and the chunk itself last for a binding left there;
- the chunk imports its original providers, then the steps in order, each as
  its last owner first, so each step's owners evaluate in `import_order`. -/
def convert {σ : Type} (input : GraphInput) (chunks : List ChunkPlacement)
    (chunkModules : List ChunkModule) (excluded : List ChunkOwner)
    (accept : Step → StateT σ (Except String) (Option Refusal)) :
    StateT σ (Except String) Unit := do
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
    let declared := EsmSplit.UnitSummaries.declIdx summaries.toList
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
    let authored := placement.imports
    let selections := placement.ownership.owners.flatMap fun owner =>
      let units := (spec.modules.lookup (owner ++ ".mjs")).getD []
      if excluded.contains { chunk, owner } then []
      else if chunkPlacement.intervalCatchall == some owner then intervals owner units
      else [(owner, units)]
    let order := selections.map Prod.fst
    unless order.Nodup do throw s!"chunk {chunk}: catchall interval collides with a selected owner"
    let units := Std.HashMap.ofList selections
    let chunkImports ← placement.chunkImports.mapM (m := Except String) fun entries =>
      entries.mapM (importPath chunk file chunkModules)
    if order.isEmpty then
      if let some requests := chunkImports then
        let _ ← accept { moves := [], imports := [(file, requests)] }
    let selectedOf (owner : String) : List Nat :=
      units.getD owner []
    let ownerOf : Std.HashMap Nat Nat := Std.HashMap.ofList <|
      order.zipIdx.flatMap fun (owner, k) => (selectedOf owner).map (·, k)
    let target (k : Nat) := moduleTarget file chunk order[k]!
    -- The units each owner's units mention outside it.
    let mentioned (k : Nat) : List Nat :=
      let selected := selectedOf order[k]!
      (selected.flatMap fun i => summaries[i]!.eager ++ summaries[i]!.lazy).filterMap fun name =>
        (declared.getD name []).head?.bind fun unit => if selected.contains unit then none else some unit
    let reads := (Array.range order.length).map fun k =>
      ((mentioned k).filterMap (ownerOf[·]?)).eraseDups.filter (· != k)
    let providersOf (selected : List Nat) : List String :=
      let free := selected.flatMap fun i =>
        (rows[FileUnitOrdinal.ofNat i]?.map (·.free)).getD []
      (ImportProviders.usedBy original.imports free.contains).map (·.source)
    -- Owners in the checked layout, by step, and the list each unauthored one declares.
    let mut moved : Array (List Nat) := #[]
    let mut chains : Std.HashMap Nat (List String) := {}
    let mut lists : Std.HashMap Nat (List String) := {}
    for group in stepOrder reads do
      -- A refused step of several owners is retried one owner at a time, in `import_order`:
      -- an owner may still read a later one through a name the chunk already exports.
      let mut whole := false
      for (attempt, i) in (group :: if group.length > 1 then group.map ([·]) else []).zipIdx do
        if whole then break
        let present (k : Nat) := attempt.contains k || moved.any (·.contains k)
        let derive (k : Nat) (chain : List String) : List String :=
          let owners := (reads[k]!.filter present).mergeSort.map target
          -- A unit no moved owner holds stays in the chunk.
          let backEdge := (mentioned k).any fun unit => (ownerOf[unit]?).all (!present ·)
          (chain ++ providersOf (selectedOf order[k]!) ++ owners ++ (if backEdge then [file] else [])).eraseDups
        let mut moves := #[]
        let mut declared := #[]
        for (k, n) in attempt.zipIdx do
          let owner := order[k]!
          let selected := selectedOf owner
          let chain := if n == 0 then [] else [target attempt[n - 1]!]
          let derived := derive k chain
          let list ← match authored.lookup owner with
            | some entries => entries.mapM fun entry => importPath chunk file chunkModules entry
            | none => pure derived
          declared := declared.push (k, chain, derived)
          moves := moves.push {
            chunk, owner, derived, authored := (authored.lookup owner).isSome
            operation := { source := file, target := target k, units := selected, importOrder := .declared list }
            members := selected.filterMap fun i => let names := members[i]!; if names.isEmpty then none else some (i, names) }
        -- Only owners in this attempt become present. If the earlier owner reads none
        -- of them, both its visible providers and its back edge are unchanged.
        let redeclared := moved.toList.flatten.filterMap fun k =>
          if (authored.lookup order[k]!).isSome || !reads[k]!.any attempt.contains then none else
            let list := derive k (chains.getD k [])
            if lists[k]? == some list then none else some (k, list)
        let steps := moved.push attempt
        let chunkList := (original.imports.map (·.source)).eraseDups ++ steps.toList.flatMap fun step =>
          match step.getLast? with
          | some last => (last :: step.dropLast).map target
          | none => []
        let imports := redeclared.map (fun (k, list) => (target k, list)) ++ [(file, chunkImports.getD chunkList)]
        let refusal ← accept { moves := moves.toList, imports }
        let accepted := refusal.isNone
        if i == 0 then
          whole := accepted
        if accepted then
          moved := steps
          for (k, chain, derived) in declared do
            chains := chains.insert k chain
            lists := lists.insert k derived
          for (k, list) in redeclared do lists := lists.insert k list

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

/-- Name each authored import list of `step` that differs from the derived one, ahead of
a refusal that is not about the lists themselves. A suggestion only: nothing applies the
derived list. -/
def Step.hint (step : Step) (refusal : Refusal) : Refusal :=
  let differing := step.moves.filter fun m => m.authored && m.operation.importOrder.order != m.derived
  if differing.isEmpty || refusal.kind == .importList then refusal
  else { refusal with reason := "; ".intercalate (differing.map fun m =>
    s!"{m.chunk}::{m.owner}: authored imports {m.operation.importOrder.order}; derived list would be {m.derived}") ++
    s!" ({refusal.reason})" }

/-- Every converted step, each as if all earlier ones were applied. -/
def steps (input : GraphInput) (chunks : List ChunkPlacement) (chunkModules : List ChunkModule)
    (excluded : List ChunkOwner) : Except String (List Step) := do
  let ((), result) ← (convert input chunks chunkModules excluded fun step => do
    modify (·.push step)
    return none).run #[]
  return result.toList

/-- All steps as one batch: every move, each declaring its target's list after the last step,
and each chunk's list after its last step. -/
def Step.batch (steps : List Step) : Operation :=
  let imports := steps.foldl (init := []) fun acc step =>
    step.imports.foldl (init := acc) fun acc (m, order) => (acc.filter (·.1 != m)) ++ [(m, order)]
  let moves := steps.flatMap fun step => step.moves.map fun move =>
    match imports.lookup move.operation.target with
    | some order => { move.operation with importOrder := .declared order }
    | none => move.operation
  let targets := moves.map (·.target)
  .batch moves (imports.filter fun (m, _) => !targets.contains m)

/-- With some request lists fixed, try one permutation of the entry's existing
requests. Keep its original providers first and visit its moved owners by
their first source ordinal. Other modules keep their full converted lists. -/
private def mixedEntryOrder? (entry : String) (chunks : List ChunkPlacement) (steps : List Step)
    (moves : List Move) : Option Step := do
  let chunk ← chunks.find? (·.file == entry)
  guard chunk.placement.chunkImports.isNone
  let rank := Std.HashMap.ofList (moves.filterMap fun m => do
    guard (m.operation.source == entry)
    return (m.operation.target, ← m.operation.units.head?))
  let imports := steps.flatMap (·.imports)
  let requests ← imports.reverse.lookup entry
  let (providers, owners) := requests.span (!rank.contains ·)
  guard (owners.all rank.contains)
  let sorted := owners.mergeSort fun a b => rank.getD a 0 ≤ rank.getD b 0
  guard (sorted != owners)
  return ⟨moves, (imports.filter (·.1 != entry)) ++ [(entry, providers ++ sorted)]⟩

/-- Ask the batch planner for a source-order proposal using the existing physical
owners. In particular, never split an owner, move an unclaimed interval, or
drop a selected unit to make a schedule fit. Only import lists are inferred.
The caller checks the resulting batch again, including its selector readback. -/
def sourceOrder? (initial : GraphState) (existing : List String) (chunks : List ChunkPlacement)
    (steps : List Step) : Option (Step × Option (Array GraphPart)) := do
  let moves := steps.flatMap (·.moves)
  guard (!moves.isEmpty)
  if chunks.any (fun c => !c.placement.imports.isEmpty || c.placement.chunkImports.isSome) then
    return (← mixedEntryOrder? initial.entry chunks steps moves, none)
  -- Discard only derived lists. The proposal is optional and owns no
  -- placement decisions; the final check runs on the original owner order.
  guard (moves.all (!·.authored))
  let requests := moves.map fun move => { move.operation with importOrder := .exact [] }
  let (lists, parts) ← (initial.inferredImports existing requests).toOption
  let orders := Std.HashMap.ofList lists
  let targets := Std.HashSet.ofList (moves.map (·.operation.target))
  let planned ← moves.mapM fun move => do
    let order ← orders[move.operation.target]?
    return { move with derived := order, operation := { move.operation with importOrder := .declared order } }
  let imports := lists.filter fun (name, _) => !targets.contains name
  return ({ moves := planned, imports }, some parts)

end EsmSplit.Approaches.Operations.Resolved

end
