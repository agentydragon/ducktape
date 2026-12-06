import Lean.Util.SCC
import Operations.Graph
import EsmSplit.Bundle
import EsmSplit.ResolverExport

/-!
# Moves from resolved selector ownership

Converts selector-resolver exports (`docs/selector_resolution.md`, "Exporting
resolved ownership") into graph moves: one move per owner, in the export's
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
resolver's readable names for bindings it declares, `(source, readable)`. -/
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

/-- A rename of a moved binding to the resolver's readable name. -/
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
  deriving BEq

structure Placement where
  ownership : EsmSplit.ResolvedOwnership
  sourceSha256 : String
  members : Array (List (String × String))
  imports : List (String × List ImportEntry)
  /-- Input file and optional batch position, for validation errors. -/
  context : String := ""

private def addContext (context why : String) : String :=
  if context.endsWith ": " then context ++ display why
  else context ++ (if why.startsWith "." || why.startsWith "[" then "" else ": ") ++ why

private def importEntry (entry : Json) : Except String ImportEntry := do
  unless (← entry.getObj?).size == 1 do
    throw s!"imports: expected one string `module` or `chunk` key, got {entry.compress}"
  match entry.getObjVal? "module", entry.getObjVal? "chunk" with
  | .ok (.str owner), .error _ => pure (.module owner)
  | .error _, .ok (.str id) => pure (.chunk id)
  | _, _ => throw s!"imports: expected one string `module` or `chunk` key, got {entry.compress}"

private def memberNames (unit : Json) : Except String (List (String × String)) := do
  match unit.getObjVal? "members" with
  | .error _ => return []
  | .ok members => field "members" do
      (← members.getObj?).toList.mapM fun (source, readable) => do
        return (source, ← key source (readable.getStr?.mapError fun _ => "expected a string"))

/-- Decode a placement once, before it is used by conversion and diagnostics. -/
def Placement.decode (json : Json) : Except String Placement := do
  let ownership := Json.mkObj ((← json.getObj?).toList.filter (·.1 != "module_imports"))
  let imports ← match json.getObjVal? "module_imports" with
    | .error _ => pure []
    | .ok lists => field "module_imports" do
        (← lists.getObj?).toList.mapM fun (owner, entries) => key owner do
          let entries ← entries.getArr?
          return (owner, ← entries.toList.zipIdx.mapM fun (entry, i) => index i (importEntry entry))
  return {
    ownership := ← EsmSplit.decodeResolvedOwnership ownership
    sourceSha256 := ← field "source_sha256" ((← required json "source_sha256").getStr?.mapError fun _ => "expected a string")
    members := ← field "units" do
      (← (← json.getObjVal? "units").getArr?).mapIdxM fun i unit => index i (memberNames unit)
    imports }

/-- The chunk exports in a resolver output: one object, or `{"placements": [...]}` from a batch. -/
def exports (file : String) (json : Json) : Except String (List Placement) := do
  let single := file ++ ": "
  match json.getObjVal? "placements" with
  | .ok rows =>
    let rows ← (field "placements" rows.getArr?).mapError (addContext single)
    rows.toList.zipIdx.mapM fun (row, i) => do
      let context := s!"{file}: placements[{i}]"
      let placement ← (Placement.decode row).mapError (addContext context)
      return { placement with context }
  | .error _ => do
    let placement ← (Placement.decode json).mapError (addContext single)
    return [{ placement with context := single }]

private def directory (file : String) : String :=
  String.join ((file.splitOn "/").dropLast.map (· ++ "/"))

/-- The steps of owners `[0, n)` in `import_order`, where owner `k` reads `reads k`: the
strongly connected components of the reads, so only owners in an import cycle move together.
Each step follows the steps it reads (an owner read from a later position moves first and
DFS evaluates it first); within one, owners keep `import_order`. -/
def stepOrder (n : Nat) (reads : Nat → List Nat) : List (List Nat) :=
  let adjacency := (Array.range n).map reads
  (Lean.SCC.scc (List.range n) fun k => adjacency[k]!).map List.mergeSort

/-- An authored `imports:` entry as a graph module path. -/
private def importPath (chunk file : String) (chunkModules : List (String × String)) (entry : ImportEntry) :
    Except String String := do
  match entry with
  | .module owner => return directory file ++ chunk ++ "/" ++ owner ++ ".mjs"
  | .chunk id =>
    let some module := chunkModules.lookup id
      | throw s!"chunk {chunk}: imports: chunk `{id}` has no --chunk binding"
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
`imports:` (`module_imports`) when authored, else derived from `import_order`:
- within a step, each owner after the first imports its predecessor first;
- then the original providers whose bindings its units use, the other owners
  it reads in `import_order`, and the chunk itself last for a binding left there;
- the chunk imports its original providers, then the steps in order, each as
  its last owner first, so each step's owners evaluate in `import_order`. -/
def convert {σ : Type} (input : GraphInput) (chunks : List (String × String × Placement))
    (chunkModules : List (String × String)) (excluded : List (String × String))
    (accept : Step → Option Refusal → StateT σ (Except String) (Option Refusal)) :
    StateT σ (Except String) Unit := do
  for (chunk, owner) in excluded do
    unless chunks.any fun (id, _, placement) =>
        id == chunk && placement.ownership.owners.contains owner do
      throw s!"excluded owner {chunk}::{owner} is not in any resolved import order"
  for (chunk, file, placement) in chunks do
    let some index := input.files.findIdx? (·.1.name == file)
      | throw s!"chunk {chunk}: module {file} is not reached from the entry"
    if input.standIns.contains file then throw s!"chunk {chunk}: module {file} was read as an opaque stand-in"
    let some (module, original, _) := input.files[index]? | throw s!"chunk {chunk}: missing module {file}"
    let base := (input.files.extract 0 index).foldl (· + ·.1.nodes.size) 0
    -- Fingerprint: the frontend checked `source_sha256` against the bytes it parsed.
    -- Census: the export must number units exactly as `ESTreeUnits.nodes` does.
    let spec ← (resolvedOwnershipSpec placement.ownership chunk file module.nodes.size).mapError (addContext placement.context)
    let rows := Std.HashMap.ofList (original.body.map fun (id, stmt) => (id - base, stmt))
    let summaries := module.nodes.mapIdx fun i node =>
      (rows[i]?.map (summarizeUnit [] node)).getD default
    let declared := EsmSplit.Bundle.declIdx summaries.toList
    let members ← placement.members.mapIdxM fun i names => do
      for (source, _) in names do
        unless summaries[i]!.defs.contains source do
          (field "units" <| EsmSplit.PlacementError.index i <| field "members" <| key source <|
            throw s!"the resolver and the operations CLI disagree on source unit {i}: it does not declare `{source}`")
            |>.mapError (addContext placement.context)
      return names
    let authored := placement.imports
    let order := placement.ownership.owners.filter fun owner => !excluded.contains (chunk, owner)
    let selectedOf (owner : String) : List Nat :=
      ((spec.modules.lookup (owner ++ ".mjs")).getD []).filterMap fun
        | .stmt i => some i
        | .name _ => none
    let ownerOf : Std.HashMap Nat Nat := Std.HashMap.ofList <|
      order.zipIdx.flatMap fun (owner, k) => (selectedOf owner).map (·, k)
    let target (k : Nat) := directory file ++ chunk ++ "/" ++ order[k]! ++ ".mjs"
    -- The units each owner's units mention outside it.
    let mentioned (k : Nat) : List Nat :=
      let selected := selectedOf order[k]!
      (selected.flatMap fun i => summaries[i]!.eager ++ summaries[i]!.lazy).filterMap fun name =>
        (declared.getD name []).head?.bind fun unit => if selected.contains unit then none else some unit
    let reads (k : Nat) : List Nat := ((mentioned k).filterMap (ownerOf[·]?)).eraseDups.filter (· != k)
    let providersOf (selected : List Nat) : List String :=
      let free := selected.flatMap fun i => (rows[i]?.map (·.free)).getD []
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
        let imports := redeclared.map (fun (k, list) => (target k, list)) ++ [(file, chunkList)]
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

/-- Where the owner of a unit left in its chunk stands when a check finds a
back edge to it. -/
inductive Standing where
  /-- No owner claims the unit: a spec gap. -/
  | unclaimed
  /-- Left in the chunk by `--exclude`. -/
  | excluded (owner : String)
  /-- The owner's own move was refused earlier, so this refusal cascades from it. -/
  | refused (owner reason : String)
  /-- The owner's move is in the checked layout. -/
  | owned (owner : String)

def Standing.status : Standing → String
  | .unclaimed => "unclaimed"
  | .excluded _ => "excluded"
  | .refused .. => "refused"
  | .owned _ => "owned"

def Standing.describe : Standing → String
  | .unclaimed => "unclaimed"
  | .excluded owner => s!"owned by {owner}, excluded"
  | .refused owner reason =>
    let reason := if reason.length ≤ 160 then reason else (reason.take 160).toString ++ "…"
    s!"owned by {owner}, whose move was refused: {reason}"
  | .owned owner => s!"owned by {owner}"

/-- What the operation log has done with owners that did not move: `(chunk ID, owner)`
pairs, with the refusal reason for `refused`. -/
structure Progress where
  excluded : List (String × String) := []
  refused : List ((String × String) × String) := []

/-- Explain each back edge of a refusal (`Graph.BackEdge`) with the resolver's
ownership: for each reading module, its owner, the binding's readable name,
the declaring unit and where its owner stands. Returns the structured form
and a sentence per reading owner. Diagnostics only: nothing here is checked. -/
def explain (chunks : List (String × String × Placement)) (moves : List Move) (progress : Progress)
    (edges : List BackEdge) : Except String (List Json × List String) := do
  let mut rows := #[]
  let mut sentences : Array (String × Array String) := #[]
  for edge in edges do
    let some (chunk, _, placement) := chunks.find? (·.2.1 == edge.module) | continue
    let some declaring := edge.declaring.head? | continue
    let some unit := placement.ownership.units[declaring]? | throw s!"chunk {chunk}: no unit {declaring}"
    let readable := placement.members[declaring]?.bind (·.lookup edge.binding)
    let standing : Standing := match unit.owner with
      | some owner =>
        if progress.excluded.contains (chunk, owner) then .excluded owner
        else match progress.refused.lookup (chunk, owner) with
          | some reason => .refused owner reason
          -- An owner that reads a later one moves in the same step, so every other owner has moved.
          | none => .owned owner
      | none => .unclaimed
    for (reader, readers) in edge.readers do
      let move := moves.find? (·.operation.target == reader)
      let label := (move.map fun m => s!"{m.chunk}::{m.owner}").getD reader
      let name := (readable.map fun r => s!"`{edge.binding}` ({r})").getD s!"`{edge.binding}`"
      let sentence := s!"{name}, unit {declaring}, {standing.describe}"
      sentences := match sentences.findIdx? (·.1 == label) with
        | some i => sentences.modify i fun (l, xs) => (l, xs.push sentence)
        | none => sentences.push (label, #[sentence])
      let owner : Standing → Option String
        | .unclaimed => none
        | .excluded o | .refused o _ | .owned o => some o
      rows := rows.push <| Json.mkObj <|
        [("readerModule", .str reader)] ++
        (move.map fun m => [("readerChunk", .str m.chunk), ("readerOwner", .str m.owner)]).getD [] ++
        [("readerUnits", Lean.toJson readers), ("binding", .str edge.binding)] ++
        (readable.map fun r => [("readable", .str r)]).getD [] ++
        [("chunk", .str chunk), ("module", .str edge.module), ("declaringUnit", Lean.toJson declaring),
         ("status", .str standing.status)] ++
        ((owner standing).map fun o => [("owner", .str o)]).getD [] ++
        (match standing with
          | .refused _ reason => [("ownerRefusal", .str reason)]
          | _ => [])
  return (rows.toList, sentences.toList.map fun (label, xs) =>
    s!"{label} reads {xs.size} binding(s) left in its chunk: {"; ".intercalate xs.toList}")

/-- `refusal` with its back edges explained (`explain`): the sentences lead
its reason, which keeps the checker's own wording after them. -/
def Progress.explainRefusal (progress : Progress) (chunks : List (String × String × Placement)) (moves : List Move)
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
  if differing.isEmpty || (refusal.reason.splitOn ": imports: ").length > 1 then refusal
  else { refusal with reason := "; ".intercalate (differing.map fun m =>
    s!"{m.chunk}::{m.owner}: authored imports {m.operation.importOrder.order}; derived list would be {m.derived}") ++
    s!" ({refusal.reason})" }

/-- Every converted step, each as if all earlier ones were applied. -/
def steps (input : GraphInput) (chunks : List (String × String × Placement)) (chunkModules : List (String × String))
    (excluded : List (String × String)) : Except String (List Step) := do
  let ((), result) ← (convert input chunks chunkModules excluded fun step _ => do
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
