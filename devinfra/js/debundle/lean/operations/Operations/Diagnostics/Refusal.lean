module

public import Operations.Graph.Identity
public import Operations.Schedule.Report

public section

namespace EsmSplit.Approaches.Operations

/-- A binding that stays in original module `module` while modules split from
the graph read it, so `module` would have to export it to them: a back edge
into the leftover module (the README's "No back edges"). Units are ordinals
in the source file of the module that holds them. -/
structure BackEdge where
  module : String
  /-- The public name the leftover module would export. -/
  publicName : String
  /-- The binding's source spelling. -/
  binding : String
  /-- The leftover units of `module` that declare `binding`. -/
  declaring : List FileUnitOrdinal
  /-- Each module that reads `binding`, with its reading units. -/
  readers : List (String × List FileUnitOrdinal)

def BackEdge.toJson (edge : BackEdge) : Lean.Json :=
  Lean.Json.mkObj [
    ("module", .str edge.module), ("publicName", .str edge.publicName), ("binding", .str edge.binding),
    ("declaringUnits", Lean.toJson (edge.declaring.map FileUnitOrdinal.toNat)),
    ("readers", .arr (edge.readers.map fun (m, units) =>
      Lean.Json.mkObj [("module", .str m), ("units", Lean.toJson (units.map FileUnitOrdinal.toNat))]).toArray)]

/-- Where an owner of a unit left in its chunk stands when a check finds a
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
  deriving Repr, BEq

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

/-- An authored owner within a source chunk. -/
structure ChunkOwner where
  chunk : String
  owner : String
  deriving Repr, BEq, Hashable

/-- One resolved dependency behind a back edge, carried to the refusal JSON boundary. -/
structure DependencyRow where
  readerModule : String
  readerOwner : Option ChunkOwner := none
  readerUnits : List FileUnitOrdinal
  binding : String
  readable : Option String := none
  chunk : String
  module : String
  declaringUnit : FileUnitOrdinal
  standing : Standing
  deriving Repr, BEq

def DependencyRow.toJson (row : DependencyRow) : Lean.Json :=
  Lean.Json.mkObj <|
    [("readerModule", .str row.readerModule)] ++
    (row.readerOwner.map fun owner =>
      [("readerChunk", .str owner.chunk), ("readerOwner", .str owner.owner)]).getD [] ++
    [("readerUnits", Lean.toJson (row.readerUnits.map FileUnitOrdinal.toNat)), ("binding", .str row.binding)] ++
    (row.readable.map fun readable => [("readable", .str readable)]).getD [] ++
    [("chunk", .str row.chunk), ("module", .str row.module),
     ("declaringUnit", Lean.toJson row.declaringUnit.toNat), ("status", .str row.standing.status)] ++
    (match row.standing with
      | .unclaimed => []
      | .excluded owner | .refused owner _ | .owned owner => [("owner", .str owner)]) ++
    (match row.standing with
      | .refused _ reason => [("ownerRefusal", .str reason)]
      | _ => [])

/-- Stable machine-readable summary of a refusal's primary cause. -/
inductive PrimaryCause where
  | unclaimed
  | dependencyRefused
  | excludedDependency
  | ownedDependency
  | direct
  deriving Repr, BEq

def PrimaryCause.label : PrimaryCause → String
  | .unclaimed => "unclaimed"
  | .dependencyRefused => "dependency-refused"
  | .excludedDependency => "excluded-dependency"
  | .ownedDependency => "owned-dependency"
  | .direct => "direct"

/-- The refusing checker phase. Import-list failures already explain the request. -/
inductive RefusalKind where
  | importList
  | publicExports
  | other
  deriving BEq

/-- Why an operation was refused. `implicated` lists the positions (from 1) of
the batch moves that select a unit the refusal names; `none` when the
operation is not a batch or the refusal names no such unit. `backEdges`
explains an export mismatch that bindings left behind caused;
`missingDependencies`, when set, carries the caller's richer typed rows
(`Resolved.explain`). Neither affects whether the operation is refused. -/
structure Refusal where
  reason : String
  kind : RefusalKind := .other
  implicated : Option (List Nat) := none
  /-- A batch move (`implicated`) could not be planned: refused before any layout was
  checked, from the state before the batch and that move's predecessors. -/
  planned : Bool := false
  backEdges : List BackEdge := []
  missingDependencies : Option (List DependencyRow) := none
  /-- Additional evidence from a failed linked-schedule obligation. Diagnostics only. -/
  scheduleFailure : Option ScheduleFailure := none

/-- Stable, machine-readable summary of the refusal's primary cause. When
back-edge evidence exists, use the most upstream standing among dependencies;
otherwise report a direct checker refusal. Schedule evidence remains available
separately in `scheduleFailure`. -/
def Refusal.primaryCause (refusal : Refusal) : PrimaryCause :=
  let rows := refusal.missingDependencies.getD []
  if rows.any (fun row => match row.standing with | .unclaimed => true | _ => false) then .unclaimed
  else if rows.any (fun row => match row.standing with | .refused .. => true | _ => false) then .dependencyRefused
  else if rows.any (fun row => match row.standing with | .excluded .. => true | _ => false) then .excludedDependency
  else if rows.any (fun row => match row.standing with | .owned .. => true | _ => false) then .ownedDependency
  else .direct

def Refusal.ofReason (reason : String) : Refusal := { reason }

def Refusal.fields (r : Refusal) : List (String × Lean.Json) :=
  let dependencies := r.missingDependencies.map (·.map DependencyRow.toJson) |>.getD (r.backEdges.map (·.toJson))
  let blocker := if r.kind == .publicExports then [("blocker", Lean.Json.str "export-mismatch")]
    else if r.scheduleFailure.isSome then [("blocker", Lean.Json.str "schedule-proof")]
    else []
  ("reason", .str r.reason) :: blocker ++
    (r.implicated.map fun moves => [("implicated", Lean.toJson moves)]).getD [] ++
    [("primaryCause", .str r.primaryCause.label)] ++
    (if dependencies.isEmpty then [] else [("missingDependencies", .arr dependencies.toArray)]) ++
    (r.scheduleFailure.map fun detail => [("scheduleFailure", detail.toJson)]).getD []

/-- A refused operation and its number (from 1) in the log. -/
structure LogRefusal where
  operation : Nat
  refusal : Refusal

instance : ToString LogRefusal := ⟨fun r => s!"operation {r.operation}: {r.refusal.reason}"⟩

end EsmSplit.Approaches.Operations

end
