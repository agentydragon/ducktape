module

public import Lean.Data.Json
public import Selector.Diagnostics
public import Selector.Resolution
public import Selector.Source
public import EsmSplit.ESTreeUnits

@[expose] public section

/-!
# Selector outcome and placement export

Project settled selector decisions into the Rust resolver's public JSON shapes.
The in-memory records are also available to Operations callers, which should
consume `Output.placement` directly instead of round-tripping through JSON.
-/

open Lean (Json)

namespace Selector.Export

inductive EntityName where
  | export (name : String)
  | anonymousStatement (index : Nat)
  deriving Repr, BEq, Ord, Inhabited

inductive SelectorKind where
  | sourceMatches
  | anonymousStatement
  | throughMatch
  | binding
  | unparsedMember
  | annotations
  deriving Repr, BEq, Ord, Inhabited

def SelectorKind.label : SelectorKind → String
  | .sourceMatches => "source_matches"
  | .anonymousStatement => "anonymous_statement"
  | .throughMatch => "through_match"
  | .binding => "binding"
  | .unparsedMember => "unparsed_member"
  | .annotations => "annotations"

structure EntityReference where
  logicalModule : String
  entity : Option EntityName := none
  deriving Repr, BEq, Ord, Inhabited

structure ReferenceInfo where
  name : String
  target : EntityReference
  deriving Repr, BEq, Inhabited

structure Target where
  entity : EntityName
  /-- Selector-local binding name, present for `source_matches[].bindings[]`. -/
  targetBinding : Option String := none
  deriving Repr, BEq, Inhabited

/-- Metadata for one `Resolution.Entity`. `targets` is in the same order as
`Resolution.Entity.exports`; a grouped selector therefore has one target per
readable export, sharing the parsed-template preview and references. -/
structure EntityInfo where
  chunk : String
  /-- Authored spelling used by Rust's outcome diagnostics. -/
  logicalModule : String
  /-- Canonical path used for ownership and placement identity. -/
  placementModule : String
  selectorKind : SelectorKind
  /-- Zero-based index in the authored selector list named by `selectorKind`.
  For `source_matches[]`, this is the original index before candidates are
  filtered or settled. -/
  selectorIndex : Nat
  targets : Array Target
  selectorPreview : Option String
  references : Array ReferenceInfo := #[]
  deriving Repr, Inhabited

inductive ImportEntry where
  | module (path : String)
  | chunk (id : String)
  | qualified (id owner : String)
  deriving Repr, BEq, Inhabited

structure Owner where
  path : String
  imports : Option (Array ImportEntry) := none
  deriving Repr, Inhabited

structure Candidate where
  bodyIndex : Nat
  binding : Option String := none
  deriving Repr, BEq, Ord, Inhabited

structure NearMiss where
  bodyIndex : Nat
  bindings : Array String
  score : Nat
  reason : Json
  deriving Inhabited

structure Differentiator where
  candidateBodyIndex : Nat
  anchorBodyIndex : Nat
  anchor : Json
  deriving Inhabited

structure Declaration where
  bodyIndex : Nat
  kind : String
  deriving Repr, Inhabited

structure InvalidDiagnostic where
  message : String
  /-- Flattened `InvalidSelectorCause` fields, including the `cause` tag. -/
  cause : Json
  deriving Inhabited

/-- One witness is shared by every target of all groups claiming this unit.
The first claimant is also the stable group identifier in the wire format. -/
structure OwnershipConflict where
  first : EntityReference
  others : Array EntityReference
  unit : Selector.Source.SourceUnitOrdinal
  bodyIndex : Nat
  bindings : Array String
  deriving Inhabited

inductive OutcomeValue where
  | resolved (bodyIndex : Nat) (binding : Option String) (references : Array EntityReference)
  | noMatch (nearestUnclaimed : Array NearMiss)
  | unsatisfiable (witness : OwnershipConflict)
  | ambiguous (candidates : Array Candidate) (truncated : Bool)
      (differentiators : Array Differentiator)
  | conflict (references : Array EntityReference)
  | tooBroad (count : Nat) (limit : Nat)
  | duplicateClaim (binding : String) (declaration : Declaration) (claimedBy : EntityReference)
  | invalid (diagnostic : InvalidDiagnostic)
  deriving Inhabited

structure OutcomeRow where
  chunk : String
  logicalModule : String
  entity : EntityName
  selectorKind : SelectorKind
  selectorIndex : Nat
  targetBinding : Option String
  selectorPreview : Option String
  outcome : OutcomeValue
  deriving Inhabited

structure OutcomeIdentity where
  chunk : String
  placement : EntityReference
  selectorKind : SelectorKind
  selectorIndex : Nat
  targetBinding : Option String
  selectorPreview : Option String
  deriving Repr, Ord

structure OutcomeReport where
  outcomes : Array OutcomeRow
  deriving Inhabited

structure PlacementUnit where
  ordinal : Nat
  owner : Option String := none
  members : Array (String × String) := #[]
  deriving Repr, Inhabited

structure Placement where
  chunkId : String
  sourceSha256 : String
  importOrder : Array String
  moduleImports : Array (String × Array ImportEntry) := #[]
  chunkImports : Option (Array ImportEntry) := none
  units : Array PlacementUnit
  deriving Repr, Inhabited

structure Output where
  placement : Placement
  outcomes : OutcomeReport
  deriving Inhabited

def entityJson : EntityName → Json
  | .export name => Json.mkObj [("export", .str name)]
  | .anonymousStatement index => Json.mkObj [("anonymous_statement", Lean.toJson index)]

def entityReferenceJson (reference : EntityReference) : Json :=
  Json.mkObj <| [("logical_module", .str reference.logicalModule)] ++
    reference.entity.toList.map fun entity => ("entity", entityJson entity)

def placementIdentityJson (row : OutcomeRow) : Json :=
  Json.mkObj [
    ("logical_module", .str row.logicalModule),
    ("entity", entityJson row.entity),
    ("selector_kind", .str row.selectorKind.label)]

def candidateJson (candidate : Candidate) : Json :=
  Json.mkObj <| [("body_index", Lean.toJson candidate.bodyIndex)] ++
    candidate.binding.toList.map fun binding => ("binding", .str binding)

def nearMissJson (nearMiss : NearMiss) : Json := Json.mkObj [
  ("body_index", Lean.toJson nearMiss.bodyIndex),
  ("bindings", Lean.toJson nearMiss.bindings),
  ("score", Lean.toJson nearMiss.score),
  ("reason", nearMiss.reason)]

def differentiatorJson (differentiator : Differentiator) : Json := Json.mkObj [
  ("candidate_body_index", Lean.toJson differentiator.candidateBodyIndex),
  ("anchor_body_index", Lean.toJson differentiator.anchorBodyIndex),
  ("anchor", differentiator.anchor)]

def outcomeJson : OutcomeValue → Json
  | .resolved bodyIndex binding references =>
    let resolvedBy := if references.isEmpty then
      Json.mkObj [("by", .str "own_selector")]
    else Json.mkObj [
      ("by", .str "own_references"),
      ("references", .arr <| references.map entityReferenceJson)]
    Json.mkObj <| [("kind", .str "resolved"), ("body_index", Lean.toJson bodyIndex)] ++
      binding.toList.map (fun name => ("binding", .str name)) ++ [("resolved_by", resolvedBy)]
  | .noMatch nearestUnclaimed => Json.mkObj <| [("kind", .str "no_match")] ++
      if nearestUnclaimed.isEmpty then [] else
        [("nearest_unclaimed", .arr <| nearestUnclaimed.map nearMissJson)]
  | .unsatisfiable w => Json.mkObj [
      ("kind", .str "unsatisfiable"), ("group", entityReferenceJson w.first),
      ("witness", Json.mkObj [
        ("selectors", .arr ((#[w.first] ++ w.others).map entityReferenceJson)),
        ("source_units", .arr #[Json.mkObj [
          ("source_unit", Lean.toJson w.unit.toNat), ("body_index", Lean.toJson w.bodyIndex),
          ("bindings", Lean.toJson w.bindings)]])])]
  | .ambiguous candidates truncated differentiators => Json.mkObj <| [
      ("kind", .str "ambiguous"),
      ("candidates", .arr <| candidates.map candidateJson),
      ("truncated", Lean.toJson truncated)] ++
      if differentiators.isEmpty then [] else
        [("differentiators", .arr <| differentiators.map differentiatorJson)]
  | .conflict references => Json.mkObj [
      ("kind", .str "conflict"),
      ("with", .arr <| references.map entityReferenceJson)]
  | .tooBroad count limit => Json.mkObj [
      ("kind", .str "too_broad"), ("count", Lean.toJson count), ("limit", Lean.toJson limit)]
  | .duplicateClaim binding declaration claimedBy => Json.mkObj [
      ("kind", .str "duplicate_claim"),
      ("binding", .str binding),
      ("declaration", Json.mkObj [
        ("body_index", Lean.toJson declaration.bodyIndex),
        ("kind", .str declaration.kind)]),
      ("claimed_by", entityReferenceJson claimedBy)]
  | .invalid diagnostic =>
    let causeFields := match diagnostic.cause.getObj? with
      | .ok fields => fields.toList
      | .error _ => []
    Json.mkObj [
      ("kind", .str "invalid"),
      ("error", Json.mkObj <| [("message", .str diagnostic.message)] ++ causeFields)]

def outcomeSeverity : OutcomeValue → String
  | .resolved .. => "ok"
  | .noMatch .. | .unsatisfiable .. | .ambiguous .. | .conflict .. |
    .tooBroad .. | .duplicateClaim .. | .invalid .. => "error"

def outcomeRowJson (row : OutcomeRow) (includeSelectorIndex := false) : Json := Json.mkObj <|
  [
    ("chunk", .str row.chunk),
    ("placement", placementIdentityJson row)] ++
  (if includeSelectorIndex then [("selector_index", Lean.toJson row.selectorIndex)] else []) ++
  row.targetBinding.toList.map (fun value => ("target_binding", .str value)) ++
  row.selectorPreview.toList.map (fun value => ("selector_preview", .str value)) ++
  [("outcome", outcomeJson row.outcome), ("severity", .str (outcomeSeverity row.outcome))]

def outcomeKind : OutcomeValue → String
  | .resolved .. => "resolved"
  | .noMatch .. => "no_match"
  | .unsatisfiable .. => "unsatisfiable"
  | .ambiguous .. => "ambiguous"
  | .conflict .. => "conflict"
  | .tooBroad .. => "too_broad"
  | .duplicateClaim .. => "duplicate_claim"
  | .invalid .. => "invalid"

def outcomeIdentity (row : OutcomeRow) :
    OutcomeIdentity :=
  { chunk := row.chunk
    placement := { logicalModule := row.logicalModule, entity := some row.entity }
    selectorKind := row.selectorKind
    selectorIndex := row.selectorIndex
    targetBinding := row.targetBinding
    selectorPreview := row.selectorPreview }

def orderedOutcomes (report : OutcomeReport) : Array OutcomeRow :=
  report.outcomes.toList.mergeSort (fun left right =>
    compare (outcomeIdentity left) (outcomeIdentity right) == .lt) |>.toArray

/-- The sorted JSON array written by Rust `resolve-placement --outcomes-out`.
Optional selector identity fields are omitted, and each row includes severity. -/
def OutcomeReport.toRowsJson (report : OutcomeReport) : Json :=
  .arr ((orderedOutcomes report).map fun row => outcomeRowJson row)

def OutcomeReport.toJson (report : OutcomeReport) : Json := Id.run do
  let ordered := orderedOutcomes report
  let mut counts : Std.HashMap String Nat := {}
  for row in ordered do counts := counts.insert (outcomeKind row.outcome) (counts.getD (outcomeKind row.outcome) 0 + 1)
  let countRows := counts.toList.mergeSort (fun left right => left.1 < right.1)
  return Json.mkObj [
    ("counts", Json.mkObj <| countRows.map fun (kind, count) => (kind, Lean.toJson count)),
    ("outcomes", .arr <| ordered.map outcomeRowJson)]

/-- Error outcomes with their original authored selector indices. This is the
diagnostic payload attached to a rejected `--spec-config` operation run; the
Rust-compatible outcome export remains unchanged. -/
def OutcomeReport.failureDiagnosticsJson? (report : OutcomeReport) : Option Json := Id.run do
  let failures := (orderedOutcomes report).filter fun row => outcomeSeverity row.outcome == "error"
  if failures.isEmpty then return none
  let mut counts : Std.HashMap String Nat := {}
  for row in failures do
    let kind := outcomeKind row.outcome
    counts := counts.insert kind (counts.getD kind 0 + 1)
  let countRows := counts.toList.mergeSort (fun left right => left.1 < right.1)
  return some <| Json.mkObj [
    ("counts", Json.mkObj <| countRows.map fun (kind, count) => (kind, Lean.toJson count)),
    ("outcomes", .arr <| failures.map fun row => outcomeRowJson row true)]

def importEntryJson : ImportEntry → Json
  | .module path => Json.mkObj [("module", .str path)]
  | .chunk id => Json.mkObj [("chunk", .str id)]
  | .qualified id owner => Json.mkObj [("chunk", .str id), ("module", .str owner)]

def optionalStringJson : Option String → Json
  | none => .null
  | some value => .str value

def placementUnitJson (unit : PlacementUnit) : Json :=
  Json.mkObj <| [
    ("ordinal", Lean.toJson unit.ordinal),
    ("owner", optionalStringJson unit.owner)] ++
    if unit.members.isEmpty then [] else
      [("members", Json.mkObj <| unit.members.toList.mergeSort (fun a b => a.1 < b.1) |>.map fun (binding, name) =>
        (binding, .str name))]

def Placement.toJson (placement : Placement) : Json :=
  Json.mkObj <| [
    ("chunk_id", .str placement.chunkId),
    ("source_sha256", .str placement.sourceSha256),
    ("import_order", Lean.toJson placement.importOrder),
    ("units", .arr <| placement.units.map placementUnitJson)] ++
    (if placement.moduleImports.isEmpty then [] else
      [("module_imports", Json.mkObj <|
        (placement.moduleImports.toList.mergeSort (fun a b => a.1 < b.1)).map fun (owner, imports) =>
          (owner, .arr <| imports.map importEntryJson))]) ++
    (placement.chunkImports.map fun imports => ("chunk_imports", .arr (imports.map importEntryJson))).toList

def Output.toJson (output : Output) : Json := Json.mkObj [
  ("placement", output.placement.toJson),
  ("outcomes", output.outcomes.toJson)]

def statementIndex (source : Source.Index) (unit : Selector.Source.SourceUnitOrdinal) : Except String Nat := do
  match source.units[Selector.Source.SourceUnitOrdinal.toNat unit]? with
  | some sourceUnit => pure (Selector.Source.StatementIndex.toNat sourceUnit.statement)
  | none => throw s!"selector place references missing source-unit ordinal {Selector.Source.SourceUnitOrdinal.toNat unit}"

def targetOutcomeName : EntityName → Option String
  | .export name => some name
  | .anonymousStatement _ => none

def targetBinding (target : Target) (place : Resolution.Place) : Option String :=
  if (targetOutcomeName target.entity).isSome then place.binding else none

def referenceTargets (info : EntityInfo) (names : Array String) : Array EntityReference := Id.run do
  let mut result := #[]
  for name in names do
    for reference in info.references do
      if reference.name == name && !result.contains reference.target then
        result := result.push reference.target
  return result

def placeCandidate (source : Source.Index) (target : Target) (place : Resolution.Place) :
    Except String Candidate := do
  return {
    bodyIndex := ← statementIndex source place.unit
    binding := targetBinding target place
  }

def rejectedValue (info : EntityInfo) (reason : Resolution.Rejection) : OutcomeValue :=
  match reason with
  | .noMatch => .noMatch #[]
  | .tooBroad count => .tooBroad count 100
  | .conflict names => .conflict (referenceTargets info names)
  | .invalid message => .invalid {
      message,
      cause := Json.mkObj [("cause", .str "unsupported"), ("reason", .str message)] }

def decisionValue (program : ESTree.Program) (source : Source.Index)
    (info : EntityInfo) (target : Target)
    (decision : Resolution.Decision) :
    Except String OutcomeValue := do
  match decision with
  | .resolved place byReferences =>
    let references := if byReferences then info.references.map (·.target) else #[]
    return .resolved (← statementIndex source place.unit) (targetBinding target place) references
  | .ambiguous places =>
    let mut candidates := #[]
    for place in places do
      let candidate ← placeCandidate source target place
      if !candidates.contains candidate then candidates := candidates.push candidate
    let orderedCandidates := candidates.toList.mergeSort (fun left right => compare left right == .lt)
    let truncated := orderedCandidates.length > 5
    let differentiators ← if truncated then pure #[] else do
      let hints ← Selector.Diagnostics.differentiators program
        ((orderedCandidates.toArray).map (·.bodyIndex))
      pure <| hints.map fun hint => {
        candidateBodyIndex := hint.candidateBodyIndex
        anchorBodyIndex := hint.anchorBodyIndex
        anchor := hint.anchor
      }
    return .ambiguous (orderedCandidates.take 5 |>.toArray) truncated differentiators
  | .rejected reason => return rejectedValue info reason

def collisionReference (info : EntityInfo) : Except String EntityReference := do
  match info.targets[0]? with
  | some target => pure { logicalModule := info.logicalModule, entity := some target.entity }
  | none => throw "a colliding selector entity has no exported targets"

/-- Gather representatives in entity order, without rescanning the table for each row. -/
def collisionWitnesses (source : Source.Index) (table : Resolution.DecisionTable)
    (infos : Array EntityInfo) : Except String (Std.HashMap Nat OwnershipConflict) := do
  let mut groups : Std.HashMap Nat (Array Nat) := {}
  for i in [:infos.size] do
    if let some conflict := table.conflicts[i]? then
      groups := groups.alter conflict.first fun ids => some ((ids.getD #[]).push i)
  let mut witnesses : Std.HashMap Nat OwnershipConflict := {}
  for (first, ids) in groups do
    let some place := Resolution.firstResolved table.choices first
      | throw "missing first place of a colliding group"
    let bindings := ids.filterMap fun i => (Resolution.firstResolved table.choices i).bind (·.binding)
    witnesses := witnesses.insert first {
      first := ← collisionReference infos[first]!
      others := ← (ids.extract 1 ids.size).mapM fun i => collisionReference infos[i]!
      unit := place.unit
      bodyIndex := ← statementIndex source place.unit
      bindings := (Resolution.unique bindings).qsort (· < ·)
    }
  return witnesses

def outcomeRows (program : ESTree.Program) (source : Source.Index)
    (table : Resolution.DecisionTable) (infos : Array EntityInfo) :
    Except String (Array OutcomeRow) := do
  let ⟨entities, decisions, collisions⟩ := table
  unless entities.size == infos.size do
    throw "selector export entity and metadata counts differ"
  let witnesses ← collisionWitnesses source table infos
  let mut rows := #[]
  for (entity, entityIndex) in entities.zipIdx do
    let info := infos[entityIndex]!
    let entityDecisions := decisions[entityIndex]!
    unless info.targets.size == entity.exports.size && info.targets.size == entityDecisions.size do
      throw s!"selector export metadata cardinality differs for entity {entityIndex}"
    let collision := collisions[entityIndex]?.map fun conflict => witnesses[conflict.first]!
    for (decision, position) in entityDecisions.zipIdx do
      let target := info.targets[position]!
      let outcome ← match collision with
        | some witness => pure (.unsatisfiable witness)
        | none => decisionValue program source info target decision
      rows := rows.push {
        chunk := info.chunk
        logicalModule := info.logicalModule
        entity := target.entity
        selectorKind := info.selectorKind
        selectorIndex := info.selectorIndex
        targetBinding := target.targetBinding
        selectorPreview := info.selectorPreview
        outcome
      }
  return rows

def outcomeReport (program : ESTree.Program) (source : Source.Index)
    (table : Resolution.DecisionTable) (infos : Array EntityInfo) : Except String OutcomeReport := do
  return { outcomes := ← outcomeRows program source table infos }

def buildOutcomeReport (program : ESTree.Program) (source : Source.Index)
    (entities : Array Resolution.Entity)
    (infos : Array EntityInfo) (results : Array Resolution.Result) :
    Except String OutcomeReport := do
  outcomeReport program source (← Resolution.decide entities results) infos

/-- Use the authored selector index, not the position after resolver filtering. -/
def EntityInfo.describeTarget (info : EntityInfo) (position : Nat) : String := Id.run do
  let location := s!"chunk {repr info.chunk}, module {repr info.logicalModule}, {info.selectorKind.label}[{info.selectorIndex}]"
  let some target := info.targets[position]? | return location
  let binding := target.targetBinding.map (fun name => s!", binding {repr name}")
  let exported := (targetOutcomeName target.entity).map (fun name => s!", export {repr name}")
  return location ++ binding.getD "" ++ exported.getD ""

/-- Expand ordered through spans after point claims, before assigning residual
slots or determining which owners need files. All split declarators of a
statement share its metadata classification. -/
def claimPrefix (source : Source.Index) (info : EntityInfo) (start endpoint : Nat)
    (preserveClaims : Bool) (units : Array PlacementUnit) : Except String (Array PlacementUnit) := do
  let where_ := s!"{info.logicalModule}: through_match"
  let mut units := units
  for ordinal in [start: endpoint + 1] do
    let some row := units[ordinal]? | throw s!"{where_}: source unit {ordinal} is missing"
    let statement ← statementIndex source ⟨ordinal⟩
    let some node := source.byStatement[statement]?.bind (·[0]?) |
      throw s!"{where_}: source unit {ordinal} has no statement"
    if ESTreeUnits.isMetadata node then
      let kind := if node.item matches .import_ _ then "static import" else "named export list"
      if ordinal == endpoint then
        throw s!"{where_}: {kind} at unit {ordinal} cannot end a startup prefix"
      if row.owner.isSome then
        throw s!"{where_}: {kind} at unit {ordinal} must stay in the source module"
      continue
    match row.owner with
    | none => units := units.set! ordinal { row with owner := some info.placementModule }
    | some owner =>
      unless preserveClaims || owner == info.placementModule do
        throw s!"{where_}: startup prefix conflicts at unit {ordinal}, already claimed by {owner}"
  return units

def placementFrom (chunkId sourceSha256 : String) (importOrder : Array String)
    (owners : Array Owner) (source : Source.Index) (table : Resolution.DecisionTable)
    (infos : Array EntityInfo)
    (chunkImports : Option (Array ImportEntry) := none)
    (catchall : Option (String × Array Nat) := none) : Except String Placement := do
  let ⟨entities, decisions, collisions⟩ := table
  unless entities.size == infos.size do
    throw "selector placement entity and metadata counts differ"
  let mut units := source.units.mapIdx fun ordinal _ => ({ ordinal } : PlacementUnit)
  let mut prefixes : Array (EntityInfo × Nat) := #[]
  for (entity, entityIndex) in entities.zipIdx do
    let info := infos[entityIndex]!
    unless info.targets.size == entity.exports.size && info.targets.size == decisions[entityIndex]!.size do
      throw s!"selector placement metadata cardinality differs for entity {entityIndex}"
    if info.selectorKind == .throughMatch && info.targets.size != 1 then
      throw s!"{info.logicalModule}: through_match requires one endpoint"
    if let some conflict := collisions[entityIndex]? then
      let peer := infos[conflict.peer]!.describeTarget 0
      throw s!"{info.describeTarget 0} shares a resolved source unit with {peer}; cannot export canonical placement"
    for (decision, position) in decisions[entityIndex]!.zipIdx do
      match decision with
      | .resolved place _ =>
        let target := info.targets[position]!
        if info.selectorKind == .throughMatch then
          prefixes := prefixes.push (info, place.unit.toNat)
        let mut unit ← match units[Selector.Source.SourceUnitOrdinal.toNat place.unit]? with
          | some unit => pure unit
          | none => throw s!"selector place references missing source-unit ordinal {Selector.Source.SourceUnitOrdinal.toNat place.unit}"
        match unit.owner with
        | none => unit := { unit with owner := some info.placementModule }
        | some previous =>
          unless previous == info.placementModule do
            throw s!"source-unit ordinal {Selector.Source.SourceUnitOrdinal.toNat place.unit} has claims from {previous} and {info.placementModule}"
        if let some readable := targetOutcomeName target.entity then
          let some binding := place.binding
            | throw s!"member {info.placementModule}::{readable} resolved without a binding"
          if unit.members.any (·.1 == binding) then
            throw s!"duplicate resolved member binding {binding} on source-unit ordinal {Selector.Source.SourceUnitOrdinal.toNat place.unit}"
          unit := { unit with members := unit.members.push (binding, readable) }
        units := units.set! (Selector.Source.SourceUnitOrdinal.toNat place.unit) unit
      | .ambiguous _ =>
        throw s!"{info.describeTarget position} is ambiguous; cannot export canonical placement"
      | .rejected reason =>
        throw s!"{info.describeTarget position} was rejected ({repr reason}); cannot export canonical placement"
  let orderedPrefixes := prefixes.toList.mergeSort (fun left right => left.2 ≤ right.2)
  let mut previousEndpoint := 0
  for ((info, endpoint), index) in orderedPrefixes.zipIdx do
    let start := if index == 0 then 0 else previousEndpoint + 1
    if endpoint < start then
      throw s!"{info.logicalModule}: through_match endpoint {endpoint} does not follow the previous endpoint {previousEndpoint}"
    units ← claimPrefix source info start endpoint (index > 0) units
    previousEndpoint := endpoint
  -- Assign only unclaimed executable slots. A target may already own explicit
  -- claims, including readable names, and still receives just one move.
  if let some (owner, slots) := catchall then
    for i in slots do
      let some unit := units[i]? | throw s!"{chunkId}: missing catchall source unit {i}"
      if unit.owner.isNone then units := units.set! i { unit with owner := some owner }
  let retainedOwners := units.foldl (fun names unit => match unit.owner with
    | some owner => if names.contains owner then names else names.push owner
    | none => names) (#[] : Array String)
  for owner in retainedOwners do
    unless importOrder.contains owner do
      throw s!"resolved owner {owner} is absent from the authored import order"
  let retainedOrder := importOrder.filter retainedOwners.contains
  let mut moduleImports := #[]
  for owner in owners do
    if let some imports := owner.imports then
      if retainedOrder.contains owner.path then
        moduleImports := moduleImports.push (owner.path, imports)
      else if !imports.isEmpty then
        throw s!"{chunkId}::{owner.path}: cannot apply imports to a module with no claimed units"
  return { chunkId, sourceSha256, importOrder := retainedOrder, moduleImports, chunkImports, units }

def buildPlacement (chunkId sourceSha256 : String) (importOrder : Array String)
    (owners : Array Owner) (source : Source.Index) (entities : Array Resolution.Entity)
    (infos : Array EntityInfo) (results : Array Resolution.Result)
    (chunkImports : Option (Array ImportEntry) := none)
    (catchall : Option (String × Array Nat) := none) : Except String Placement := do
  placementFrom chunkId sourceSha256 importOrder owners source (← Resolution.decide entities results)
    infos chunkImports catchall

/-- Project settled decisions into Rust-compatible source-match outcomes and
canonical placement. `source.units` maps every split ordinal back to its
original ESTree top-level statement index. -/
def buildOutput (program : ESTree.Program) (chunkId sourceSha256 : String)
    (importOrder : Array String) (owners : Array Owner)
    (source : Source.Index) (entities : Array Resolution.Entity) (infos : Array EntityInfo)
    (results : Array Resolution.Result) : Except String Output := do
  let table ← Resolution.decide entities results
  let outcomes ← outcomeReport program source table infos
  let placement ← placementFrom chunkId sourceSha256 importOrder owners source table infos
  return { placement, outcomes }

end Selector.Export

end
