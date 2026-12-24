module

public import Checker.Selector.Spec
public import Selector.Align
public import Selector.Alpha
public import Selector.Globals
public import Selector.Match
public import Selector.Project
public import Selector.Resolution
public import Selector.Source
public import Selector.Deferred
public import NativeJs.Parser
public import EsmSplit.Lower

public section

/-!
# Selector candidate projection

This is the pre-resolution adapter from authored source matches and a parsed
chunk program to candidate rows. It preserves every top-level alignment and
the original source-unit mapping. Nested list matching remains greedy, as in
the Rust matcher. Binding-anchor predicates are left as stable empty-row
placeholders and replayed by `settleCandidates` when their named exports settle.
-/

namespace Debundle.Checker.SelectorCandidates

open ESTree
open Debundle.Checker.AuthoredSpec

inductive SelectorKind where
  | memberBinding
  | sourceMatch
  | claimStatement
  | throughMatch
  deriving Repr, BEq, Inhabited

structure Target where
  exportName : String
  /-- Template-local name for source-match targets; absent for anonymous claims. -/
  binding : Option String := none
  deriving Repr, BEq, Inhabited

structure Identity where
  chunk : String
  /-- Authored spelling retained in Rust-compatible selector diagnostics. -/
  modulePath : String
  /-- Canonical identity used to classify references and construct placement. -/
  canonicalModulePath : String
  kind : SelectorKind
  selectorIndex : Nat
  /-- Index among this module's anonymous claims, matching Rust `EntityName`. -/
  anonymousStatementIndex : Option Nat := none
  groupIndex : Nat
  selectorPreview : String
  targets : Array Target
  note : Option String := none
  comment : Option String := none
  deriving Repr, Inhabited

/-- Explicit local template declarations paired with their source identities. -/
structure ExportGuard where
  pairs : List (String × String) := []
  publicNames : Std.HashSet String := {}
  deriving Inhabited

/-- Replay context for a source-match whose AST_CONTAINS_BINDING anchor has not
settled yet. Keeping the projected pattern and template here lets resolution
re-run the original matcher after the named binding becomes concrete. -/
structure DeferredReplay where
  anchors : Array String
  exports : ExportGuard := {}
  template : Program
  pattern : Selector.Match.Pattern
  targets : Array Target
  freeNames : Array String
  mode : Selector.Alpha.Mode
  budget : Nat
  useIndex : Bool := true
  claim : Bool
  deriving Inhabited

structure Candidate where
  identity : Identity
  entity : Selector.Resolution.Entity
  /-- Ambiguous cross-module names are retained for the caller's diagnostic path. -/
  ambiguousReferences : Array (String × Array String) := #[]
  /-- The exact selector data needed to replay predicates that await an anchor. -/
  deferred : Option DeferredReplay := none
  deriving Inhabited

structure PinnedMember where
  chunk : String
  modulePath : String
  canonicalModulePath : String
  memberIndex : Nat
  exportName : String
  binding : String
  requestedKind : Option BindingKind
  place : Option Selector.Resolution.Place
  deriving Repr, Inhabited

structure ModuleSpec where
  /-- Authored spelling of the logical module path. -/
  path : String
  /-- Canonical path from the spec reader, when available. -/
  canonicalPath : Option String := none
  spec : Module
  sourceExports : List (String × String) := []
  deriving Inhabited

/-- One parsed source program per chunk, shared by every logical module in it.
Keeping the AST at this level makes it impossible for module inputs to silently
disagree about the source being matched. -/
structure ChunkProgram where
  chunk : String
  program : Program
  modules : Array ModuleSpec
  sourceSha256 : Option String := none
  importOrder : Array String := #[]
  chunkImports : Option (Array DeclaredImport) := none
  mode : UnassignedMode := .inlineInEntry
  deriving Inhabited

structure ModuleMetadata where
  path : String
  canonicalPath : String
  imports : Option (Array DeclaredImport)
  annotations : Yaml
  comment : Option String
  note : Option String
  deriving Repr, Inhabited

inductive UnitKind where
  | import_
  | variable
  | function_
  | class_
  | other
  deriving Repr, BEq, Inhabited

structure UnitInfo where
  statement : Selector.Source.StatementIndex
  kind : UnitKind
  deriving Repr, BEq, Inhabited

/-- Index structural selector features directly; pretty-printing them allocates
formatting documents for every node in both the source and the pattern. -/
inductive Feature where
  | category (value : Selector.Match.Category)
  | node (category : Selector.Match.Category) (kind : String) (labels : List String)
  | literal (value : Selector.Match.Literal)
  | role (value : Selector.Match.IdentifierRole)
  | reference (name : String)
  | literalIdentifier (name : String)
  | stringLiteral
  deriving BEq, Hashable

private partial def addSubjectFeatures (subject : Selector.Match.Subject)
    (features : Std.HashSet Feature) : Std.HashSet Feature := Id.run do
  let mut result := features.insert (.category subject.category)
  match subject with
  | .literal literal =>
    result := result.insert (.literal literal)
    match literal with
    | .string _ =>
      result := result.insert .stringLiteral
    | .templateQuasi _ => pure ()
    | _ => pure ()
  | .identifier role name _ =>
    result := result.insert (.role role)
    match role with
    | .reference => result := result.insert (.reference name)
    | .literal => result := result.insert (.literalIdentifier name)
    | .binding => pure ()
  | .node category kind labels children =>
    result := result.insert (.node category kind labels)
    for child in children do result := addSubjectFeatures child result
  return result

private partial def addPatternFeatures (pattern : Selector.Match.Pattern)
    (features : Std.HashSet Feature) : Std.HashSet Feature := Id.run do
  let mut result := features
  match pattern with
  | .any category => result := result.insert (.category category)
  | .literal literal => result := result.insert (.literal literal)
  | .containsString _ => result := result.insert (.category .expression)
  | .containsBinding category .. => result := result.insert (.category category)
  | .listContainsBinding .. => result := result.insert (.category .other)
  | .containsBindingPending .. | .listContainsBindingPending .. => pure ()
  | .stringRegex _ => result := result.insert .stringLiteral
  | .identifier role name =>
    result := result.insert (.role role)
    if role == .literal then result := result.insert (.literalIdentifier name)
  | .node category kind labels _ _ _ children =>
    result := result.insert (.node category kind labels)
    for part in children do
      match part with
      | .gap => pure ()
      | .item inner | .floating inner => result := addPatternFeatures inner result
  return result

structure SubjectPositionIndex where
  byFeature : Std.HashMap Feature (Array Nat) := {}
  allPositions : Array Nat := #[]
  deriving Inhabited

private def pushPostings (postings : Std.HashMap Feature (Array Nat))
    (features : List Feature) (position : Nat) : Std.HashMap Feature (Array Nat) := Id.run do
  let mut postings := postings
  for feature in features do
    -- Let push reuse the array. A separate lookup keeps it live in the map
    -- and copies the entire posting list for each occurrence of a common feature.
    postings := postings.alter feature fun previous => some ((previous.getD #[]).push position)
  return postings

private def candidatePositions (index : SubjectPositionIndex)
    (pattern : Selector.Match.Pattern) : Array Nat := Id.run do
  let features := addPatternFeatures pattern ({} : Std.HashSet Feature)
  let mut best : Option (Array Nat) := none
  for feature in features.toList do
    let positions := index.byFeature.getD feature #[]
    if best.isNone || positions.size < best.get!.size then best := some positions
  return best.getD index.allPositions

structure SourceContext where
  index : Selector.Source.Index
  units : Array UnitInfo
  subjects : Array Selector.Match.Subject
  unitSubjects : Array Selector.Match.Subject
  unitsByStatement : Array (Array Selector.Source.SourceUnitOrdinal)
  subjectPositions : SubjectPositionIndex
  unitSubjectPositions : SubjectPositionIndex
  deriving Inhabited

structure ChunkCandidates where
  chunk : String
  program : Program
  context : SourceContext
  exports : Selector.Resolution.ExportIndex
  entities : Array Candidate
  pins : Array PinnedMember
  sourceSha256 : Option String
  importOrder : Array String
  chunkImports : Option (Array DeclaredImport)
  mode : UnassignedMode
  modules : Array ModuleMetadata
  deriving Inhabited

def ChunkCandidates.sourceIndex (c : ChunkCandidates) := c.context.index

structure Draft where
  identity : Identity
  entity : Selector.Resolution.Entity
  freeNames : Array String
  deferred : Option DeferredReplay := none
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
  let mut unitsByStatement := Array.replicate program.body.size (#[] : Array Selector.Source.SourceUnitOrdinal)
  let mut statementPostings := {}
  let mut unitPostings := {}
  for (topLevel, statement) in program.body.zipIdx do
    let statementIndex : Selector.Source.StatementIndex := ⟨statement⟩
    let projected ← (Selector.Project.subject topLevel).mapError fun why =>
      s!"top-level item {statement}: {why}"
    let features := (addSubjectFeatures projected {}).toList
    subjects := subjects.push projected
    statementPostings := pushPostings statementPostings features statement
    let pieces := index.byStatement[statement]!
    for piece in pieces do
      let ordinal := units.size
      units := units.push { statement := statementIndex, kind := kindOf piece }
      unitsByStatement := unitsByStatement.set! statement
        ((unitsByStatement[statement]?.getD #[]).push ⟨ordinal⟩)
      -- A singleton from the source decomposition is the unchanged statement.
      -- Its position in the unit index can still differ from its statement position.
      if pieces.size == 1 then
        unitSubjects := unitSubjects.push projected
        unitPostings := pushPostings unitPostings features ordinal
      else
        let pieceSubject ← (Selector.Project.subject piece).mapError fun why =>
          s!"source unit at top-level item {statement}: {why}"
        unitSubjects := unitSubjects.push pieceSubject
        unitPostings := pushPostings unitPostings (addSubjectFeatures pieceSubject {}).toList ordinal
  return {
    index
    units
    subjects
    unitSubjects
    unitsByStatement
    subjectPositions := { byFeature := statementPostings, allPositions := subjects.mapIdx fun i _ => i }
    unitSubjectPositions := { byFeature := unitPostings, allPositions := unitSubjects.mapIdx fun i _ => i }
  }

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

private def isGap : Selector.Align.Part α → Bool
  | .gap => true
  | _ => false

private def normalizeParts (parts : Array (Selector.Align.Part α)) : Array (Selector.Align.Part α) := Id.run do
  let mut out : Array (Selector.Align.Part α) := #[.gap]
  for part in parts do
    match part with
    | .gap =>
      if !(out.back?.map isGap |>.getD false) then
        out := out.push .gap
    | _ => out := out.push part
  if !(out.back?.map isGap |>.getD false) then
    out := out.push .gap
  return out

private def bindingInRoot (state : Selector.Alpha.State) (name : String) : Option String := do
  let frame ← state.frames.reverse.find? fun frame => frame.kind == .function_
  frame.pairs.lookup name

private def firstDeclaration (index : Selector.Source.Index) (name : String) : Option Selector.Source.SourceUnitOrdinal :=
  (index.declarations.getD name #[])[0]?

private def freeTargetBinding (state : Selector.Alpha.State) (name : String) : Option String :=
  (Selector.Alpha.freeBindings state).lookup name

private def targetPlace (context : SourceContext) (state : Selector.Alpha.State)
    (target : Target) : Option Selector.Resolution.Place := do
  let localName ← target.binding
  let binding ← bindingInRoot state localName <|> freeTargetBinding state localName
  let unit ← firstDeclaration context.index binding
  return { unit, binding := some binding }

/-- Check the aligned source, since even a bare `STMT` can match a declaration.
The trailing gap added by normalization has no position of its own. -/
private def claimUnit (context : SourceContext) (positions : Array (Option Nat)) (throughLeading : Bool := false) :
    Except String Selector.Source.SourceUnitOrdinal := do
  let some (some statement) := positions.pop.back? |
    throw (if throughLeading then "through_match alignment omitted its final statement"
      else "claim_statement alignment omitted its target statement")
  let invalid := s!"claim_statement requires one anonymous statement at index {statement}. Use bindings for declarations."
  let units := context.unitsByStatement[statement]?.getD #[]
  let nodes := context.index.byStatement[statement]?.getD #[]
  if throughLeading then
    if let some unit := units.back? then
      if nodes.size == units.size then return unit
    throw s!"through_match requires a source unit at its final matched statement {statement} (found {units.size} source units and {nodes.size} split nodes)"
  else
    unless units.size == 1 && nodes.size == 1 do throw invalid
    let unit := units[0]!
    let node := nodes[0]!
    unless Selector.Source.isAnonymousStatement node do throw invalid
    return unit
  throw invalid

private def oneDeclaratorTemplate (template : Program) (parts : Array (Selector.Align.Part Selector.Match.Pattern))
    (targets : Array Target) : Bool := Id.run do
  if template.body.size != 1 || parts.size != 1 || targets.isEmpty then return false
  let .item _ := parts[0]! | return false
  -- Both forms split into source units. Keep the export wrapper in the
  -- pattern so matching still distinguishes exported and local declarations.
  match template.body[0]!.item with
  | .statement (.declaration (.variable declaration))
  | .exportNamed { declaration := some (.variable declaration), .. } =>
    return declaration.declarations.size == 1
  | _ => return false

/-- Retain the first occurrence of each full row, including free names
which may still distinguish otherwise identical places during narrowing. -/
private structure Matches where
  rows : Array Selector.Resolution.Row := #[]
  seen : Std.HashSet Selector.Resolution.Row := {}

private def appendMatch (context : SourceContext) (targets : Array Target) (exports : ExportGuard)
    (state : Selector.Alpha.State) (acc : Matches)
    (claim : Option Selector.Source.SourceUnitOrdinal := none) : Except String Matches := do
  for (name, binding) in exports.pairs do
    if bindingInRoot state name != some binding then return acc
  let some places := (match claim with
    | some unit => some #[({ unit, binding := none } : Selector.Resolution.Place)]
    | none => targets.mapM (targetPlace context state)) | return acc
  if !exports.pairs.isEmpty then
    for place in places do
      if let some binding := place.binding then
        if exports.publicNames.contains binding then
          throw s!"projected binding {binding} is public; select it by export"
  let free := (Selector.Alpha.freeBindings state).filter fun (name, _) =>
    !(targets.any fun target => target.binding == some name)
  let row : Selector.Resolution.Row := { places, free }
  if acc.seen.contains row then return acc
  return ⟨acc.rows.push row, acc.seen.insert row⟩

private def checkedPatterns (parts : Array (Selector.Align.Part Selector.Match.Pattern)) :
    Except String Unit := do
  for part in parts do
    match part with
    | .gap => pure ()
    | .item pattern | .floating pattern => Selector.Match.checkAnchors pattern

private def positionsForParts (index : SubjectPositionIndex)
    (parts : Array (Selector.Align.Part Selector.Match.Pattern)) : Array (Array Nat) :=
  parts.map fun part => match part with
    | .gap => #[]
    | .item pattern | .floating pattern => candidatePositions index pattern

private def makeRows (context : SourceContext) (template : Program) (targets : Array Target)
    (freeNames : Array String) (patternParts : Array (Selector.Align.Part Selector.Match.Pattern))
    (mode : Selector.Alpha.Mode) (budget : Nat) (claim useIndex throughLeading : Bool)
    (exports : ExportGuard) : Except String (Array Selector.Resolution.Row) := do
  checkedPatterns patternParts
  -- Both declarator paths reuse the checked item. Window normalization only
  -- changes gaps, so alignment also receives exactly the checked patterns.
  let matchItem := fun pattern subject state => Selector.Match.matchTreeUnchecked pattern subject mode state
  let mut rows : Matches := {}
  let mut initial : Selector.Alpha.State := {}
  initial := { initial with free := freeNames.toList }
  if !claim && oneDeclaratorTemplate template patternParts targets then
    let .item itemPattern := patternParts[0]! | throw "single-declarator selector pattern is not an item"
    let matchingStatements := if useIndex then candidatePositions context.subjectPositions itemPattern
      else context.subjects.mapIdx fun position _ => position
    let matchingUnitOrdinals := if useIndex then candidatePositions context.unitSubjectPositions itemPattern
      else context.unitSubjects.mapIdx fun position _ => position
    let matchingStatements := Std.HashSet.ofList <| matchingStatements.toList.map (Selector.Source.StatementIndex.mk ·)
    let mut matchingUnitsByStatement : Std.HashMap Selector.Source.StatementIndex
      (Array Selector.Source.SourceUnitOrdinal) := {}
    for ordinal in matchingUnitOrdinals do
      let sourceUnitOrdinal : Selector.Source.SourceUnitOrdinal := ⟨ordinal⟩
      let some unit := context.units[sourceUnitOrdinal.value]? | continue
      if (context.unitsByStatement[Selector.Source.StatementIndex.toNat unit.statement]?.getD #[]).size > 1 then
        matchingUnitsByStatement := matchingUnitsByStatement.insert unit.statement
          ((matchingUnitsByStatement.getD unit.statement #[]).push sourceUnitOrdinal)
    let mut candidateStatements : Std.HashSet Selector.Source.StatementIndex := matchingStatements
    for statement in matchingUnitsByStatement.toList.map Prod.fst do
      candidateStatements := candidateStatements.insert statement
    let sortedCandidateStatements := candidateStatements.toArray.toList.mergeSort
      (fun left right => Selector.Source.StatementIndex.toNat left ≤ Selector.Source.StatementIndex.toNat right) |>.toArray
    let mut work := 0
    for statement in sortedCandidateStatements do
      let statementNat := Selector.Source.StatementIndex.toNat statement
      let statementUnits := context.unitsByStatement[statementNat]?.getD #[]
      let isSplit := statementUnits.size > 1
      if !isSplit then
        unless matchingStatements.contains statement do continue
        if work >= budget then throw "selector single-declarator match budget exhausted"
        work := work + 1
        match ← matchItem itemPattern context.subjects[statementNat]! initial with
        | none => pure ()
        | some state => rows ← appendMatch context targets exports state rows
      else
        for ordinal in matchingUnitsByStatement.getD statement #[] do
          if work >= budget then throw "selector single-declarator match budget exhausted"
          work := work + 1
          match ← matchItem itemPattern context.unitSubjects[Selector.Source.SourceUnitOrdinal.toNat ordinal]! initial with
          | none => pure ()
          | some state => rows ← appendMatch context targets exports state rows
  else
    let normalized := normalizeParts patternParts
    let alignments ← if useIndex then
      Selector.Align.alignAllIndexedM (positionsForParts context.subjectPositions normalized)
        matchItem normalized context.subjects initial budget
        "selector top-level alignment budget exhausted"
    else
      Selector.Align.alignAllM matchItem normalized context.subjects initial budget
        "selector top-level alignment budget exhausted"
    for alignment in alignments do
      let unit ← if claim then some <$> claimUnit context alignment.positions throughLeading else pure none
      rows ← appendMatch context targets exports alignment.state rows unit
  return rows.rows

/-- A trailing local export list constrains identity, not statement position.
Handle it before pattern projection, which erases export specifiers. -/
private def exportGuard (template : Program) (source : List (String × String)) (claim : Bool) :
    Except String (Program × ExportGuard) := do
  for (node, i) in template.body.zipIdx do
    match node.item with
    | .exportAll _ => throw "re-export in selector template"
    | .exportNamed d =>
      if d.source.isSome then throw "re-export in selector template"
      if d.declaration.isSome then continue
      if claim || i + 1 != template.body.size || d.specifiers.isEmpty then
        throw "expected a nonempty trailing local export list in a bindings selector"
      let body := template.body.pop
      let declared := body.toList.flatMap fun n => Lower.topDefs n.item
      let mut pairs := []
      for spec in d.specifiers do
        let .identifier id := spec.local_ | throw "expected local identifier in export constraint"
        unless declared.contains id.name do throw s!"export constraint requires a declaration of {id.name}"
        let pub := Lower.specName spec.exported
        let some binding := source.lookup pub | throw s!"missing public export {repr pub}"
        if pairs.any (fun (x, y) => x == id.name || y == binding) then
          throw s!"conflicting export constraints for {id.name} as {pub}"
        pairs := (id.name, binding) :: pairs
      return ({ template with body }, { pairs, publicNames := Std.HashSet.ofList (source.map Prod.snd) })
    | _ => pure ()
  return (template, {})

private def makeDraft (chunk : String) (context : SourceContext) (module : ModuleSpec)
    (selectorIndex : Nat) (sourceMatch : SourceMatch) (budget : Nat) (useIndex : Bool)
    (throughLeading : Bool := false) : Except String (Option Draft) := do
  let where_ := if throughLeading then s!"{module.path}: through_match"
    else s!"{module.path}: source_matches[{selectorIndex}]"
  let claimStatement := match sourceMatch.kind with
    | .bindings _ => false
    | .claimStatement .. => true
  let template ← (NativeJs.parse sourceMatch.matchSource
    (allowUninitializedDeclarator := Selector.Project.allowsUninitializedDeclarator)).mapError (fun why =>
    s!"{where_} match parse: {why}")
  let (template, exports) ← (exportGuard template module.sourceExports claimStatement).mapError fun why =>
    s!"{where_} {why}"
  if claimStatement && !throughLeading && template.body.size > 1 &&
      !(Lower.topDefs template.body[template.body.size - 1]!.item).isEmpty then
    throw s!"{where_} anonymous claim ends in a binding declaration"
  let pattern ← (Selector.Project.patternWindow template.body).mapError (fun why =>
    s!"{where_} projection: {why}")
  let parts ← patternParts pattern
  if parts.isEmpty then throw s!"{where_} has an empty match window"
  if claimStatement then
    -- Only normalization may add the trailing search gap that claimUnit skips.
    unless parts.back? matches some (.item _) do
      throw s!"{where_}: claim_statement requires a fixed final statement"
  -- Rust collects template free identifiers in a sorted set. Preserve that
  -- order in diagnostics as well as reference classification.
  let freeNames := (patternFreeNames pattern).toList.mergeSort (· ≤ ·) |>.toArray
  let targets ← match sourceMatch.kind with
    | .claimStatement .. => pure #[]
    | .bindings bindings => bindings.toArray.mapM fun binding => do
      let (localName, exportName) := match binding with
        | .local name => (name, name)
        | .detailed localName name => (localName, name.getD localName)
      pure ({ exportName, binding := some localName } : Target)
  for target in targets do
    if (targets.filter (·.binding == target.binding)).size > 1 then
      throw s!"{where_} repeats target {target.binding.getD ""}"
  let referenceNames := freeNames.filter fun name => !(targets.any fun target => target.binding == some name)
  let mode := Selector.Alpha.Mode.alpha
  let anchors := Selector.Project.bindingAnchors pattern
  let deferred := if anchors.isEmpty then none else some {
    anchors
    exports
    template
    pattern
    targets
    freeNames
    mode
    budget
    useIndex
    claim := claimStatement
  }
  let rows ← if anchors.isEmpty then
    makeRows context template targets freeNames parts mode budget claimStatement useIndex throughLeading exports
  else pure #[]
  let targets := if claimStatement then
    #[{ exportName := String.singleton '\u0000' ++ s!"claim:{chunk}:{module.path}:{selectorIndex}", binding := none }]
  else targets
  let anonymousStatementIndex := if claimStatement then
    some (((module.spec.sourceMatches.take selectorIndex).filter fun sourceMatch =>
      match sourceMatch.kind with
      | .bindings .. => false
      | .claimStatement .. => true).size)
  else none
  let kind := if throughLeading then .throughMatch else if claimStatement then .claimStatement else .sourceMatch
  let identity : Identity := {
    chunk
    modulePath := module.path
    canonicalModulePath := module.canonicalPath.getD module.path
    kind
    selectorIndex
    anonymousStatementIndex
    groupIndex := selectorIndex
    selectorPreview := sourceMatch.matchSource
    targets
    note := sourceMatch.note
    comment := match sourceMatch.kind with
      | .bindings _ => none
      | .claimStatement comment => comment
  }
  let entity : Selector.Resolution.Entity := {
    exports := targets.map (·.exportName)
    rows
  }
  return some { identity, entity, freeNames := referenceNames, deferred }

private def pinPlace (context : SourceContext) (name : String) (requestedKind : Option BindingKind) : Option Selector.Resolution.Place := Id.run do
  let some declarationUnits := context.index.declarations.get? name | return none
  let kindMatches := fun unit => match context.units[Selector.Source.SourceUnitOrdinal.toNat unit]? with
    | none => false
    | some info =>
      match requestedKind with
      | none => info.kind != .import_
      | some .variable_declarator => info.kind == .variable
      | some .function_declaration => info.kind == .function_
      | some .class_declaration => info.kind == .class_
      | some .import_specifier => false
  let hasMatch := declarationUnits.any kindMatches
  if !hasMatch then return none
  let some unit := declarationUnits[0]? | return none
  return some { unit, binding := some name }

private def pinCandidates (chunk : String) (context : SourceContext)
    (module : ModuleSpec) : Except String (Array PinnedMember) := do
  let mut pins := #[]
  for (member, memberIndex) in module.spec.members.zipIdx do
    let binding := member.binding
    if binding.byExport then throw s!"{module.path}: unresolved public export {repr binding.name}"
    let place := if binding.kind == some .import_specifier then
      (context.index.imports.get? binding.name).map fun unit => { unit, binding := some binding.name }
    else pinPlace context binding.name binding.kind
    pins := pins.push {
      chunk
      modulePath := module.path
      canonicalModulePath := module.canonicalPath.getD module.path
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
          module := draft.identity.canonicalModulePath
          referent := .projected entityIndex position
        }
  for pin in pins do
    result := result.push {
      name := pin.exportName
      module := pin.canonicalModulePath
      referent := .fixed pin.binding
    }
  return result

private def classifyReferences (drafts : Array Draft)
    (exportIndex : Selector.Resolution.ExportIndex) (context : SourceContext) : Array Candidate := Id.run do
  let globalSet := Std.HashSet.ofList Selector.Globals.names.toList
  let shadowed := context.index.shadowed
  let mut result := #[]
  for (draft, entityIndex) in drafts.zipIdx do
    let mut references := #[]
    let mut globals := #[]
    let mut ambiguous := #[]
    for name in draft.freeNames do
      match Selector.Resolution.classifyIndexed name draft.identity.canonicalModulePath exportIndex
          globalSet shadowed with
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
    result := result.push {
      identity := draft.identity
      entity
      ambiguousReferences := ambiguous
      deferred := draft.deferred
    }
  return result

/-- Reclassification may add name pins, never edit structural selectors. -/
abbrev ExtraPins := Std.HashMap String (List Member)

def withPins (modules : Array ModuleSpec) (extra : ExtraPins) : Array ModuleSpec :=
  if extra.isEmpty then modules else modules.map fun m =>
    let additions := (extra.getD (m.canonicalPath.getD m.path) []).reverse.toArray
    { m with spec := { m.spec with members := m.spec.members ++ additions } }

structure PreparedChunk where
  input : ChunkProgram
  context : SourceContext
  drafts : Array Draft

def prepareChunk (input : ChunkProgram) (budget := 100000) (useIndex := true) :
    Except String PreparedChunk := do
  let sorted := input.modules.toList.mergeSort fun a b => a.path ≤ b.path
  let input := { input with modules := sorted.toArray }
  if input.modules.isEmpty && input.chunkImports.isNone && input.mode.isInline then
    throw s!"chunk {input.chunk} has no modules"
  let input ← do
    let modules ← input.modules.mapM fun module => do
      let canonicalPath ← canonicalModulePath (module.canonicalPath.getD module.path)
      pure { module with canonicalPath := some canonicalPath }
    let importOrder ← input.importOrder.mapM canonicalModulePath
    pure { input with modules, importOrder }
  let mut paths : Std.HashSet (Option String) := {}
  for module in input.modules do
    if paths.contains module.canonicalPath then
      throw s!"chunk {input.chunk} repeats logical module path {module.path}"
    paths := paths.insert module.canonicalPath
  let context ← sourceContext input.program
  let mut drafts := #[]
  for module in input.modules do
    for (sourceMatch, selectorIndex) in module.spec.sourceMatches.zipIdx do
      match ← makeDraft input.chunk context module selectorIndex sourceMatch budget useIndex with
      | some draft => drafts := drafts.push draft
      | none => pure ()
    if let some throughMatch := module.spec.throughMatch then
      let selectorIndex := module.spec.sourceMatches.size
      let sourceMatch : SourceMatch := {
        matchSource := throughMatch
        kind := .claimStatement none
      }
      match ← makeDraft input.chunk context module selectorIndex sourceMatch budget useIndex true with
      | some draft => drafts := drafts.push draft
      | none => throw s!"{module.path}: through_match did not produce a structural source candidate"
  return ⟨input, context, drafts⟩

def PreparedChunk.classify (prepared : PreparedChunk) (extra : ExtraPins := {}) :
    Except String ChunkCandidates := do
  let ⟨input, context, drafts⟩ := prepared
  let mut pins := #[]
  for module in withPins input.modules extra do
    pins := pins ++ (← pinCandidates input.chunk context module)
  let exports := Selector.Resolution.ExportIndex.of (generatedExports drafts pins)
  let entities := classifyReferences drafts exports context
  let modules := input.modules.map fun module => {
    path := module.path
    canonicalPath := module.canonicalPath.getD module.path
    imports := module.spec.imports
    annotations := module.spec.annotations
    comment := module.spec.comment
    note := module.spec.note
  }
  return {
    chunk := input.chunk
    program := input.program
    context
    exports
    entities
    pins
    sourceSha256 := input.sourceSha256
    importOrder := input.importOrder
    chunkImports := input.chunkImports
    mode := input.mode
    modules
  }

/-- Build candidate rows for each chunk. Each input owns one original parsed
program and all logical module specs that refer to that source. -/
def generate (inputs : Array ChunkProgram) (budget := 100000) (useIndex := true) :
    Except String (Array ChunkCandidates) := do
  let mut chunks : Std.HashSet String := {}
  for input in inputs do
    if chunks.contains input.chunk then
      throw s!"duplicate chunk program {input.chunk}"
    chunks := chunks.insert input.chunk
  inputs.mapM fun input => do
    (← prepareChunk input budget useIndex).classify

/-- Resolve ordinary candidates, then replay guarded candidates as their named
anchors settle. The source program is retained by `ChunkCandidates`, so replay
uses the exact AST and selector context from candidate generation. -/
def settleWithEntities (chunk : ChunkCandidates) :
    Except String (Array Selector.Resolution.Entity × Array Selector.Resolution.Result) := do
  let deferred := chunk.entities.zipIdx.filterMap fun (candidate, entityIndex) =>
    candidate.deferred.map fun replay => ⟨entityIndex, replay.anchors⟩
  let exportIndex := chunk.exports
  let globalSet := Std.HashSet.ofList Selector.Globals.names.toList
  let shadowed := chunk.sourceIndex.shadowed
  let resolveAnchor (entityIndex : Nat) (anchor : String) : Selector.Resolution.Referent := Id.run do
    let some candidate := chunk.entities[entityIndex]? | return .unprojected
    match Selector.Resolution.classifyIndexed anchor candidate.identity.canonicalModulePath exportIndex
        globalSet shadowed with
    | .reference exported =>
      if let .projected target _ := exported.referent then
        if target == entityIndex then return .unprojected
      return exported.referent
    | .global => return .fixed anchor
    | .ambiguous _ | .wildcard => return .unprojected
  let replay := fun entityIndex bindings => do
    let context := chunk.context
    let candidate ← match chunk.entities[entityIndex]? with
      | some candidate => pure candidate
      | none => throw s!"deferred selector entity index {entityIndex} is missing"
    let data ← match candidate.deferred with
      | some data => pure data
      | none => throw s!"selector entity {entityIndex} was replayed without deferred context"
    let boundPattern ← Selector.Project.bindAnchors data.pattern bindings
    let parts ← patternParts boundPattern
    makeRows context data.template data.targets data.freeNames parts data.mode data.budget
      data.claim data.useIndex (candidate.identity.kind == .throughMatch) data.exports
  Selector.Deferred.settleWithEntities (chunk.entities.map (·.entity)) deferred resolveAnchor replay

def settleCandidates (chunk : ChunkCandidates) : Except String (Array Selector.Resolution.Result) :=
  (settleWithEntities chunk).map Prod.snd

/-- Differential audit for the conservative subject index. Compare both the
candidate rows and the settled results, including deferred anchor replays. This
is intended for tests and corpus audits; normal resolution should call
`generate` once with its default indexed path. -/
def assertIndexEquivalent (inputs : Array ChunkProgram) (budget := 100000) : Except String Unit := do
  let indexed ← generate inputs budget true
  let exhaustive ← generate inputs budget false
  unless indexed.size == exhaustive.size do
    throw "indexed candidate generation returned a different chunk count"
  for (indexedChunk, exhaustiveChunk) in indexed.zip exhaustive do
    if indexedChunk.chunk != exhaustiveChunk.chunk then
      throw s!"indexed candidate generation changed chunk order at {indexedChunk.chunk}"
    if indexedChunk.entities.map (·.entity) != exhaustiveChunk.entities.map (·.entity) then
      throw s!"indexed candidate rows differ from exhaustive matching in chunk {indexedChunk.chunk}"
    let indexedSettled ← settleCandidates indexedChunk
    let exhaustiveSettled ← settleCandidates exhaustiveChunk
    let sameResult := fun left right => match left, right with
      | .ok a, .ok b => a == b
      | .error a, .error b => a == b
      | _, _ => false
    if indexedSettled.size != exhaustiveSettled.size ||
        !(indexedSettled.zip exhaustiveSettled).all (fun (a, b) => sameResult a b) then
      throw s!"indexed settled candidates differ from exhaustive matching in chunk {indexedChunk.chunk}"

end Debundle.Checker.SelectorCandidates

end
