import Operations.SelectorCandidates
import Operations.SelectorPlacement
import Lean.Data.Json
import Selector.Export
import Selector.Resolution

open Lean (Json)

/-! Convert settled Lean selector candidates into the typed placement model. -/

namespace EsmSplit.Approaches.Operations.SelectorOutput

open EsmSplit.Approaches.Operations.SelectorCandidates
open EsmSplit.Approaches.Operations.AuthoredSpec

structure SelectorRefusal where
  reason : String
  selectorFailure : Option Json := none
  deriving Inhabited

instance : ToString SelectorRefusal := ⟨SelectorRefusal.reason⟩

structure OwnershipSubsetModule where
  chunk : String
  /-- Canonical module path, matching `AuthoredSpec.canonicalModulePath`. -/
  module : String
  /-- Omission keeps every resolved member claim for this module. -/
  bindings : Option (Array String) := none
  /-- Omission keeps every resolved anonymous claim for this module. -/
  anonymousStatements : Option (Array Nat) := none
  deriving Repr, Inhabited, BEq

structure OwnershipSubset where
  modules : Array OwnershipSubsetModule
  deriving Repr, Inhabited

private def hasDuplicates {α : Type} [BEq α] (values : Array α) : Bool :=
  values.toList.eraseDups.length != values.size

private def optionalStrings (json : Json) (key : String) : Except String (Option (Array String)) := do
  match json.getObjVal? key with
  | .error _ => pure none
  | .ok value => some <$> ((← value.getArr?).mapM (·.getStr?))

private def optionalNats (json : Json) (key : String) : Except String (Option (Array Nat)) := do
  match json.getObjVal? key with
  | .error _ => pure none
  | .ok value => some <$> ((← value.getArr?).mapM (·.getNat?))

private def validateObjectKeys (json : Json) (context : String) (allowed : List String) : Except String Unit := do
  let object ← json.getObj?
  for (key, _) in object.toList do
    unless allowed.contains key do throw s!"{context}: unsupported field {reprStr key}"

private def parseSubsetModule (json : Json) : Except String OwnershipSubsetModule := do
  validateObjectKeys json "ownership subset module" ["chunk", "module", "bindings", "anonymous_statements"]
  let chunk ← json.getObjValAs? String "chunk"
  let rawPath ← json.getObjValAs? String "module"
  let module ← AuthoredSpec.canonicalModulePath rawPath
  let bindings ← optionalStrings json "bindings"
  let anonymousStatements ← optionalNats json "anonymous_statements"
  if bindings.any hasDuplicates then throw s!"{chunk}::{module}: duplicate binding in ownership subset"
  if anonymousStatements.any hasDuplicates then
    throw s!"{chunk}::{module}: duplicate anonymous statement in ownership subset"
  return { chunk, module, bindings, anonymousStatements }

/-- Parse the Rust resolver's selection-only ownership subset. Fresh placements
are rejected because this interface filters authored claims only. -/
def OwnershipSubset.parse (json : Json) : Except String OwnershipSubset := do
  validateObjectKeys json "ownership subset" ["modules", "placements"]
  let modules ← json.getObjValAs? (Array Json) "modules"
  match json.getObjVal? "placements" with
  | .error _ => pure ()
  | .ok (.obj placements) =>
    unless placements.isEmpty do throw "ownership subset placements must be empty"
  | .ok _ => throw "ownership subset placements must be an object"
  let modules ← modules.mapM parseSubsetModule
  if hasDuplicates (modules.map fun module => (module.chunk, module.module)) then
    throw "duplicate module in ownership subset"
  return { modules }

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
    | none => throw s!"{pin.modulePath}: members[{pin.memberIndex}] binding `{pin.binding}` has no source place"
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

private structure SettledChunk where
  candidates : ChunkCandidates
  sourceSha256 : String
  sourceEntities : Array Selector.Resolution.Entity
  sourceInfos : Array Selector.Export.EntityInfo
  sourceResults : Array Selector.Resolution.Result
  pinEntities : Array Selector.Resolution.Entity
  pinInfos : Array Selector.Export.EntityInfo
  pinResults : Array Selector.Resolution.Result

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

private def bindingClaims (chunk : ChunkCandidates) (pinEntities : Array Selector.Resolution.Entity)
    (sourceResults : Array Selector.Resolution.Result)
    (pinResults : Array Selector.Resolution.Result) : Array BindingClaim := Id.run do
  let mut claims := #[]
  for (candidate, entityIndex) in chunk.entities.zipIdx do
    let result := sourceResults[entityIndex]!
    let decisions := Selector.Resolution.decisions candidate.entity result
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
    let result := pinResults[pinIndex]!
    let entity := pinEntities[pinIndex]!
    let decision := (Selector.Resolution.decisions entity result)[0]!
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
private def duplicateClaimRow? (settled : SettledChunk) : Except String (Option Selector.Export.OutcomeRow) := do
  let claims := bindingClaims settled.candidates settled.pinEntities
    settled.sourceResults settled.pinResults
  let mut owners : Std.HashMap String BindingClaim := {}
  for claim in claims do
    if let some first := owners.get? claim.binding then
      let declaration ← declarationForBinding settled.candidates.program
        settled.candidates.sourceIndex claim.binding
      return some {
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
    owners := owners.insert claim.binding claim
  return none

private def rejectDuplicateBindingClaims (settled : SettledChunk) : Except String Unit := do
  match ← duplicateClaimRow? settled with
  | none => pure ()
  | some row =>
    match row.outcome with
    | .duplicateClaim binding declaration claimedBy =>
      let claimedByName := match claimedBy.entity with
        | some (.export name) => name
        | _ => "<unnamed>"
      let duplicateName := match row.entity with
        | .export name => name
        | _ => "<unnamed>"
      throw s!"duplicate_claim: binding {reprStr binding} (`{declaration.kind}` at body[{declaration.bodyIndex}]) is already claimed by {claimedBy.logicalModule} as `{claimedByName}`; duplicate owner {row.logicalModule} as `{duplicateName}`"
    | _ => throw "internal error: duplicate claim diagnostic has the wrong outcome"

private def settledEntities (settled : SettledChunk) : Array Selector.Resolution.Entity :=
  settled.sourceEntities ++ settled.pinEntities

private def settledInfos (settled : SettledChunk) : Array Selector.Export.EntityInfo :=
  settled.sourceInfos ++ settled.pinInfos

private def settledResults (settled : SettledChunk) : Array Selector.Resolution.Result :=
  settled.sourceResults ++ settled.pinResults

private def executableUnit (chunk : ChunkCandidates) (ordinal : Nat) : Bool := Id.run do
  let some unit := chunk.sourceIndex.units[ordinal]? | return false
  let some statement := chunk.program.body[unit.statement.toNat]? | return false
  return statement.item matches .statement _ | .exportNamed { declaration := some _, .. } | .exportDefault _

/-- Resolve intervals against the full structural placement, before any
ownership subset can make another owner's units appear unclaimed. -/
private def applyResidualIntervals (settled : SettledChunk) (placement : Selector.Export.Placement) :
    Except String Selector.Export.Placement := do
  if !settled.candidates.modules.any (·.residualInterval.isSome) then return placement
  let mut units := placement.units
  for module in settled.candidates.modules do
    let some interval := module.residualInterval | continue
    let label := s!"{placement.chunkId}::{module.canonicalPath}: residual_interval"
    unless interval.sourceSha256 == settled.sourceSha256 do
      throw s!"{label}: stale source_sha256"
    unless interval.start < interval.endExclusive && interval.endExclusive ≤ units.size do
      throw s!"{label}: interval must be nonempty and inside the source's {units.size} units"
    let mut remaining := #[]
    for ordinal in [interval.start:interval.endExclusive] do
      if (placement.units[ordinal]!).owner.isNone && executableUnit settled.candidates ordinal then
        remaining := remaining.push ordinal
    unless !remaining.isEmpty && remaining == interval.expectedUnits do
      throw s!"{label}: unclaimed executable units differ from expected_units ({remaining.size} actual, {interval.expectedUnits.size} expected)"
    for ordinal in remaining do
      if let some previous := (units[ordinal]!).owner then
        throw s!"{label}: source-unit ordinal {ordinal} is already claimed by residual_interval in {previous}"
      units := units.modify ordinal fun unit => { unit with owner := some module.canonicalPath }
  Selector.Export.placementFromUnits placement.chunkId placement.sourceSha256
    settled.candidates.importOrder (settled.candidates.modules.map owner) units placement.chunkImports

private def settleChunk (input : ChunkProgram) : Except String SettledChunk := do
  let chunks ← SelectorCandidates.generate #[input]
  let candidates ← match chunks[0]? with
    | some chunk => pure chunk
    | none => throw "selector candidate generation returned no chunk"
  let sourceSha256 ← match candidates.sourceSha256 with
    | some digest => pure digest
    | none => throw s!"chunk {candidates.chunk} has no source fingerprint"
  let sourceResults ← SelectorCandidates.settleCandidates candidates
  let sourceEntities := candidates.entities.map (·.entity)
  let sourceInfos ← candidates.entities.mapM (sourceEntityInfo candidates)
  let pinRows ← candidates.pins.mapM (pinEntity candidates)
  let pinEntities := pinRows.map (·.1)
  let pinInfos := pinRows.map (·.2)
  let pinResults := Selector.Resolution.settle pinEntities
  return {
    candidates
    sourceSha256
    sourceEntities
    sourceInfos
    sourceResults
    pinEntities
    pinInfos
    pinResults
  }

private def validateSubset (candidates : ChunkCandidates) (subset : OwnershipSubset) : Except String Unit := do
  for selection in subset.modules do
    if selection.chunk != candidates.chunk then continue
    unless candidates.modules.any (·.canonicalPath == selection.module) do
      throw s!"ownership subset names unknown module {selection.chunk}::{selection.module}"
    let knownBindings :=
      (candidates.entities.filter (·.identity.canonicalModulePath == selection.module)).flatMap
        (fun candidate => candidate.identity.targets.map (·.exportName)) ++
      (candidates.pins.filter (·.canonicalModulePath == selection.module)).map (·.exportName)
    for binding in selection.bindings.getD #[] do
      unless knownBindings.contains binding do
        throw s!"ownership subset names unknown binding {reprStr binding} in {selection.chunk}::{selection.module}"
    let knownAnonymous := (candidates.entities.filter fun candidate =>
      candidate.identity.canonicalModulePath == selection.module &&
        candidate.identity.kind == .claimStatement).filterMap (·.identity.anonymousStatementIndex)
    for index in selection.anonymousStatements.getD #[] do
      unless knownAnonymous.contains index do
        throw s!"ownership subset names unknown anonymous statement selector index {index} in {selection.chunk}::{selection.module}"

private def keepsTarget (subset : OwnershipSubset) (info : Selector.Export.EntityInfo)
    (target : Selector.Export.Target) : Bool := Id.run do
  let some selection := subset.modules.find? fun selection =>
    selection.chunk == info.chunk && selection.module == info.placementModule
    | return false
  match target.entity with
  | .export name => return selection.bindings.all (·.contains name)
  | .anonymousStatement index => return selection.anonymousStatements.all (·.contains index)

/-- Retain only selected, settled claims. The public subset resolver validates
the complete canonical placement before calling this filter. -/
private def selectedResolvedTarget (subset : OwnershipSubset) (entity : Selector.Resolution.Entity)
    (info : Selector.Export.EntityInfo) (result : Selector.Resolution.Result) :
    Option (Selector.Resolution.Entity × Selector.Export.EntityInfo × Selector.Resolution.Result) := Id.run do
  let decisions := Selector.Resolution.decisions entity result
  let positions := info.targets.zipIdx.filterMap fun (target, index) =>
    if keepsTarget subset info target then
      match decisions[index]? with
      | some (.resolved place _) => some (index, place)
      | _ => none
    else none
  if positions.isEmpty then return none
  let indices := positions.map Prod.fst
  let selectedEntity := {
    entity with
    exports := indices.map fun index => entity.exports[index]!
    rows := #[]
    references := #[]
  }
  let selectedInfo := { info with targets := indices.map fun index => info.targets[index]! }
  let row : Selector.Resolution.Row := { places := positions.map Prod.snd }
  let selectedResult : Selector.Resolution.Result := .ok {
    rows := #[row]
    unreferencedRows := 1
  }
  return some (selectedEntity, selectedInfo, selectedResult)

private def exportSelectedPlacement (settled : SettledChunk) (canonical : Selector.Export.Placement)
    (subset : OwnershipSubset) :
    Except String Selector.Export.Placement := do
  validateSubset settled.candidates subset
  let mut entities := #[]
  let mut infos := #[]
  let mut results := #[]
  for ((candidate, info), result) in (settled.candidates.entities.zip settled.sourceInfos).zip settled.sourceResults do
    if let some (entity, info, result) := selectedResolvedTarget subset candidate.entity info result then
      entities := entities.push entity
      infos := infos.push info
      results := results.push result
  for ((entity, info), result) in (settled.pinEntities.zip settled.pinInfos).zip settled.pinResults do
    if let some (entity, info, result) := selectedResolvedTarget subset entity info result then
      entities := entities.push entity
      infos := infos.push info
      results := results.push result
  let placement ← Selector.Export.buildPlacement settled.candidates.chunk settled.sourceSha256
    settled.candidates.importOrder (settled.candidates.modules.map owner)
    settled.candidates.sourceIndex entities infos results (settled.candidates.chunkImports.map (·.map exportImport))
  let mut units := placement.units
  for module in settled.candidates.modules do
    let some interval := module.residualInterval | continue
    let some selection := subset.modules.find? (fun selection =>
        selection.chunk == placement.chunkId && selection.module == module.canonicalPath) | continue
    unless selection.bindings.isNone && selection.anonymousStatements.isNone do continue
    for ordinal in interval.expectedUnits do
      units := units.set! ordinal canonical.units[ordinal]!
  Selector.Export.placementFromUnits placement.chunkId placement.sourceSha256
    settled.candidates.importOrder (settled.candidates.modules.map owner) units placement.chunkImports

/-- Build selector diagnostics independently from canonical placement. A
duplicate binding claim is included as a Rust-shaped outcome row here; callers
that need executable placement must use `resolveOutput` or `resolveChunk`,
which reject that same report before returning placement. -/
def resolveReport (input : ChunkProgram) : Except String Selector.Export.OutcomeReport := do
  let settled ← settleChunk input
  let report ← Selector.Export.buildOutcomeReport settled.candidates.program
    settled.candidates.sourceIndex
    (settledEntities settled) (settledInfos settled) (settledResults settled)
  match ← duplicateClaimRow? settled with
  | none => pure report
  | some duplicate => return { report with outcomes := report.outcomes.push duplicate }

private def exportPlacement (settled : SettledChunk) : Except String Selector.Export.Placement := do
  let structural ← Selector.Export.buildPlacement settled.candidates.chunk settled.sourceSha256
    settled.candidates.importOrder (settled.candidates.modules.map owner)
    settled.candidates.sourceIndex (settledEntities settled) (settledInfos settled)
    (settledResults settled) (settled.candidates.chunkImports.map (·.map exportImport))
  applyResidualIntervals settled structural

private def exportPlacementWithDiagnostics (settled : SettledChunk) :
    Except SelectorRefusal Selector.Export.Placement := do
  match exportPlacement settled with
  | .ok placement => pure placement
  | .error reason =>
    let report ← (Selector.Export.buildOutcomeReport settled.candidates.program
      settled.candidates.sourceIndex (settledEntities settled) (settledInfos settled)
      (settledResults settled)).mapError fun reportError => { reason := reportError }
    throw {
      reason
      selectorFailure := report.failureDiagnosticsJson?
    }

/-- Resolve candidates and construct the resolver-compatible typed output.
`sourceSha256` is required because placements must fingerprint the exact bytes
that produced the parsed program. -/
def resolveOutput (input : ChunkProgram) : Except String Selector.Export.Output := do
  let settled ← settleChunk input
  rejectDuplicateBindingClaims settled
  let outcomes ← Selector.Export.buildOutcomeReport settled.candidates.program settled.candidates.sourceIndex
    (settledEntities settled) (settledInfos settled) (settledResults settled)
  return { outcomes, placement := ← exportPlacement settled }

/-- Resolve placement while retaining selector outcomes for the Operations
rejection boundary. The ordinary placement APIs project this back to the
existing reason string. -/
def resolveChunkWithDiagnostics (input : ChunkProgram) (subset : Option OwnershipSubset := none) :
    Except SelectorRefusal EsmSplit.Approaches.Operations.Resolved.Placement := do
  let settled ← (settleChunk input).mapError fun reason => { reason }
  rejectDuplicateBindingClaims settled |>.mapError fun reason => { reason }
  let canonical ← exportPlacementWithDiagnostics settled
  let placement ← match subset with
    | none => pure canonical
    | some subset =>
      (exportSelectedPlacement settled canonical subset).mapError fun reason => { reason }
  (EsmSplit.Approaches.Operations.Resolved.Placement.fromSelector placement).mapError fun reason => { reason }

/-- Return a typed placement suitable for direct move construction. -/
def resolveChunk (input : ChunkProgram) :
    Except String EsmSplit.Approaches.Operations.Resolved.Placement :=
  (resolveChunkWithDiagnostics input).mapError (·.reason)

/-- Resolve the full authored context, then expose only the claims named by a
typed selection. This mirrors the Rust ownership-subset view while keeping the
placement in memory and leaving ordinary `--exclude` planning semantics alone. -/
def resolveChunkSubset (input : ChunkProgram) (subset : OwnershipSubset) :
    Except String EsmSplit.Approaches.Operations.Resolved.Placement :=
  (resolveChunkWithDiagnostics input (some subset)).mapError (·.reason)

end EsmSplit.Approaches.Operations.SelectorOutput
