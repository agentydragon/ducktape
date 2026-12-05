import EsmSplit.Approaches.Operations.Graph
import EsmSplit.Bundle
import EsmSplit.ResolverExport

/-!
# Moves from resolved selector ownership

Converts selector-resolver exports (`docs/selector_resolution.md`, "Exporting
resolved ownership") into graph moves: one move per owner, in the export's
`import_order`, each declaring its target's import list (README § Import
order), grouped into steps: one per run of owners that import later owners
(`runs`), one per other owner. Nothing here is trusted. Every move is checked exactly
like a hand-written one, so a wrong conversion can only yield a refused or
unwanted move, never an unsound one.
-/

open Lean (Json)

namespace EsmSplit.Approaches.Operations.Resolved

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

/-- The moves of one run of `import_order` (or one owner outside any run),
checked together, and the chunk's import list after them. -/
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

/-- Refuse every rename whose readable name another rename in `renames` also
claims in the same chunk. A chunk is one original module, which has one
display table, so accepting the first claim would make the outcome depend on
order. -/
def distinct (renames : List Rename) : Rename → Except RenameRefusal Unit :=
  let claims := renames.foldl (init := (∅ : Std.HashMap (String × String) (List String))) fun claims r =>
    claims.alter (r.chunk, r.operation.to) fun names => some ((names.getD []) ++ [r.operation.binding])
  fun r => do
    let names := claims.getD (r.chunk, r.operation.to) []
    if names.length > 1 then
      throw { category := .duplicateName
              reason := s!"`{r.operation.to}` is the readable name of {names.length} bindings of chunk {r.chunk}: " ++
                ", ".intercalate (names.map (s!"`{·}`")) }

/-- The chunk exports in a resolver output: one object, or `{"placements": [...]}` from a batch. -/
def exports (json : Json) : Except String (List Json) := do
  match json.getObjVal? "placements" with
  | .ok rows => return (← rows.getArr?).toList
  | .error _ => return [json]

private def memberNames (unit : Json) : Except String (List (String × String)) := do
  match unit.getObjVal? "members" with
  | .error _ => return []
  | .ok members => (← members.getObj?).toList.mapM fun (source, readable) => return (source, ← readable.getStr?)

private def directory (file : String) : String :=
  String.join ((file.splitOn "/").dropLast.map (· ++ "/"))

/-- Maximal intervals `[i, j]` of positions covered by the forward edges `(i, j)`, `i < j`. -/
def runs (edges : List (Nat × Nat)) : List (Nat × Nat) :=
  (edges.mergeSort fun a b => a.1 ≤ b.1).foldl (init := []) fun merged (i, j) =>
    match merged with
    | (s, e) :: rest => if i ≤ e then (s, max e j) :: rest else (i, j) :: merged
    | [] => [(i, j)]
  |>.reverse

/-- The positions `[0, n)` grouped into runs and singletons, in order. -/
def groups (n : Nat) (edges : List (Nat × Nat)) : List (List Nat) := Id.run do
  let mut out := #[]
  let mut i := 0
  for (s, e) in runs edges do
    out := out ++ (List.range' i (s - i)).map ([·])
    out := out.push (List.range' s (e + 1 - s))
    i := e + 1
  return (out ++ (List.range' i (n - i)).map ([·])).toList

/-- An authored `imports:` entry as a graph module path. -/
private def importPath (chunk file : String) (chunkModules : List (String × String)) (entry : Json) :
    Except String String := do
  match entry.getObjValAs? String "module", entry.getObjValAs? String "chunk" with
  | .ok owner, .error _ => return directory file ++ chunk ++ "/" ++ owner ++ ".mjs"
  | .error _, .ok id =>
    let some module := chunkModules.lookup id
      | throw s!"chunk {chunk}: imports: chunk `{id}` has no --chunk binding"
    return module
  | _, _ => throw s!"chunk {chunk}: imports: expected one `module` or `chunk` key, got {entry.compress}"

/-- Convert each `(chunk ID, graph module path, export)` in order and pass
each step to `accept`, which says whether it was applied. `excluded` lists
`(chunk ID, owner)` pairs whose units stay in their chunk. A step that `accept`
does not apply leaves its owners' units in the chunk too, so the rest of the
chunk converts exactly as with those owners in `excluded`. Targets are
`<chunk directory>/<chunk ID>/<owner>.mjs` either way. `chunkModules` binds
chunk IDs to module paths for `chunk:` entries of authored lists.

Each target declares an import list (README § Import order): the spec's
`imports:` (`module_imports`) when authored, else derived from `import_order`:
- a run is a maximal interval of `import_order` covered by owners that read a
  later owner; its owners move as one step, and each owner after the first
  imports its predecessor first;
- then the original providers whose bindings its units use, the other owners
  it reads in `import_order`, and the chunk itself last for a binding left there;
- the chunk imports its original providers, then every moved owner in
  `import_order`, a run as its last owner first, so the module evaluation
  order is `import_order`. -/
def convert {σ : Type} (input : GraphInput) (chunks : List (String × String × Json))
    (chunkModules : List (String × String)) (excluded : List (String × String))
    (accept : Step → StateT σ (Except String) Bool) : StateT σ (Except String) Unit := do
  for (chunk, owner) in excluded do
    unless chunks.any fun (id, _, placement) =>
        id == chunk && ((placement.getObjValAs? (List String) "import_order").toOption.getD []).contains owner do
      throw s!"excluded owner {chunk}::{owner} is not in any resolved import order"
  for (chunk, file, placement) in chunks do
    let some index := input.files.findIdx? (·.1.name == file)
      | throw s!"chunk {chunk}: module {file} is not reached from the entry"
    if input.standIns.contains file then throw s!"chunk {chunk}: module {file} was read as an opaque stand-in"
    let some (module, original, _) := input.files[index]? | throw s!"chunk {chunk}: missing module {file}"
    let base := (input.files.extract 0 index).foldl (· + ·.1.nodes.size) 0
    -- Fingerprint: the frontend checked `source_sha256` against the bytes it parsed.
    -- Census: the export must number units exactly as `ESTreeUnits.nodes` does.
    -- `module_imports` is read below; the shared parser refuses fields its other callers would ignore.
    let ownership := Json.mkObj ((← placement.getObj?).toList.filter (·.1 != "module_imports"))
    let spec ← (parseResolvedSpec ownership chunk file module.nodes.size).mapError fun why => s!"chunk {chunk}: {why}"
    let rows := Std.HashMap.ofList (original.body.map fun (id, stmt) => (id - base, stmt))
    let summaries := module.nodes.mapIdx fun i node =>
      (rows[i]?.map (summarizeUnit [] node)).getD default
    let declared := EsmSplit.Bundle.declIdx summaries.toList
    let units ← placement.getObjValAs? (Array Json) "units"
    let members ← units.mapIdxM fun i unit => do
      let names ← memberNames unit
      for (source, _) in names do
        unless summaries[i]!.defs.contains source do
          throw s!"chunk {chunk}: the resolver and the operations CLI disagree on source unit {i}: it does not declare `{source}`"
      return names
    let authored : List (String × List Json) ← match placement.getObjVal? "module_imports" with
      | .error _ => pure []
      | .ok lists => (← lists.getObj?).toList.mapM fun (owner, entries) => return (owner, (← entries.getArr?).toList)
    let order := (← placement.getObjValAs? (List String) "import_order").filter fun owner => !excluded.contains (chunk, owner)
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
    let forward := (List.range order.length).flatMap fun k => (reads k).filterMap fun j =>
      if k < j then some (k, j) else none
    let providersOf (selected : List Nat) : List String :=
      let free := selected.flatMap fun i => (rows[i]?.map (·.free)).getD []
      (original.imports.map (·.source)).eraseDups.filter fun provider =>
        original.imports.any fun req => req.source == provider && req.names.any (free.contains ·.2)
    -- Owners in the checked layout, by step.
    let mut moved : Array (List Nat) := #[]
    for group in groups order.length forward do
      let present (k : Nat) := group.contains k || moved.any (·.contains k)
      let mut moves := #[]
      for (k, n) in group.zipIdx do
        let owner := order[k]!
        let selected := selectedOf owner
        let chain := if n == 0 then [] else [target group[n - 1]!]
        let owners := ((reads k).filter present).mergeSort.map target
        -- A unit no moved owner holds stays in the chunk.
        let backEdge := (mentioned k).any fun unit => (ownerOf[unit]?).all (!present ·)
        let derived := (chain ++ providersOf selected ++ owners ++ (if backEdge then [file] else [])).eraseDups
        let list ← match authored.lookup owner with
          | some entries => entries.mapM fun entry => importPath chunk file chunkModules entry
          | none => pure derived
        moves := moves.push {
          chunk, owner, derived, authored := (authored.lookup owner).isSome
          operation := { source := file, target := target k, units := selected, importOrder := .declared list }
          members := selected.filterMap fun i => let names := members[i]!; if names.isEmpty then none else some (i, names) }
      let steps := moved.push group
      let chunkList := (original.imports.map (·.source)).eraseDups ++ steps.toList.flatMap fun step =>
        match step.getLast? with
        | some last => (last :: step.dropLast).map target
        | none => []
      if ← accept { moves := moves.toList, imports := [(file, chunkList)] } then
        moved := steps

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
def explain (chunks : List (String × String × Json)) (moves : List Move) (progress : Progress)
    (edges : List BackEdge) : Except String (List Json × List String) := do
  let mut rows := #[]
  let mut sentences : Array (String × Array String) := #[]
  for edge in edges do
    let some (chunk, _, placement) := chunks.find? (·.2.1 == edge.module) | continue
    let units ← placement.getObjValAs? (Array Json) "units"
    let some declaring := edge.declaring.head? | continue
    let some unit := units[declaring]? | throw s!"chunk {chunk}: no unit {declaring}"
    let readable := (unit.getObjVal? "members").toOption.bind fun m => (m.getObjValAs? String edge.binding).toOption
    let standing : Standing ← match unit.getObjVal? "owner" with
      | .ok (.str owner) =>
        pure <| if progress.excluded.contains (chunk, owner) then .excluded owner
          else match progress.refused.lookup (chunk, owner) with
            | some reason => .refused owner reason
            -- An owner that reads a later one moves in the same step, so every other owner has moved.
            | none => .owned owner
      | .ok .null | .error _ => pure .unclaimed
      | .ok other => throw s!"chunk {chunk}: unit {declaring} has owner {other.compress}"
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
def Progress.explainRefusal (progress : Progress) (chunks : List (String × String × Json)) (moves : List Move)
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
def steps (input : GraphInput) (chunks : List (String × String × Json)) (chunkModules : List (String × String))
    (excluded : List (String × String)) : Except String (List Step) := do
  let ((), result) ← (convert input chunks chunkModules excluded fun step => do
    modify (·.push step)
    return true).run #[]
  return result.toList

/-- All steps as one batch: every move, and each chunk's import list after its last step. -/
def Step.batch (steps : List Step) : Operation :=
  let imports := steps.foldl (init := []) fun acc step =>
    step.imports.foldl (init := acc) fun acc (m, order) => (acc.filter (·.1 != m)) ++ [(m, order)]
  .batch (steps.flatMap fun step => step.moves.map (·.operation)) imports

end EsmSplit.Approaches.Operations.Resolved
