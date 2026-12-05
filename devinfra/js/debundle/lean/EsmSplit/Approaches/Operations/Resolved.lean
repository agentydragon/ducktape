import EsmSplit.Approaches.Operations.Graph
import EsmSplit.Bundle
import EsmSplit.ResolverExport

/-!
# Moves from resolved selector ownership

Converts selector-resolver exports (`docs/selector_resolution.md`, "Exporting
resolved ownership") into graph moves: one batched move per owner, in the
export's `import_order`. Nothing here is trusted. Every move is checked exactly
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

def Move.toJson (move : Move) : Json :=
  let op := move.operation
  Json.mkObj [
    ("chunk", .str move.chunk), ("owner", .str move.owner), ("source", .str op.source),
    ("target", .str op.target), ("units", Lean.toJson op.units), ("importOrder", Lean.toJson op.importOrder),
    ("members", Json.mkObj (move.members.map fun (unit, names) =>
      (toString unit, Json.mkObj (names.map fun (source, readable) => (source, .str readable)))))]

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

/-- Convert each `(chunk ID, graph module path, export)` in order and pass
each move to `accept`, which says whether it was applied. `excluded` lists
`(chunk ID, owner)` pairs whose units stay in their chunk. A move that `accept`
does not apply leaves its owner's units in the chunk too, so the rest of the
chunk converts exactly as with that owner in `excluded`. Targets are
`<chunk directory>/<chunk ID>/<owner>.mjs` either way. -/
def convert {σ : Type} (input : GraphInput) (chunks : List (String × String × Json))
    (excluded : List (String × String)) (accept : Move → StateT σ (Except String) Bool) :
    StateT σ (Except String) Unit := do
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
    let spec ← (parseResolvedSpec placement chunk file module.nodes.size).mapError fun why => s!"chunk {chunk}: {why}"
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
    let mut placed : Std.HashMap Nat String := {}
    let mut targets : Array String := #[]
    for owner in (← placement.getObjValAs? (List String) "import_order") do
      if excluded.contains (chunk, owner) then continue
      let selected := ((spec.modules.lookup (owner ++ ".mjs")).getD []).filterMap fun
        | .stmt i => some i
        | .name _ => none
      let target := directory file ++ chunk ++ "/" ++ owner ++ ".mjs"
      -- A worker imports the original providers whose bindings its units use
      -- (`GraphPart.move`), then the modules that now hold the other units it
      -- mentions, in the order they were created; the chunk itself last.
      let free := selected.flatMap fun i => (rows[i]?.map (·.free)).getD []
      let providers := (original.imports.map (·.source)).eraseDups.filter fun provider =>
        original.imports.any fun req => req.source == provider && req.names.any (free.contains ·.2)
      let mentioned := selected.flatMap fun i => summaries[i]!.eager ++ summaries[i]!.lazy
      let homes := mentioned.filterMap fun name => (declared.getD name []).head?.bind fun unit =>
        if selected.contains unit then none else some (placed.getD unit file)
      let importOrder := providers ++ targets.toList.filter homes.contains ++ (if homes.contains file then [file] else [])
      let applied ← accept {
        chunk, owner
        operation := { source := file, target, units := selected, importOrder }
        members := selected.filterMap fun i => let names := members[i]!; if names.isEmpty then none else some (i, names) }
      if applied then
        for i in selected do placed := placed.insert i target
        targets := targets.push target

/-- Where the owner of a unit left in its chunk stands when a check finds a
back edge to it. -/
inductive Standing where
  /-- No owner claims the unit: a spec gap. -/
  | unclaimed
  /-- Left in the chunk by `--exclude`. -/
  | excluded (owner : String)
  /-- The owner's own move was refused earlier, so this refusal cascades from it. -/
  | refused (owner reason : String)
  /-- The owner comes later in `import_order` and has not moved yet: an order problem. -/
  | later (owner : String)
  /-- The owner's move is in the checked layout. -/
  | owned (owner : String)

def Standing.status : Standing → String
  | .unclaimed => "unclaimed"
  | .excluded _ => "excluded"
  | .refused .. => "refused"
  | .later _ => "later"
  | .owned _ => "owned"

def Standing.describe : Standing → String
  | .unclaimed => "unclaimed"
  | .excluded owner => s!"owned by {owner}, excluded"
  | .refused owner reason =>
    let reason := if reason.length ≤ 160 then reason else (reason.take 160).toString ++ "…"
    s!"owned by {owner}, whose move was refused: {reason}"
  | .later owner => s!"claimed by {owner}, later in import order"
  | .owned owner => s!"owned by {owner}"

/-- What the operation log has done with each owner so far. `applied` and
`refused` hold `(chunk ID, owner)` pairs; `refused` also the refusal reason. -/
structure Progress where
  excluded : List (String × String) := []
  applied : List (String × String) := []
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
            | none => if progress.applied.contains (chunk, owner) then .owned owner else .later owner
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
        | .excluded o | .refused o _ | .later o | .owned o => some o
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

/-- Every converted move, each as if all earlier ones were applied. -/
def moves (input : GraphInput) (chunks : List (String × String × Json))
    (excluded : List (String × String)) : Except String (List Move) := do
  let ((), result) ← (convert input chunks excluded fun move => do
    modify (·.push move)
    return true).run #[]
  return result.toList

end EsmSplit.Approaches.Operations.Resolved
