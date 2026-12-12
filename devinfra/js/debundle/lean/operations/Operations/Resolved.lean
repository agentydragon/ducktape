import Lean.Util.SCC
import Operations.Graph
import EsmSplit.Bundle
import EsmSplit.ResolverExport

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
  /-- For a phased owner, the physical modules and the owner's units in each. -/
  fragments : List StartupPhase := []

def Move.targetOf (move : Move) (unit : Nat) : String :=
  ((move.fragments.find? fun phase => phase.units.contains unit).map (·.target)).getD move.operation.target

private def phaseJson (phase : StartupPhase) : Json :=
  Json.mkObj [("target", .str phase.target), ("units", Lean.toJson phase.units)]

def Move.toJson (move : Move) : Json :=
  let op := move.operation
  Json.mkObj ([
    ("chunk", .str move.chunk), ("owner", .str move.owner), ("source", .str op.source),
    ("target", .str op.target), ("units", Lean.toJson op.units), ("importOrder", Lean.toJson op.importOrder.order),
    ("members", Json.mkObj (move.members.map fun (unit, names) =>
      (toString unit, Json.mkObj (names.map fun (source, readable) => (source, .str readable)))))] ++
    if move.fragments.isEmpty then [] else [("fragments", .arr (move.fragments.map phaseJson).toArray)])

structure StartupInterval where
  first : Nat
  last : Nat

def StartupInterval.contains (interval : StartupInterval) (unit : Nat) : Bool :=
  interval.first ≤ unit && unit ≤ interval.last

structure StartupPlan where
  source : String
  phases : List StartupPhase
  retained : Option StartupInterval
  originalPathUnits : List Nat
  bindings : List (String × StartupInterval)
  retainedReaders : List (Nat × Nat × List String)
  /-- Authored owners and their units that stay in the source module, inside `retained`. An owner
  with no other unit has no entry in the verdict's `moves`. -/
  retainedOwners : List (String × List Nat)

/-- The moves of one step (`stepOrder`), checked together, and the chunk's import list after them. -/
structure Step where
  moves : List Move
  imports : List (String × List String)
  phases : Option StartupPlan := none

def Step.operation (step : Step) : Operation :=
  match step.phases with
  | some plan => .phases plan.source plan.phases
  | none => .batch (step.moves.map (·.operation)) step.imports

private def StartupInterval.toJson (span : StartupInterval) : Json :=
  Json.mkObj [("first", Lean.toJson span.first), ("last", Lean.toJson span.last)]

def StartupPlan.toJson (plan : StartupPlan) : Json :=
  let bindings := plan.bindings.map fun (binding, span) =>
    Json.mkObj [("binding", .str binding), ("interval", span.toJson)]
  let readers := plan.retainedReaders.map fun (declaration, reader, bindings) =>
    Json.mkObj [("declaration", Lean.toJson declaration), ("reader", Lean.toJson reader),
      ("bindings", Lean.toJson bindings)]
  let owners := plan.retainedOwners.map fun (owner, units) =>
    Json.mkObj [("owner", .str owner), ("units", Lean.toJson units)]
  Json.mkObj ([
    ("retainedOwners", .arr owners.toArray),
    ("source", .str plan.source), ("phases", .arr (plan.phases.map phaseJson).toArray),
    ("originalPathUnits", Lean.toJson plan.originalPathUnits),
    ("bindingGroups", Lean.toJson bindings), ("retainedReaders", Lean.toJson readers)] ++
    plan.retained.toList.map fun span => ("retained", span.toJson))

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
  moves.flatMap fun move => move.members.flatMap fun (unit, names) => names.filterMap fun (binding, readable) =>
    if binding == readable then none
    else some { chunk := move.chunk, owner := move.owner,
                operation := { module := move.targetOf unit, binding, to := readable } }

/-- The source bindings claiming each readable name in a chunk, in reverse rename order. -/
abbrev RenameClaims := Std.HashMap (String × String) (List String)

def renameClaims (renames : List Rename) : RenameClaims :=
  renames.foldl (init := ∅) fun claims r =>
    claims.alter (r.chunk, r.operation.to) fun names => some (r.operation.binding :: names.getD [])

/-- Refuse every rename whose readable name another rename also claims in the
same chunk. A chunk is one original module, which has one display table, so
accepting the first claim would make the outcome depend on order. -/
def distinct (claims : RenameClaims) (r : Rename) : Except RenameRefusal Unit := do
  let names := claims.getD (r.chunk, r.operation.to) []
  if names.length > 1 then
    throw { category := .duplicateName
            reason := s!"`{r.operation.to}` is the readable name of {names.length} bindings of chunk {r.chunk}: " ++
              ", ".intercalate (names.reverse.map (s!"`{·}`")) }

/-- An authored import refers to one owner in this chunk or another chunk. -/
inductive ImportEntry where
  | module (owner : String)
  | chunk (id : String)
  | qualified (id owner : String)
  deriving BEq

structure Placement where
  ownership : EsmSplit.ResolvedOwnership
  members : Array (List (String × String))
  imports : List (String × List ImportEntry)
  /-- Exact requests of the original chunk after extraction, including side-effect imports. -/
  chunkImports : Option (List ImportEntry) := none

structure ChunkPlacement where
  chunk : String
  file : String
  placement : Placement
  sourceOrder : Bool := false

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

private def coverUnit (span : StartupInterval) (unit : Nat) : StartupInterval :=
  ⟨min span.first unit, max span.last unit⟩

/-- Storage and all code that rebinds it share a module. With an exact schedule,
each such group also contains the executable units between its endpoints. -/
private def bindingGroups (summaries : Array EsmSplit.Stmt) :
    Array StartupInterval × List (String × StartupInterval) := Id.run do
  let mut spans : Std.HashMap String StartupInterval := {}
  for (summary, unit) in summaries.toList.zipIdx do
    for name in summary.defs do
      spans := spans.alter name (fun span => some (coverUnit (span.getD ⟨unit, unit⟩) unit))
  for (summary, unit) in summaries.toList.zipIdx do
    for name in summary.assigns do
      spans := spans.alter name (Option.map (coverUnit · unit))
  let bindings := spans.toList.filter (fun (_, span) => span.first < span.last)
  let intervals := bindings.map (·.2)
  let mut groups : Array StartupInterval := #[]
  for interval in intervals.mergeSort (fun a b => a.first ≤ b.first) do
    if let some prior := groups.back? then
      if interval.first ≤ prior.last then
        groups := groups.set! (groups.size - 1) (coverUnit prior interval.last)
        continue
    groups := groups.push interval
  return (groups, bindings.mergeSort (fun a b => a.1 ≤ b.1))

/-- Close a continuous region over co-location groups and directed dependencies.
Only newly covered units enter the worklist. -/
private def closeInterval (seed : StartupInterval) (groups : Std.HashMap Nat StartupInterval)
    (dependencies : Array (List Nat)) : StartupInterval × List (Nat × Nat) := Id.run do
  let mut span := seed
  let mut extensions := []
  let mut pending := List.range' span.first (span.last - span.first + 1)
  while let unit :: rest := pending do
    pending := rest
    let ends := (groups[unit]?.toList.flatMap fun group => [group.first, group.last])
    let mut expanded := ends.foldl coverUnit span
    for dependency in dependencies[unit]! do
      unless expanded.contains dependency do
        extensions := (unit, dependency) :: extensions
        expanded := coverUnit expanded dependency
    if expanded.first < span.first then
      pending := List.range' expanded.first (span.first - expanded.first) ++ pending
    if span.last < expanded.last then
      pending := List.range' (span.last + 1) (expanded.last - span.last) ++ pending
    span := expanded
  return (span, extensions.reverse)

/-- When a moved unit reads a private cell, move its producer with the prefix.
When the producer has to stay at the original URL, keep its readers there too. -/
private def privateDependencies (summaries : Array EsmSplit.Stmt) (publicLocals : List String) :
    Array (List Nat) × Array (List Nat) := Id.run do
  let declared := EsmSplit.Bundle.declIdx summaries.toList
  let publicSet := Std.HashSet.ofList publicLocals
  let producers := summaries.map fun row =>
    ((row.eager ++ row.lazy).filter (!publicSet.contains ·)).flatMap (declared.getD · []) |>.eraseDups
  let mut readers : Array (List Nat) := Array.replicate summaries.size []
  for (sites, reader) in producers.toList.zipIdx do
    for site in sites do
      readers := readers.modify site (reader :: ·)
  return (producers, readers)

/-- Infer the phase boundaries from the exact executable order and the original
module's binding and location constraints. The graph checks the resulting plan. -/
private def phaseStep (chunk file : String) (isEntry : Bool) (executable : List Nat)
    (summaries : Array EsmSplit.Stmt) (publicLocals : List String) (pinned : List Nat)
    (ownership : EsmSplit.ResolvedOwnership) (selected : List (String × List Nat))
    (members : Array (List (String × String))) : Except String (Option Step) := do
  let context := s!"--source-order {chunk}"
  let some first := executable.head? | return none
  let executableSet := Std.HashSet.ofList executable
  for (owner, units) in selected do
    unless units.all executableSet.contains do
      throw s!"{context}: owner `{owner}` claims a non-executable source unit"
  let requested := selected.flatMap (·.2)
  if requested.isEmpty then return none
  let (groups, bindings) := bindingGroups summaries
  let mut groupOf : Std.HashMap Nat StartupInterval := {}
  for group in groups do
    for unit in [group.first:group.last + 1] do
      groupOf := groupOf.insert unit group
  let (producers, readers) := privateDependencies summaries publicLocals
  let (movedPrefix, _) := closeInterval ⟨first, requested.foldl max first⟩ groupOf producers
  let retainedPlan := if pinned.any movedPrefix.contains then
    pinned.head?.map fun first =>
      closeInterval ⟨first, pinned.foldl max first⟩ groupOf readers
    else none
  let ownerOf := fun unit => ownership.units[unit]?.bind (·.owner)
  let retained := retainedPlan.map (·.1)
  -- The entry has no static importer that can run a continuation after it.
  -- Keep an unclaimed tail at its original URL instead of making a phase for it.
  let retained := if isEntry then
    retained.map fun span =>
      let tail := executable.filter (· > span.last)
      if tail.all (fun unit => (ownerOf unit).isNone && !requested.contains unit) then
        { span with last := tail.getLast?.getD span.last }
      else span
    else retained
  let inRetained := fun unit => retained.any (·.contains unit)
  let moved := if retained.isSome then executable.filter (!inRetained ·)
    else executable.takeWhile movedPrefix.contains
  if moved.isEmpty then throw s!"{context}: the original-path constraints retain the entire executable body"
  -- A binding group already wholly within one owner uses that owner's fragment.
  let mut mixedGroups : Std.HashSet Nat := {}
  for unit in moved do
    if let some group := groupOf[unit]? then
      if ownerOf unit != ownerOf group.first then
        mixedGroups := mixedGroups.insert group.first
  let selectedOwners := Std.HashSet.ofList (selected.map (·.1))
  let mut runs : Array ((Option String × Option Nat × Bool) × Array Nat) := #[]
  for unit in moved do
    let owner := ownerOf unit
    if let some name := owner then
      unless selectedOwners.contains name do
        throw s!"{context}: startup phases would move unit {unit} of excluded owner `{name}`"
    let range := (groupOf[unit]?.map (·.first)).filter mixedGroups.contains
    let afterRetained := retained.any (fun interval => unit > interval.last)
    let key := (if range.isSome then none else owner, range, afterRetained)
    match runs.back? with
    | some (previous, units) =>
      if previous == key then runs := runs.set! (runs.size - 1) (key, units.push unit)
      else runs := runs.push (key, #[unit])
    | none => runs := runs.push (key, #[unit])
  let mut named : Std.HashSet String := {}
  let phases := runs.toList.map fun ((owner, _, _), units) => (owner, units.toList)
  let mut physical : Array StartupPhase := #[]
  for (owner, units) in phases do
    let generated := s!"__startup/phase_{units.head!}"
    let mut path := generated
    if let some name := owner then
      unless named.contains name do
        path := name
        named := named.insert name
    physical := physical.push { target := moduleTarget file chunk path, units }
  let movedOwners := selected.map fun (owner, units) => (owner, units.filter (!inRetained ·))
  let moves ← (movedOwners.filter (!·.2.isEmpty)).mapM fun (owner, units) => do
    let owned := Std.HashSet.ofList units
    let fragments := physical.toList.filterMap fun phase =>
      let selected := phase.units.filter owned.contains
      if selected.isEmpty then none else some { phase with units := selected }
    let some first := fragments.head? | throw s!"{context}: no phase for owner `{owner}`"
    return {
      chunk
      owner
      fragments
      derived := []
      authored := false
      operation := { source := file, target := first.target, units, importOrder := .declared [] }
      members := units.filterMap fun unit =>
        let names := members[unit]!
        if names.isEmpty then none else some (unit, names) }
  let retainedReaders := ((retainedPlan.map (·.2)).getD []).map fun (declaration, reader) =>
    let used := summaries[reader]!.eager ++ summaries[reader]!.lazy
    (declaration, reader, (used.filter summaries[declaration]!.defs.contains).eraseDups)
  return some { moves, imports := [], phases := some {
    source := file
    phases := physical.toList
    retained
    originalPathUnits := pinned
    bindings
    retainedReaders
    retainedOwners := (selected.map fun (owner, units) => (owner, units.filter inRetained)).filter
      (!·.2.isEmpty) } }

/-- The steps of owners `[0, n)` in `import_order`, where owner `k` reads `reads k`: the
strongly connected components of the reads, so only owners in an import cycle move together.
Each step follows the steps it reads (an owner read from a later position moves first and
DFS evaluates it first); within one, owners keep `import_order`. -/
def stepOrder (n : Nat) (reads : Nat → List Nat) : List (List Nat) :=
  let adjacency := (Array.range n).map reads
  (Lean.SCC.scc (List.range n) fun k => adjacency[k]!).map List.mergeSort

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

/-- Convert each `(chunk ID, graph module path, export)` in order and pass
each step to `accept`, which returns its refusal, or `none` once applied. The
second argument, when given, is the step's refusal already known: `accept`
records it without checking. `excluded` lists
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
def convert {σ : Type} (entry : String) (input : GraphInput) (chunks : List ChunkPlacement)
    (chunkModules : List ChunkModule) (excluded : List ChunkOwner)
    (accept : Step → Option Refusal → StateT σ (Except String) (Option Refusal)) :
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
    let orderedRows ← (graphUnitsToFileOrdinals base module.nodes.size original.body).mapError fun why =>
      s!"chunk {chunk}: {why}"
    let rows := Std.HashMap.ofList orderedRows
    let summaries := module.nodes.mapIdx fun i node =>
      (rows[FileUnitOrdinal.ofNat i]?.map (summarizeUnit [] node)).getD default
    let declared := EsmSplit.Bundle.declIdx summaries.toList
    let members ← placement.members.mapIdxM fun i names => do
      for (source, _) in names do
        unless summaries[i]!.defs.contains source do
          (field "units" <| EsmSplit.PlacementError.index i <| field "members" <| key source <|
            invalid s!"the resolver and the operations CLI disagree on source unit {i}: it does not declare `{source}`")
            |>.mapError EsmSplit.PlacementError.display
      return names
    let authored := placement.imports
    let order := placement.ownership.owners.filter fun owner =>
      !excluded.contains { chunk, owner }
    let selectedOf (owner : String) : List Nat :=
      ((spec.modules.lookup (owner ++ ".mjs")).getD []).filterMap fun
        | .stmt i => some i
        | .name _ => none
    if chunkPlacement.sourceOrder then
      if let some step ← phaseStep chunk file (file == entry) (orderedRows.map (·.1.toNat)) summaries
          (original.exports.map Prod.snd) (input.originalPathUnits module orderedRows)
          placement.ownership (order.map fun owner => (owner, selectedOf owner)) members then
        let _ ← accept step none
      continue
    let chunkImports ← placement.chunkImports.mapM (m := Except String) fun entries =>
      entries.mapM (importPath chunk file chunkModules)
    if order.isEmpty then
      if let some requests := chunkImports then
        let _ ← accept { moves := [], imports := [(file, requests)] } none
    let ownerOf : Std.HashMap Nat Nat := Std.HashMap.ofList <|
      order.zipIdx.flatMap fun (owner, k) => (selectedOf owner).map (·, k)
    let target (k : Nat) := moduleTarget file chunk order[k]!
    -- The units each owner's units mention outside it.
    let mentioned (k : Nat) : List Nat :=
      let selected := selectedOf order[k]!
      (selected.flatMap fun i => summaries[i]!.eager ++ summaries[i]!.lazy).filterMap fun name =>
        (declared.getD name []).head?.bind fun unit => if selected.contains unit then none else some unit
    let reads (k : Nat) : List Nat := ((mentioned k).filterMap (ownerOf[·]?)).eraseDups.filter (· != k)
    let providersOf (selected : List Nat) : List String :=
      let free := selected.flatMap fun i =>
        (rows[FileUnitOrdinal.ofNat i]?.map (·.free)).getD []
      (original.imports.map (·.source)).eraseDups.filter fun provider =>
        original.imports.any fun req => req.source == provider && req.names.any (free.contains ·.2)
    -- Owners in the checked layout, by step, and the list each unauthored one declares.
    let mut moved : Array (List Nat) := #[]
    let mut chains : Std.HashMap Nat (List String) := {}
    let mut lists : Std.HashMap Nat (List String) := {}
    for group in stepOrder order.length reads do
      -- A refused step of several owners is retried one owner at a time, in `import_order`:
      -- an owner may still read a later one through a name the chunk already exports.
      let mut whole := false
      -- The group's first move refused while planning: its owner, planned alone from the
      -- same state, is refused the same way. Owners that read it still need a check: the
      -- chunk may export what they read.
      let mut known : Option Refusal := none
      for (attempt, i) in (group :: if group.length > 1 then group.map ([·]) else []).zipIdx do
        if whole then break
        let present (k : Nat) := attempt.contains k || moved.any (·.contains k)
        let derive (k : Nat) (chain : List String) : List String :=
          let owners := ((reads k).filter present).mergeSort.map target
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
        -- An earlier owner that reads one moving now imports it from its new module.
        let redeclared := moved.toList.flatten.filterMap fun k =>
          if (authored.lookup order[k]!).isSome then none else
            let list := derive k (chains.getD k [])
            if lists[k]? == some list then none else some (k, list)
        let steps := moved.push attempt
        let chunkList := (original.imports.map (·.source)).eraseDups ++ steps.toList.flatMap fun step =>
          match step.getLast? with
          | some last => (last :: step.dropLast).map target
          | none => []
        let imports := redeclared.map (fun (k, list) => (target k, list)) ++ [(file, chunkImports.getD chunkList)]
        let refusal ← accept { moves := moves.toList, imports } (if i == 1 then known else none)
        let accepted := refusal.isNone
        if i == 0 then
          whole := accepted
          known := refusal.filter fun r => r.planned && r.implicated == some [1]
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
      let move := moves.find? fun move =>
        if move.fragments.isEmpty then move.operation.target == reader
        else move.fragments.any fun phase =>
          phase.target == reader && readers.any fun unit => phase.units.contains unit.toNat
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
def steps (entry : String) (input : GraphInput) (chunks : List ChunkPlacement) (chunkModules : List ChunkModule)
    (excluded : List ChunkOwner) : Except String (List Step) := do
  let ((), result) ← (convert entry input chunks chunkModules excluded fun step _ => do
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

end EsmSplit.Approaches.Operations.Resolved
