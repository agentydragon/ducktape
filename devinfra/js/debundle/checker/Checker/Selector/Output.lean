module

import EsmSplit.CoreJS.Modules.LinkedInput
public import Checker.Selector.Candidates
public import Checker.Selector.Placement
public import Lean.Data.Json
public import Selector.Export
public import Selector.Resolution

public section


open Lean (Json)

/-! Convert settled Lean selector candidates into the typed placement model. -/

namespace Debundle.Checker.SelectorOutput

open Debundle.Checker.SelectorCandidates
open Debundle.Checker.AuthoredSpec

structure SelectorRefusal where
  reason : String
  selectorFailure : Option Json := none
  findings : Array Selector.Export.PlacementFinding := #[]
  deriving Inhabited

instance : ToString SelectorRefusal := ⟨SelectorRefusal.reason⟩

private def selectorKind : SelectorCandidates.SelectorKind → Selector.Export.SelectorKind
  | .memberBinding => .binding
  | .sourceMatch => .sourceMatches
  | .claimStatement => .anonymousStatement

private def sourceMatchPreview (source : String) : String := Id.run do
  let mut words : Array String := #[]
  let mut current := ""
  for char in source.toList do
    if char.isWhitespace then
      if !current.isEmpty then
        words := words.push current
        current := ""
    else
      current := current.push char
  if !current.isEmpty then words := words.push current
  let collapsed := String.intercalate " " words.toList
  let chars := collapsed.toList
  if chars.length <= 180 then return collapsed
  return String.ofList (chars.take 180) ++ "..."

private def bindingKindPreview : Option BindingKind → String
  | none => "None"
  | some .import_specifier => "Some(ImportSpecifier)"
  | some .variable_declarator => "Some(VariableDeclarator)"
  | some .function_declaration => "Some(FunctionDeclaration)"
  | some .class_declaration => "Some(ClassDeclaration)"

private def pinPreview (pin : PinnedMember) : String :=
  "BindingSelector { name: " ++ reprStr pin.binding ++ ", kind: " ++
    bindingKindPreview pin.requestedKind ++ " }"

private def referenceEntity (chunk : ChunkCandidates) (sourceIndex position : Nat) :
    Except String Selector.Export.EntityReference := do
  let candidate ← match chunk.entities[sourceIndex]? with
    | some candidate => pure candidate
    | none => throw s!"projected selector reference points to missing entity {sourceIndex}"
  let target ← match candidate.identity.targets[position]? with
    | some target => pure target
    | none => throw s!"projected selector reference points to missing target {position} of entity {sourceIndex}"
  return {
    logicalModule := candidate.identity.modulePath
    entity := some (.export target.exportName)
  }

private def fixedReferenceEntity (chunk : ChunkCandidates) (module name binding : String) :
    Except String Selector.Export.EntityReference := do
  let named := chunk.pins.filter (·.exportName == name)
  let canonicalModule ← canonicalModulePath module
  let pin := match named.find? (·.canonicalModulePath == canonicalModule) with
    | some pin => some pin
    | none => if named.size == 1 then named[0]? else none
  let pin ← match pin with
    | some pin => pure pin
    | none => throw s!"fixed selector reference `{name}` has no unique pinned owner"
  unless pin.binding == binding do
    throw s!"fixed selector reference `{name}` resolved to an unexpected binding"
  return {
    logicalModule := pin.modulePath
    entity := some (.export pin.exportName)
  }

private def referenceInfo (chunk : ChunkCandidates) (candidate : Candidate)
    (reference : Selector.Resolution.Reference) : Except String (Option Selector.Export.ReferenceInfo) := do
  let target ← match reference.referent with
    | .projected entity position => some <$> referenceEntity chunk entity position
    | .fixed binding => some <$> fixedReferenceEntity chunk candidate.identity.modulePath reference.name binding
    | .unprojected => pure none
  return target.map fun target => { name := reference.name, target }

private def sourceEntityInfo (chunk : ChunkCandidates) (candidate : Candidate) :
    Except String Selector.Export.EntityInfo := do
  let references ← candidate.entity.references.filterMapM (referenceInfo chunk candidate)
  let targets := candidate.identity.targets.map fun target => {
    entity := if candidate.identity.kind == .claimStatement then
      .anonymousStatement (candidate.identity.anonymousStatementIndex.getD 0)
    else .export target.exportName
    targetBinding := target.binding
  }
  return {
    chunk := chunk.chunk
    logicalModule := candidate.identity.modulePath
    placementModule := candidate.identity.canonicalModulePath
    selectorKind := selectorKind candidate.identity.kind
    selectorIndex := candidate.identity.selectorIndex
    targets
    selectorPreview := some (sourceMatchPreview candidate.identity.selectorPreview)
    references
  }

private def pinEntity (chunk : ChunkCandidates) (pin : PinnedMember) :
    Except String (Selector.Resolution.Entity × Selector.Export.EntityInfo) := do
  let place ← match pin.place with
    | some place => pure place
    | none =>
      let hint := match pin.requestedKind with
        | some .import_specifier => "If this is an imported local, select the declaration that uses it instead."
        | _ => "Check selector.binding.name and kind. If the name changes between builds, use source_matches."
      throw s!"{chunk.chunk}::{pin.modulePath}: members[{pin.memberIndex}] found no match for exact binding `{pin.binding}`. {hint}"
  return (
    { exports := #[pin.exportName], rows := #[{ places := #[place] }], distinct := false },
    {
      chunk := chunk.chunk
      logicalModule := pin.modulePath
      placementModule := pin.canonicalModulePath
      selectorKind := .binding
      selectorIndex := pin.memberIndex
      targets := #[{ entity := .export pin.exportName }]
      selectorPreview := some (pinPreview pin)
    })

private def exportImport : DeclaredImport → Selector.Export.ImportEntry
  | .module path => .module path
  | .chunk id => .chunk id
  | .qualified id path => .qualified id path

private def owner (module : ModuleMetadata) : Selector.Export.Owner := {
  path := module.canonicalPath
  imports := module.imports.map (·.map exportImport)
}

private structure BindingClaim where
  /-- Rust seeds import pins, then visits direct pins before projected selectors. -/
  priority : Nat
  modulePath : String
  selectorIndex : Nat
  targetIndex : Nat
  exportName : String
  binding : String
  selectorKind : Selector.Export.SelectorKind
  entity : Selector.Export.EntityName
  targetBinding : Option String
  selectorPreview : Option String
  deriving Inhabited

abbrev Prepared := { p : PreparedChunk // ∃ input, prepareChunk input = .ok p }

def prepare (input : ChunkProgram) : Except String Prepared := do
  match h : prepareChunk input with
  | .error why => throw why
  | .ok p => return ⟨p, input, h⟩

def Generated (chunk : ChunkCandidates) : Prop :=
  ∃ p : Prepared, ∃ extra, p.val.classify extra = .ok chunk

private structure SettledChunk where
  candidates : ChunkCandidates
  generated : Generated candidates
  sourceSha256 : String
  sourceEntities : Array Selector.Resolution.Entity
  sourceResults : Array Selector.Resolution.Result
  resolved : settleWithEntities candidates = .ok (sourceEntities, sourceResults)
  infos : Array Selector.Export.EntityInfo
  table : Selector.Resolution.DecisionTable
  sourceChoices : { ds : List (Array Selector.Resolution.Decision) //
    ds = sourceEntities.toList.zipWith Selector.Resolution.decisions sourceResults.toList }

private def claimBefore (left right : BindingClaim) : Bool := Id.run do
  if left.priority != right.priority then return left.priority < right.priority
  if left.modulePath != right.modulePath then return left.modulePath < right.modulePath
  if left.selectorIndex != right.selectorIndex then return left.selectorIndex < right.selectorIndex
  if left.targetIndex != right.targetIndex then return left.targetIndex < right.targetIndex
  return left.exportName < right.exportName

private def resolvedBinding (decision : Selector.Resolution.Decision) : Option String :=
  match decision with
  | .resolved place _ => place.binding
  | .ambiguous _ | .rejected _ => none

private def bindingClaims (settled : SettledChunk) : Array BindingClaim := Id.run do
  let chunk := settled.candidates
  let mut claims := #[]
  for (candidate, entityIndex) in chunk.entities.zipIdx do
    -- A conflicting distinct group has no successful claim to register.
    if settled.table.conflicts.contains entityIndex then continue
    let decisions := settled.table.choices[entityIndex]!
    for (target, targetIndex) in candidate.identity.targets.zipIdx do
      if let some binding := decisions[targetIndex]?.bind resolvedBinding then
        claims := claims.push {
          priority := 2
          modulePath := candidate.identity.modulePath
          selectorIndex := candidate.identity.selectorIndex
          targetIndex
          exportName := target.exportName
          binding
          selectorKind := selectorKind candidate.identity.kind
          entity := .export target.exportName
          targetBinding := target.binding
          selectorPreview := some (sourceMatchPreview candidate.identity.selectorPreview)
        }
  for (pin, pinIndex) in chunk.pins.zipIdx do
    let decision := settled.table.choices[settled.sourceEntities.size + pinIndex]![0]!
    if let some binding := resolvedBinding decision then
      claims := claims.push {
        priority := if pin.requestedKind == some .import_specifier then 0 else 1
        modulePath := pin.modulePath
        selectorIndex := pin.memberIndex
        targetIndex := 0
        exportName := pin.exportName
        binding
        selectorKind := .binding
        entity := .export pin.exportName
        targetBinding := none
        selectorPreview := some (pinPreview pin)
      }
  return claims.toList.mergeSort claimBefore |>.toArray

private def declarationKind : ESTree.Declaration → String
  | .variable declaration => declaration.kind.toString
  | .function_ _ => "function"
  | .class_ _ => "class"

private def declarationForBinding (program : ESTree.Program) (source : Selector.Source.Index)
    (binding : String) : Except String Selector.Export.Declaration := do
  if let some ordinals := source.declarations.get? binding then
    let ordinal ← match ordinals[0]? with
      | some ordinal => pure ordinal
      | none => throw s!"source declaration index for `{binding}` is empty"
    let sourceUnit ← match source.units[Selector.Source.SourceUnitOrdinal.toNat ordinal]? with
      | some sourceUnit => pure sourceUnit
      | none => throw s!"source declaration index for `{binding}` refers to missing unit {Selector.Source.SourceUnitOrdinal.toNat ordinal}"
    let statement := Selector.Source.StatementIndex.toNat sourceUnit.statement
    let item ← match program.body[statement]? with
      | some item => pure item
      | none => throw s!"source declaration index for `{binding}` refers to missing body item {statement}"
    let kind ← match item.item with
      | .statement (.declaration declaration) => pure (declarationKind declaration)
      | .exportNamed { declaration := some declaration, .. } => pure (declarationKind declaration)
      | .exportDefault (.function_ _) => pure "function"
      | .exportDefault (.class_ _) => pure "class"
      -- A module-level `var` can be nested in a block, loop, or try statement.
      | .statement _ => pure "var"
      | _ => throw s!"body[{statement}] does not declare `{binding}`"
    return { bodyIndex := statement, kind }
  for (item, statement) in program.body.zipIdx do
    if let .import_ declaration := item.item then
      if declaration.specifiers.any (fun specifier => Selector.Source.importName specifier == binding) then
        return { bodyIndex := statement, kind := "import" }
  throw s!"no source declaration found for resolved binding `{binding}`"

/-- Reject a second owner of the same resolved binding. Distinct source-unit
ordinals can still declare one `var` binding, so ownership is keyed by the
binding name rather than its matched unit. Import pins are considered first,
then direct pins, then source matches, matching Rust's member target order. -/
private def duplicateClaims (settled : SettledChunk) : Except String (Array Selector.Export.OutcomeRow) := do
  let claims := bindingClaims settled
  let mut owners : Std.HashMap String BindingClaim := {}
  let mut duplicates := #[]
  for claim in claims do
    if let some first := owners.get? claim.binding then
      let declaration ← declarationForBinding settled.candidates.program
        settled.candidates.sourceIndex claim.binding
      duplicates := duplicates.push {
        chunk := settled.candidates.chunk
        logicalModule := claim.modulePath
        entity := claim.entity
        selectorKind := claim.selectorKind
        selectorIndex := claim.selectorIndex
        targetBinding := claim.targetBinding
        selectorPreview := claim.selectorPreview
        outcome := .duplicateClaim claim.binding declaration {
          logicalModule := first.modulePath
          entity := some (.export first.exportName)
        }
      }
    else owners := owners.insert claim.binding claim
  return duplicates

private def outcomesWith (settled : SettledChunk) (duplicates : Array Selector.Export.OutcomeRow) :
    Except String Selector.Export.OutcomeReport := do
  let report ← Selector.Export.outcomeReport settled.candidates.program
    settled.candidates.sourceIndex settled.table settled.infos
  return { outcomes := report.outcomes ++ duplicates }

private def rejectDuplicateBindingClaims (settled : SettledChunk) : Except SelectorRefusal Unit := do
  let duplicates ← (duplicateClaims settled).mapError (fun reason => { reason })
  if let some row := duplicates[0]? then
    match row.outcome with
    | .duplicateClaim binding declaration claimedBy =>
      let claimedByName := match claimedBy.entity with
        | some (.export name) => name
        | _ => "<unnamed>"
      let duplicateName := match row.entity with
        | .export name => name
        | _ => "<unnamed>"
      let reason := s!"duplicate_claim: binding {reprStr binding} (`{declaration.kind}` at body[{declaration.bodyIndex}]) is already claimed by {claimedBy.logicalModule} as `{claimedByName}`; duplicate owner {row.logicalModule} as `{duplicateName}`"
      let report ← (outcomesWith settled duplicates).mapError fun reason => { reason }
      throw { reason, selectorFailure := report.failureDiagnosticsJson? }
    | _ => throw { reason := "internal error: duplicate claim diagnostic has the wrong outcome" }

private def settlePrepared (p : Prepared) (extra : ExtraPins) : Except String SettledChunk := do
  let ⟨candidates, generated⟩ ← (show Except String { c // p.val.classify extra = .ok c } from
    match p.val.classify extra with
    | .ok c => .ok ⟨c, rfl⟩
    | .error why => .error why)
  let sourceSha256 ← match candidates.sourceSha256 with
    | some digest => pure digest
    | none => throw s!"chunk {candidates.chunk} has no source fingerprint"
  let ⟨(sourceEntities, sourceResults), resolved⟩ ←
    (show Except String { pair // settleWithEntities candidates = .ok pair } from
      match settleWithEntities candidates with
      | .ok pair => .ok ⟨pair, rfl⟩
      | .error why => .error why)
  let sourceInfos ← candidates.entities.mapM (sourceEntityInfo candidates)
  let pinRows ← candidates.pins.mapM (pinEntity candidates)
  let pinEntities := pinRows.map (·.1)
  let pinInfos := pinRows.map (·.2)
  unless candidates.entities.size == sourceEntities.size && sourceEntities.size == sourceResults.size do
    throw "structural candidates and settled decisions differ in length"
  let sourceChoices := sourceEntities.toList.zipWith Selector.Resolution.decisions sourceResults.toList
  let pins := pinEntities.toList.zipWith Selector.Resolution.decisions
    (Selector.Resolution.settle pinEntities).toList
  let table ← Selector.Resolution.indexDecisions (sourceEntities ++ pinEntities)
    (sourceChoices.toArray ++ pins.toArray)
  return {
    candidates
    generated := ⟨p, extra, generated⟩
    sourceSha256
    sourceEntities
    sourceResults
    resolved
    infos := sourceInfos ++ pinInfos
    table
    sourceChoices := ⟨sourceChoices, rfl⟩
  }

/-- Gather cheap placement observations from successful target decisions. Keep
each target as a separate claim so streaming consumers need not reconstruct
groups from selector metadata. -/
private def placementFindings (settled : SettledChunk) : Array Selector.Export.PlacementFinding := Id.run do
  let mut claims : Array Selector.Export.PlacementClaim := #[]
  for (info, entityIndex) in settled.infos.zipIdx do
    let decisions := settled.table.choices[entityIndex]?.getD #[]
    for (decision, targetPosition) in decisions.zipIdx do
      if let .resolved place _ := decision then
        claims := claims.push {
          unit := place.unit.toNat
          owner := info.placementModule
          selectorKind := info.selectorKind
          selectorIndex := info.selectorIndex
          targetPosition
        }
  let sortedClaims := (claims.toList.mergeSort (fun left right => left.unit <= right.unit)).toArray
  let mut findings : Array Selector.Export.PlacementFinding := #[]
  let mut unitClaims : Array Selector.Export.PlacementClaim := #[]
  for claim in sortedClaims do
    if let some first := unitClaims[0]? then
      if claim.unit != first.unit then
        if unitClaims.size > 1 then
          findings := findings.push { kind := .duplicateUnitClaim, claims := unitClaims }
        unitClaims := #[claim]
      else unitClaims := unitClaims.push claim
    else unitClaims := #[claim]
  if unitClaims.size > 1 then
    findings := findings.push { kind := .duplicateUnitClaim, claims := unitClaims }

  -- Collapse each ordinal to its owner only when that ordinal has one owner.
  -- Overlaps already have their own finding and should not create a false
  -- ordering transition.
  let mut ownerRuns : Array (String × Array Selector.Export.PlacementClaim) := #[]
  unitClaims := #[]
  for claim in sortedClaims do
    if let some first := unitClaims[0]? then
      if claim.unit != first.unit then
        if let some owner := unitClaims[0]?.map (·.owner) then
          if unitClaims.all (·.owner == owner) then ownerRuns := ownerRuns.push (owner, unitClaims)
        unitClaims := #[claim]
      else unitClaims := unitClaims.push claim
    else unitClaims := #[claim]
  if let some owner := unitClaims[0]?.map (·.owner) then
    if unitClaims.all (·.owner == owner) then ownerRuns := ownerRuns.push (owner, unitClaims)

  let mut previous : Std.HashMap String Nat := {}
  for (run, index) in ownerRuns.zipIdx do
    if let some prior := previous[run.1]? then
      if prior + 1 < index then
        -- Three claims are a compact witness: this owner, an intervening
        -- owner, and the owner returning later in source order.
        let some earlierClaim := ownerRuns[prior]?.bind (·.2[0]?) | continue
        let some interveningClaim := ownerRuns[prior + 1]?.bind (·.2[0]?) | continue
        let some laterClaim := run.2[0]? | continue
        findings := findings.push {
          kind := .ownerInterleaving
          claims := #[earlierClaim, interveningClaim, laterClaim]
        }
    previous := previous.insert run.1 index
  return findings

/-- Build selector diagnostics independently from canonical placement. A
duplicate binding claim is included as a Rust-shaped outcome row here; callers
that need executable placement must use `resolveOutput` or `resolveChunk`,
which reject that same report before returning placement. -/
def resolveReport (input : ChunkProgram) : Except String Selector.Export.OutcomeReport := do
  let settled ← settlePrepared (← prepare input) {}
  outcomesWith settled (← duplicateClaims settled)

private def exportPlacement (settled : SettledChunk) : Except String Selector.Export.Placement :=
  Selector.Export.placementFrom settled.candidates.chunk settled.sourceSha256
    settled.candidates.importOrder (settled.candidates.modules.map owner)
    settled.candidates.sourceIndex settled.table settled.infos (settled.candidates.chunkImports.map (·.map exportImport))
    (settled.candidates.mode.catchall.map fun owner =>
      (owner, CoreJS.LinkedInput.executableSlots settled.candidates.sourceIndex.byStatement.flatten))

private def exportPlacementWithDiagnostics (settled : SettledChunk) :
    Except SelectorRefusal Selector.Export.Placement := do
  match exportPlacement settled with
  | .ok placement => pure placement
  | .error reason =>
    let report ← (outcomesWith settled #[]).mapError fun reportError => { reason := reportError }
    throw {
      reason
      selectorFailure := report.failureDiagnosticsJson?
    }

/-- Resolve candidates and construct the resolver-compatible typed output.
`sourceSha256` is required because placements must fingerprint the exact bytes
that produced the parsed program. -/
def resolveOutput (input : ChunkProgram) : Except String Selector.Export.Output := do
  let settled ← settlePrepared (← prepare input) {}
  (rejectDuplicateBindingClaims settled).mapError (·.reason)
  let outcomes ← Selector.Export.outcomeReport settled.candidates.program settled.candidates.sourceIndex
    settled.table settled.infos
  return { outcomes, placement := ← exportPlacement settled }

/-- Target identity before the resolver assigns a source unit. Anonymous
statement claims have neither a local binding nor a readable export. -/
structure MatchTarget where
  owner : String
  selectorIndex : Nat
  pattern : String
  names : Option (String × String)
  deriving DecidableEq

structure Matched where
  target : MatchTarget
  ordinal : Nat
  binding : Option String

open Selector.Resolution

/-- Exact vector of places claimed by this group, preserving anonymous
targets. Empty or unresolved projections cannot witness a successful export. -/
def chosenFrom (ds : Array Decision) : Option (List Place) :=
  ds.toList.mapM fun
    | .resolved place _ => some place
    | _ => none

def chosen (entity : Entity) (result : Result) : Option (List Place) :=
  chosenFrom (decisions entity result)

def project (id : Identity) (places : List Place) : List Matched :=
  id.targets.toList.zipWith (fun target place =>
    let names := target.binding.map (·, target.exportName)
    ⟨⟨id.canonicalModulePath, id.selectorIndex, id.selectorPreview, names⟩,
      place.unit.toNat, place.binding⟩) places

/-- Require a single whole candidate row, not unrelated per-position
witnesses. Compare ordinals and bindings without relying on BEq for Place. -/
def coordinates (places : List Place) :=
  places.map fun p => (p.unit.toNat, p.binding)

structure Backed (candidate : Candidate) (entity : Entity) (result : Result)
    (hits : List Matched) : Prop where
  exports : candidate.identity.targets.toList.map (·.exportName) = entity.exports.toList
  row : ∃ narrowed places r, result = .ok narrowed ∧ chosen entity result = some places ∧
    places.length = candidate.identity.targets.size ∧ r ∈ narrowed.rows.toList ∧
    entity.rows.contains r = true ∧ (candidate.deferred.isSome || candidate.entity.rows.contains r) = true ∧
    coordinates r.places.toList = coordinates places ∧
    hits = project candidate.identity places

def projectGroup (candidate : Candidate) (entity : Entity) (result : Result)
    (ds : Array Decision) (saved : ds = decisions entity result) :
    Except String { hits // Backed candidate entity result hits } := do
  let id := candidate.identity
  let where_ := s!"{id.canonicalModulePath}: source_matches[{id.selectorIndex}]"
  match accepted : result with
  | .error _ => throw s!"{where_}: rejected decision group"
  | .ok narrowed =>
  let .isTrue exports := (inferInstance : Decidable
    (id.targets.toList.map (·.exportName) = entity.exports.toList)) |
    throw s!"{where_}: candidate export names differ"
  match resolved : chosenFrom ds with
  | none => throw s!"{where_}: unresolved decision group"
  | some places =>
  if count : places.length = id.targets.size then
    match first : narrowed.rows.toList with
    | [] => throw s!"{where_}: empty settled rows"
    | r :: rs =>
      if member : entity.rows.contains r = true then
        if original : (candidate.deferred.isSome || candidate.entity.rows.contains r) = true then
          if same : coordinates r.places.toList = coordinates places then
            return ⟨project id places, exports, narrowed, places, r, accepted,
              by rw [chosen, ← saved]; exact resolved, count,
              by rw [first]; simp, member, original, same, rfl⟩
      throw s!"{where_}: decisions have no joint candidate row"
  throw s!"{where_}: decision count differs from target count"

inductive Projected : List Candidate → List Entity → List Result → List Matched → Prop
  | nil : Projected [] [] [] []
  | cons {c e r cs es rs group rest} : Backed c e r group → Projected cs es rs rest →
      Projected (c :: cs) (e :: es) (r :: rs) (group ++ rest)

/-- Walk in lockstep. A zip would silently discard excess results or candidates. -/
private def projectSaved : (cs : List Candidate) → (es : List Entity) → (rs : List Result) →
    (ds : List (Array Decision)) → ds = es.zipWith decisions rs →
    Except String { hits // Projected cs es rs hits }
  | [], [], [], [], _ => .ok ⟨[], .nil⟩
  | c :: cs, e :: es, r :: rs, d :: ds, same => do
    have parts := List.cons.inj (show d :: ds = decisions e r :: es.zipWith decisions rs from same)
    let ⟨group, backed⟩ ← projectGroup c e r d parts.1
    let ⟨rest, checked⟩ ← projectSaved cs es rs ds parts.2
    return ⟨group ++ rest, .cons backed checked⟩
  | _, _, _, _, _ => .error "structural candidates and settled decisions differ in length"

def projectAll (cs : List Candidate) (es : List Entity) (rs : List Result) :
    Except String { hits // Projected cs es rs hits } :=
  projectSaved cs es rs (es.zipWith decisions rs) rfl

theorem Projected.backed {cs es rs hits} (proof : Projected cs es rs hits) {hit : Matched}
    (present : hit ∈ hits) :
    ∃ c ∈ cs, ∃ e ∈ es, ∃ r ∈ rs, ∃ group, Backed c e r group ∧ hit ∈ group := by
  induction proof with
  | nil => contradiction
  | cons head _ ih =>
    rcases List.mem_append.mp present with here | later
    · exact ⟨_, .head _, _, .head _, _, .head _, _, head, here⟩
    · obtain ⟨c, hc, e, he, r, hr, group, backed, mem⟩ := ih later
      exact ⟨c, .tail _ hc, e, .tail _ he, r, .tail _ hr, group, backed, mem⟩

structure Receipt where
  hits : List Matched
  findings : Array Selector.Export.PlacementFinding := #[]
  chunkId : String
  source : Option String
  /-- The routing policy of the same generated chunk that supplied the selector decisions. -/
  mode : UnassignedMode
  settled : ∃ chunk entities results,
    Generated chunk ∧
    chunk.chunk = chunkId ∧ chunk.program.sourceText = source ∧ chunk.mode = mode ∧
    settleWithEntities chunk = .ok (entities, results) ∧
    Projected chunk.entities.toList entities.toList results.toList hits

/-- Resolve placement while retaining selector outcomes for the Operations
rejection boundary. The ordinary placement APIs project this back to the
existing reason string. -/
def resolvePrepared (p : Prepared) (extra : ExtraPins := {}) :
    Except SelectorRefusal (Debundle.Checker.Resolved.Placement × Receipt) := do
  let settled ← (settlePrepared p extra).mapError fun reason => { reason }
  let findings := placementFindings settled
  (rejectDuplicateBindingClaims settled).mapError fun refusal => { refusal with findings }
  let placement ← (exportPlacementWithDiagnostics settled).mapError fun refusal => { refusal with findings }
  let ⟨hits, projected⟩ ← (projectSaved settled.candidates.entities.toList settled.sourceEntities.toList
    settled.sourceResults.toList settled.sourceChoices.val settled.sourceChoices.property).mapError fun reason => { reason }
  return (Debundle.Checker.Resolved.Placement.fromSelector placement,
    ⟨hits, findings, settled.candidates.chunk, settled.candidates.program.sourceText, settled.candidates.mode,
      settled.candidates, _, _, settled.generated, rfl, rfl, rfl, settled.resolved, projected⟩)

def resolveChunkWithDiagnostics (input : ChunkProgram) :
    Except SelectorRefusal (Debundle.Checker.Resolved.Placement × Receipt) := do
  resolvePrepared (← (prepare input).mapError fun reason => { reason })

/-- Return a typed placement suitable for direct move construction. -/
def resolveChunk (input : ChunkProgram) :
    Except String Debundle.Checker.Resolved.Placement :=
  ((resolveChunkWithDiagnostics input).map Prod.fst).mapError (·.reason)

end Debundle.Checker.SelectorOutput

end
