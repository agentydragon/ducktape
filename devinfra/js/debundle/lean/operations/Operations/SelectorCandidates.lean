import Operations.SelectorSpec
import Selector.Align
import Selector.Alpha
import Selector.Globals
import Selector.Match
import Selector.Project
import Selector.Resolution
import Selector.Source
import NativeJs.Parser
import EsmSplit.ESTreeUnits
import EsmSplit.Lower

/-!
# Selector candidate projection

This is the pre-resolution adapter from authored source matches and a parsed
chunk program to candidate rows. It preserves every top-level alignment and
the original source-unit mapping. Nested list matching remains greedy, as in
the Rust matcher. Binding-anchor predicates fail closed until the resolver
can replay them after its reference fixpoint.
-/

namespace EsmSplit.Approaches.Operations.SelectorCandidates

open ESTree
open EsmSplit.Approaches.Operations.AuthoredSpec

inductive SelectorKind where
  | memberBinding
  | sourceMatch
  | claimStatement
  deriving Repr, BEq, Inhabited

structure Target where
  exportName : String
  /-- Template-local name for source-match targets; absent for anonymous claims. -/
  binding : Option String := none
  deriving Repr, BEq, Inhabited

structure Identity where
  chunk : String
  modulePath : String
  kind : SelectorKind
  selectorIndex : Nat
  groupIndex : Nat
  selectorPreview : String
  targets : Array Target
  note : Option String := none
  comment : Option String := none
  noReentryCall : Option NoReentryCall := none
  deriving Repr, Inhabited

structure Candidate where
  identity : Identity
  entity : Selector.Resolution.Entity
  /-- Ambiguous cross-module names are retained for the caller's diagnostic path. -/
  ambiguousReferences : Array (String × Array String) := #[]
  deriving Repr, Inhabited

structure PinnedMember where
  chunk : String
  modulePath : String
  memberIndex : Nat
  exportName : String
  binding : String
  requestedKind : Option String
  place : Option Selector.Resolution.Place
  deriving Repr, Inhabited

structure ModuleProgram where
  chunk : String
  path : String
  spec : Module
  program : Program
  sourceSha256 : Option String := none
  importOrder : Array String := #[]
  deriving Inhabited

structure ModuleMetadata where
  path : String
  imports : Option (Array DeclaredImport)
  annotations : Yaml
  comment : Option String
  note : Option String
  deriving Repr, Inhabited

structure ChunkCandidates where
  chunk : String
  sourceIndex : Selector.Source.Index
  entities : Array Candidate
  pins : Array PinnedMember
  sourceSha256 : Option String
  importOrder : Array String
  modules : Array ModuleMetadata
  deriving Inhabited

private inductive UnitKind where
  | import_
  | variable
  | function_
  | class_
  | other
  deriving Repr, BEq, Inhabited

private structure UnitInfo where
  statement : Nat
  kind : UnitKind
  deriving Repr, BEq, Inhabited

private structure SuccessfulAlignment where
  state : Selector.Alpha.State
  positions : Array (Option Nat)
  replacement : Option (Nat × Nat) := none

private structure SourceContext where
  index : Selector.Source.Index
  units : Array UnitInfo
  subjects : Array Selector.Match.Subject
  unitSubjects : Array Selector.Match.Subject

private structure Draft where
  identity : Identity
  entity : Selector.Resolution.Entity
  freeNames : Array String
  deriving Inhabited

private def kindOf (topLevel : TopLevel) : UnitKind :=
  match topLevel.item with
  | .import_ _ => .import_
  | .statement (.declaration (.variable _)) => .variable
  | .statement (.declaration (.function_ _)) => .function_
  | .statement (.declaration (.class_ _)) => .class_
  | .exportNamed { declaration := some (.variable _), .. } => .variable
  | .exportNamed { declaration := some (.function_ _), .. } => .function_
  | .exportNamed { declaration := some (.class_ _), .. } => .class_
  | .exportDefault (.function_ _) => .function_
  | .exportDefault (.class_ _) => .class_
  | _ => .other

private def sourceContext (program : Program) : Except String SourceContext := do
  let index ← Selector.Source.index program
  let mut subjects := #[]
  let mut units := #[]
  let mut unitSubjects := #[]
  for (topLevel, statement) in program.body.zipIdx do
    let projected ← (Selector.Project.subject topLevel).mapError fun why =>
      s!"top-level item {statement}: {why}"
    subjects := subjects.push projected
    let pieces ← ESTreeUnits.nodes { program with body := #[topLevel] }
    for piece in pieces do
      units := units.push { statement, kind := kindOf piece }
      let pieceSubject ← (Selector.Project.subject piece).mapError fun why =>
        s!"source unit at top-level item {statement}: {why}"
      unitSubjects := unitSubjects.push pieceSubject
  return { index, units, subjects, unitSubjects }

private partial def patternRoles (pattern : Selector.Match.Pattern) : Array (Selector.Match.IdentifierRole × String) :=
  match pattern with
  | .containsBindingPending _ anchor | .containsBinding _ anchor _ => #[(.reference, anchor)]
  | .listContainsBindingPending anchor inner | .listContainsBinding anchor _ inner =>
    #[(.reference, anchor)] ++ patternRoles inner
  | .identifier role name => #[(role, name)]
  | .node _ _ _ _ _ _ children => Id.run do
    let mut out := #[]
    for child in children do
      match child with
      | .item inner | .floating inner => out := out ++ patternRoles inner
      | .gap => pure ()
    return out
  | _ => #[]

private def stableUnique (values : Array String) : Array String := Id.run do
  let mut result := #[]
  for value in values do
    if !result.contains value then result := result.push value
  return result

private def patternFreeNames (pattern : Selector.Match.Pattern) : Array String :=
  let roles := patternRoles pattern
  let bound := stableUnique (roles.filterMap fun
    | (.binding, name) => some name
    | _ => none)
  stableUnique (roles.filterMap fun
    | (.reference, name) => if bound.contains name then none else some name
    | _ => none)

private def patternParts (pattern : Selector.Match.Pattern) : Except String (Array (Selector.Align.Part Selector.Match.Pattern)) := do
  match pattern with
  | .node .other "StatementWindow" [] none none false #[.item (.node .other "List" ["body"] none none false parts)] =>
    pure parts
  | _ => throw "projected selector window has an unexpected shape"

private structure NormalizedParts where
  parts : Array (Selector.Align.Part Selector.Match.Pattern)
  originalOffset : Nat

private def isGap : Selector.Align.Part α → Bool
  | .gap => true
  | _ => false

private def normalizeParts (parts : Array (Selector.Align.Part Selector.Match.Pattern)) : NormalizedParts := Id.run do
  let mut out : Array (Selector.Align.Part Selector.Match.Pattern) := #[]
  for part in parts do
    match part with
    | .gap =>
      if !(out.back?.map isGap |>.getD false) then
        out := out.push .gap
    | _ => out := out.push part
  let mut offset := 0
  if out.isEmpty || !(out[0]?.map isGap |>.getD false) then
    out := #[.gap] ++ out
    offset := 1
  if out.isEmpty || !(out.back?.map isGap |>.getD false) then
    out := out.push .gap
  return { parts := out, originalOffset := offset }

private def bindingInRoot (state : Selector.Alpha.State) (name : String) : Option String := do
  let frame ← state.frames.reverse.find? fun frame => frame.kind == .function_
  frame.pairs.lookup name

private def firstDeclaration (index : Selector.Source.Index) (name : String) : Option Nat :=
  (index.declarations.getD name #[])[0]?

private def freeTargetBinding (state : Selector.Alpha.State) (name : String) : Option String :=
  (Selector.Alpha.freeBindings state).lookup name

private def targetPlaceOptions (context : SourceContext) (state : Selector.Alpha.State)
    (mode : Selector.Alpha.Mode) (target : Target) : Array Selector.Resolution.Place := Id.run do
  let some localName := target.binding | return #[]
  let binding := if mode == .exact && (context.index.declarations.getD localName #[]).size > 0 then
      some localName
    else match bindingInRoot state localName with
      | some value => some value
      | none => freeTargetBinding state localName
  let some binding := binding | return #[]
  let some unit := firstDeclaration context.index binding | return #[]
  return #[{ unit, binding := some binding }]

private def targetCombinations (options : Array (Array Selector.Resolution.Place)) : Array (Array Selector.Resolution.Place) := Id.run do
  let mut rows : Array (Array Selector.Resolution.Place) := #[#[]]
  for choices in options do
    if choices.isEmpty then return #[]
    let mut next := #[]
    for row in rows do
      for place in choices do next := next.push (row.push place)
    rows := next
  return rows

private def claimUnit (context : SourceContext) (statement : Nat)
    (replacement : Option (Nat × Nat)) : Option Nat := do
  if let some (replacedStatement, unit) := replacement then
    if replacedStatement == statement then return unit
  (context.units.zipIdx.find? fun (info, _) => info.statement == statement).map (·.2)

private def oneDeclaratorTemplate (template : Program) (parts : Array (Selector.Align.Part Selector.Match.Pattern))
    (targets : Array Target) : Bool := Id.run do
  if template.body.size != 1 || parts.size != 1 || targets.isEmpty then return false
  let .item _ := parts[0]! | return false
  let .statement (.declaration (.variable declaration)) := template.body[0]!.item | return false
  if declaration.declarations.size != 1 then return false
  let declared := Lower.topDefs template.body[0]!.item
  return targets.all fun target => target.binding.all (fun name => declared.contains name)

private def appendRowsForState (context : SourceContext) (targets : Array Target)
    (mode : Selector.Alpha.Mode) (claim : Bool) (positions : Array (Option Nat)) (replacement : Option (Nat × Nat))
    (state : Selector.Alpha.State) (targetPatternIndex : Option Nat)
    (rows : Array Selector.Resolution.Row) : Except String (Array Selector.Resolution.Row) := do
  let placeRows ← if claim then do
    let some patternIndex := targetPatternIndex | throw "claim_statement selector has no fixed top-level statement"
    let some (some statement) := positions[patternIndex]? | throw "claim_statement alignment omitted its target statement"
    let some unit := claimUnit context statement replacement | throw "claim_statement target has no source unit"
    pure #[#[{ unit, binding := none }]]
  else do
    let placesByTarget := targets.map (targetPlaceOptions context state mode)
    pure (targetCombinations placesByTarget)
  let mut result := rows
  for placeRow in placeRows do
    let free := (Selector.Alpha.freeBindings state).filter fun (name, _) =>
      !(targets.any fun target => target.binding == some name)
    let row : Selector.Resolution.Row := { places := placeRow, free }
    if !result.contains row then result := result.push row
  return result

private def makeRows (context : SourceContext) (template : Program) (targets : Array Target)
    (freeNames : Array String) (patternParts : Array (Selector.Align.Part Selector.Match.Pattern))
    (mode : Selector.Alpha.Mode) (budget : Nat) (claim : Bool) : Except String (Array Selector.Resolution.Row) := do
  let normalized := normalizeParts patternParts
  let targetPatternIndex := if claim then
    (patternParts.toList.zipIdx.reverse.find? fun (part, _) => part matches .item _).map (fun (_, index) => index + normalized.originalOffset)
  else none
  let mut rows : Array Selector.Resolution.Row := #[]
  let mut initial : Selector.Alpha.State := {}
  initial := { initial with free := freeNames.toList }
  if !claim && oneDeclaratorTemplate template patternParts targets then
    let .item itemPattern := patternParts[0]! | throw "single-declarator selector pattern is not an item"
    let mut work := 0
    for statement in [:context.subjects.size] do
      let matchingUnits := context.units.zipIdx.filter fun (info, _) => info.statement == statement
      let isSplit := matchingUnits.size > 1
      if !isSplit then
        if work >= budget then throw "selector single-declarator match budget exhausted"
        work := work + 1
        match ← Selector.Match.matchTree itemPattern context.subjects[statement]! mode initial with
        | none => pure ()
        | some state =>
          let positions := (Array.replicate normalized.parts.size none).set!
            normalized.originalOffset (some statement)
          rows ← appendRowsForState context targets mode false positions none state targetPatternIndex rows
      else
        for (info, ordinal) in matchingUnits do
          if work >= budget then throw "selector single-declarator match budget exhausted"
          work := work + 1
          match ← Selector.Match.matchTree itemPattern context.unitSubjects[ordinal]! mode initial with
          | none => pure ()
          | some state =>
            let positions := (Array.replicate normalized.parts.size none).set!
              normalized.originalOffset (some statement)
            rows ← appendRowsForState context targets mode false positions (some (statement, ordinal))
              state targetPatternIndex rows
  else
    let alignments ← Selector.Align.alignAllM
      (fun pattern subject state => Selector.Match.matchTree pattern subject mode state)
      normalized.parts context.subjects initial budget
      "selector top-level alignment budget exhausted"
    for alignment in alignments do
      rows ← appendRowsForState context targets mode claim alignment.positions none
        alignment.state targetPatternIndex rows
  return rows

private def makeDraft (context : SourceContext) (module : ModuleProgram)
    (selectorIndex : Nat) (sourceMatch : SourceMatch) (budget : Nat) : Except String (Option Draft) := do
  if sourceMatch.claimStatement && !sourceMatch.bindings.isEmpty then
    throw s!"{module.path}: source_matches[{selectorIndex}] claim has bindings"
  if sourceMatch.claimStatement then pure ()
  else if sourceMatch.bindings.isEmpty then
    throw s!"{module.path}: source_matches[{selectorIndex}] has no bindings or claim_statement"
  let template ← (NativeJs.parse sourceMatch.matchSource).mapError (fun why =>
    s!"{module.path}: source_matches[{selectorIndex}] match parse: {why}")
  if sourceMatch.claimStatement && template.body.size > 1 &&
      !(Lower.topDefs template.body[template.body.size - 1]!.item).isEmpty then
    throw s!"{module.path}: source_matches[{selectorIndex}] anonymous claim ends in a binding declaration"
  let pattern ← (Selector.Project.patternWindow template.body).mapError (fun why =>
    s!"{module.path}: source_matches[{selectorIndex}] projection: {why}")
  let parts ← patternParts pattern
  if parts.isEmpty then throw s!"{module.path}: source_matches[{selectorIndex}] has an empty match window"
  let freeNames := patternFreeNames pattern
  let targets ← if sourceMatch.claimStatement then pure #[] else do
    sourceMatch.bindings.mapM fun binding => do
      let (localName, exportName) := match binding with
        | .local name => (name, name)
        | .detailed localName name => (localName, name.getD localName)
      pure ({ exportName, binding := some localName } : Target)
  for target in targets do
    if (targets.filter (·.binding == target.binding)).size > 1 then
      throw s!"{module.path}: source_matches[{selectorIndex}] repeats target {target.binding.getD ""}"
  let referenceNames := freeNames.filter fun name => !(targets.any fun target => target.binding == some name)
  let mode := if sourceMatch.exact then .exact else .alpha
  let rows ← makeRows context template targets freeNames parts mode budget sourceMatch.claimStatement
  let targets := if sourceMatch.claimStatement then
    #[{ exportName := String.singleton '\u0000' ++ s!"claim:{module.chunk}:{module.path}:{selectorIndex}", binding := none }]
  else targets
  let kind := if sourceMatch.claimStatement then .claimStatement else .sourceMatch
  let identity : Identity := {
    chunk := module.chunk
    modulePath := module.path
    kind
    selectorIndex
    groupIndex := selectorIndex
    selectorPreview := sourceMatch.matchSource
    targets
    note := sourceMatch.note
    comment := sourceMatch.comment
    noReentryCall := sourceMatch.noReentryCall
  }
  let entity : Selector.Resolution.Entity := {
    exports := targets.map (·.exportName)
    rows
  }
  return some { identity, entity, freeNames := referenceNames }

private def importLocal (specifier : ImportSpecifier) : String :=
  match specifier with
  | .default id | .namespace id | .named _ id => id.name

private def pinPlace (context : SourceContext) (name : String) (requestedKind : Option String) : Option Selector.Resolution.Place := Id.run do
  let some declarationUnits := context.index.declarations.get? name | return none
  let kindMatches := fun unit => match context.units[unit]? with
    | none => false
    | some info =>
      match requestedKind with
      | none => info.kind != .import_
      | some "variable_declarator" => info.kind == .variable
      | some "function_declaration" => info.kind == .function_
      | some "class_declaration" => info.kind == .class_
      | some "import_specifier" => false
      | some _ => false
  let hasMatch := declarationUnits.any kindMatches
  if !hasMatch then return none
  let some unit := declarationUnits[0]? | return none
  return some { unit, binding := some name }

private def importPinPlace (context : SourceContext) (program : Program) (name : String) : Option Selector.Resolution.Place := Id.run do
  let mut unitOrdinal := 0
  for (topLevel, statement) in program.body.zipIdx do
    let pieces := (ESTreeUnits.nodes { program with body := #[topLevel] }).toOption.getD #[]
    if let .import_ declaration := topLevel.item then
      if declaration.specifiers.any (fun specifier => importLocal specifier == name) then
        return some { unit := unitOrdinal, binding := some name }
    unitOrdinal := unitOrdinal + pieces.size
  none

private def pinCandidates (context : SourceContext) (module : ModuleProgram) : Except String (Array PinnedMember) := do
  let mut pins := #[]
  for (member, memberIndex) in module.spec.members.zipIdx do
    let binding := member.binding
    let kindOk := match binding.kind with
      | none | some "variable_declarator" | some "function_declaration" | some "class_declaration" | some "import_specifier" => true
      | some _ => false
    unless kindOk do throw s!"{module.path}: members[{memberIndex}] has unsupported binding kind {binding.kind.getD ""}"
    let place := if binding.kind == some "import_specifier" then
      importPinPlace context module.program binding.name
    else pinPlace context binding.name binding.kind
    pins := pins.push {
      chunk := module.chunk
      modulePath := module.path
      memberIndex
      exportName := member.name.getD binding.name
      binding := binding.name
      requestedKind := binding.kind
      place
    }
  pure pins

private def generatedExports (drafts : Array Draft) (pins : Array PinnedMember) : Array Selector.Resolution.Export := Id.run do
  let mut result := #[]
  for (draft, entityIndex) in drafts.zipIdx do
    for (target, position) in draft.identity.targets.zipIdx do
      if target.binding.isSome then
        result := result.push {
          name := target.exportName
          module := draft.identity.modulePath
          referent := .projected entityIndex position
        }
  for pin in pins do
    result := result.push {
      name := pin.exportName
      module := pin.modulePath
      referent := .fixed pin.binding
    }
  return result

private def classifyReferences (drafts : Array Draft) (pins : Array PinnedMember)
    (exports : Array Selector.Resolution.Export) (contexts : Array SourceContext)
    (chunks : Array ModuleProgram) : Array Candidate := Id.run do
  let mut result := #[]
  for (draft, entityIndex) in drafts.zipIdx do
    let moduleIndex := chunks.findIdx? fun input => input.path == draft.identity.modulePath
    let context := moduleIndex.bind (contexts[·]?)
    let mut references := #[]
    let mut globals := #[]
    let mut ambiguous := #[]
    for name in draft.freeNames do
      let shadowed := context.map (fun c => c.index.shadowed.toArray) |>.getD #[]
      match Selector.Resolution.classify name draft.identity.modulePath exports Selector.Globals.names shadowed with
      | .reference entry =>
        match entry.referent with
        | .projected target position =>
          if target == entityIndex then
            references := references.push { name, referent := .unprojected }
          else references := references.push { name, referent := .projected target position }
        | .fixed binding => references := references.push { name, referent := .fixed binding }
        | .unprojected => references := references.push { name, referent := .unprojected }
      | .global => globals := globals.push name
      | .wildcard => references := references.push { name, referent := .unprojected }
      | .ambiguous modules =>
        ambiguous := ambiguous.push (name, modules)
        references := references.push { name, referent := .unprojected }
    let entity := { draft.entity with references, globals }
    result := result.push { identity := draft.identity, entity, ambiguousReferences := ambiguous }
  return result

private def generateChunk (chunk : String) (inputs : Array ModuleProgram)
    (budget : Nat) : Except String ChunkCandidates := do
  let some first := inputs[0]? | throw s!"chunk {chunk} has no modules"
  for input in inputs do
    unless input.chunk == chunk do throw "internal candidate chunk mismatch"
    unless input.program.body == first.program.body do
      throw s!"chunk {chunk} inputs do not share one source program"
    unless input.sourceSha256 == first.sourceSha256 do
      throw s!"chunk {chunk} inputs disagree on sourceSha256"
    unless input.importOrder == first.importOrder do
      throw s!"chunk {chunk} inputs disagree on importOrder"
  let context ← sourceContext first.program
  let mut contexts := #[]
  let mut drafts := #[]
  let mut pins := #[]
  for input in inputs do
    contexts := contexts.push context
    pins := pins ++ (← pinCandidates context input)
    for (sourceMatch, selectorIndex) in input.spec.sourceMatches.zipIdx do
      match ← makeDraft context input selectorIndex sourceMatch budget with
      | some draft => drafts := drafts.push draft
      | none => pure ()
  let exports := generatedExports drafts pins
  let entities := classifyReferences drafts pins exports contexts inputs
  let modules := inputs.map fun input => {
    path := input.path
    imports := input.spec.imports
    annotations := input.spec.annotations
    comment := input.spec.comment
    note := input.spec.note
  }
  return {
    chunk
    sourceIndex := context.index
    entities
    pins
    sourceSha256 := first.sourceSha256
    importOrder := first.importOrder
    modules
  }

/-- Build candidate rows grouped by source chunk. Callers provide one original
unsplit program per chunk (repeated in that chunk's module inputs); alignment
positions and source-unit ordinals therefore share the same AST. -/
def generate (inputs : Array ModuleProgram) (budget := 100000) : Except String (Array ChunkCandidates) := do
  let chunks := stableUnique (inputs.map (·.chunk))
  chunks.mapM fun chunk => do
    let sameChunk := inputs.filter (·.chunk == chunk)
    let sorted := sameChunk.toList.mergeSort fun a b => a.path ≤ b.path
    generateChunk chunk sorted.toArray budget

end EsmSplit.Approaches.Operations.SelectorCandidates
