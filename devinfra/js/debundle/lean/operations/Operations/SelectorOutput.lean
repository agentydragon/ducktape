import Operations.SelectorCandidates
import Operations.SelectorPlacement
import Selector.Export
import Selector.Resolution

/-! Convert settled Lean selector candidates into the typed placement model. -/

namespace EsmSplit.Approaches.Operations.SelectorOutput

open EsmSplit.Approaches.Operations.SelectorCandidates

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

private def bindingKindPreview : Option String → String
  | none => "None"
  | some "import_specifier" => "Some(ImportSpecifier)"
  | some "variable_declarator" => "Some(VariableDeclarator)"
  | some "function_declaration" => "Some(FunctionDeclaration)"
  | some "class_declaration" => "Some(ClassDeclaration)"
  | some other => s!"Some({other})"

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
  let pin := match named.find? (·.modulePath == module) with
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
      .anonymousStatement candidate.identity.selectorIndex
    else .export target.exportName
    targetBinding := target.binding
  }
  return {
    chunk := chunk.chunk
    logicalModule := candidate.identity.modulePath
    selectorKind := selectorKind candidate.identity.kind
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
      selectorKind := .binding
      targets := #[{ entity := .export pin.exportName }]
      selectorPreview := some (pinPreview pin)
    })

private def owner (module : ModuleMetadata) : Selector.Export.Owner := {
  path := module.path
  imports := module.imports.map fun imports => imports.map fun
    | .module path => .module path
    | .chunk id => .chunk id
}

/-- Resolve candidates and construct the resolver-compatible typed output.
`sourceSha256` is required because placements must fingerprint the exact bytes
that produced the parsed program. -/
def resolveOutput (input : ChunkProgram) : Except String Selector.Export.Output := do
  let chunks ← SelectorCandidates.generate #[input]
  let chunk ← match chunks[0]? with
    | some chunk => pure chunk
    | none => throw "selector candidate generation returned no chunk"
  let sourceSha256 ← match chunk.sourceSha256 with
    | some digest => pure digest
    | none => throw s!"chunk {chunk.chunk} has no source fingerprint"
  let sourceResults ← SelectorCandidates.settleCandidates chunk
  let sourceEntities := chunk.entities.map (·.entity)
  let sourceInfos ← chunk.entities.mapM (sourceEntityInfo chunk)
  let pinRows ← chunk.pins.mapM (pinEntity chunk)
  let pinEntities := pinRows.map (·.1)
  let pinInfos := pinRows.map (·.2)
  let pinResults := Selector.Resolution.settle pinEntities
  Selector.Export.buildOutput chunk.chunk sourceSha256 chunk.importOrder
    (chunk.modules.map owner) chunk.sourceIndex
    (sourceEntities ++ pinEntities) (sourceInfos ++ pinInfos) (sourceResults ++ pinResults)

/-- Return a typed placement suitable for direct move construction. -/
def resolveChunk (input : ChunkProgram) :
    Except String EsmSplit.Approaches.Operations.Resolved.Placement := do
  let output ← resolveOutput input
  return EsmSplit.Approaches.Operations.Resolved.Placement.fromSelector output.placement

end EsmSplit.Approaches.Operations.SelectorOutput
