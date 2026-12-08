import EsmSplit.CoreJS.DeploymentPlacement
import EsmSplit.CoreJS.EntryExports
import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.FromESTree
import EsmSplit.CoreJS.LinkedDeployment
import EsmSplit.CoreJS.ModuleInput
import EsmSplit.CoreJS.ModuleLocation
import EsmSplit.CoreJS.OpaqueInput
import EsmSplit.CoreJS.StructuralRefusal
import EsmSplit.ESTree.Map
import EsmSplit.ESTreeUnits
import EsmSplit.Lower
import EsmSplit.LocalExportUnit
import EsmSplit.ModulePath
import EsmSplit.Plan

/-! Lower the original and emitted module trees, with shared, unchanged
providers. The parser's AST, scope annotations and literals are frontend premises.
Placement gives emitted units their original identities; the actual module syntax
gives both programs their bodies and links. -/

namespace CoreJS.LinkedInput

open CoreJS.LinkedBehavior

private def loweringRefusal (error : LoweringError) : StructuralRefusal :=
  .concreteLowering error
/-- Reparsing can change offsets, literal spellings, and local binder indices. A module
binding marked `T` can become an import marked `V`. The linker checks its actual cell.
A tag observes segment spellings, so a tagged template keeps its raw text. Ill-formed cooked text may lose
UTF-16 code units in Lean's JSON decoder, so with `keepMalformedTemplateRaw` opaque readback keeps its spelling too.
With `importer`, the unit's module path, each relative `import()` specifier is the module path it requests: a
moved unit keeps its requests although its specifiers change. -/
private def unitSyntax (item : ESTree.ModuleItem) (keepMalformedTemplateRaw := false)
    (importer : Option String := none) : ESTree.ModuleItem :=
  Id.run <| ESTree.Map.moduleItem {
    span := fun _ => none
    importSpecifier := fun l =>
      match importer.bind (ModuleInput.literalImportTarget · (.importCall (.literal l) none)) with
      | some target => { key := some ("s:" ++ target), value := some (.string target) }
      | none => l
    identifier := fun id =>
      { id with binder := none, binding := if id.binding == some .imported then some .module else id.binding }
    literal := fun l => { l with raw := none }
    templateElement := fun tagged t =>
      if tagged || (keepMalformedTemplateRaw && !t.cookedWellFormed) then t else { t with raw := "" }
    function := fun f => pure { f with site := none }
    taggedQuasi := fun q => pure { q with templateBinding := none } } item

/-- One tagged template call site: its original unit ordinal and lexical position
in that unit. Both survive a move, so a moved site keeps its binding. -/
structure TemplateSite where
  unit : Nat
  part : Nat
  quasis : Array ESTree.TemplateElement

def TemplateSite.binding (site : TemplateSite) :=
  s!":template:{site.unit}:{site.part}"

private structure Numbering where
  callable : Nat := 1
  templates : Array TemplateSite := #[]

/-- One top-level source slot in the linked decoder's trace. Non-executable
items remain explicit omitted slots so indexed-source coverage can refuse
them without shifting later source ordinals. -/
inductive SourceItem where
  | executable (ordinal : Nat) (statement : Stmt)
  | localExport (row : EsmSplit.LocalExportUnit)
  | omitted (ordinal : Nat)

def SourceItem.ordinal : SourceItem → Nat
  | .executable ordinal _ => ordinal
  | .localExport row => row.ordinal
  | .omitted ordinal => ordinal

def SourceItem.executable? : SourceItem → Option (Nat × Stmt)
  | .executable ordinal statement => some (ordinal, statement)
  | .localExport _ | .omitted _ => none

def SourceItem.localExport? : SourceItem → Option EsmSplit.LocalExportUnit
  | .executable _ _ | .omitted _ => none
  | .localExport row => some row

def SourceItem.omitted? : SourceItem → Option Nat
  | .omitted ordinal => some ordinal
  | .executable _ _ | .localExport _ => none

private theorem perm_cons_append_rotate (item : Nat) :
    ∀ (front back : List Nat), List.Perm (item :: (front ++ back)) (front ++ item :: back)
  | [], _ => by simp
  | head :: tail, back => by
    simp only [List.cons_append]
    exact
      (List.Perm.swap item head (tail ++ back)).symm.trans
        (List.Perm.cons head (perm_cons_append_rotate item tail back))

/-- Partitioning the decoder's trace into executable and metadata projections
preserves every original ordinal, up to the projection's grouping order. -/
theorem sourceItemOrdinalsPermProjections (items : List SourceItem) :
    List.Perm (items.map SourceItem.ordinal)
      (((items.filterMap SourceItem.executable?).map Prod.fst ++
        ((items.filterMap SourceItem.localExport?).map (·.ordinal) ++
          items.filterMap SourceItem.omitted?))) := by
  induction items with
  | nil => simp
  | cons item tail ih =>
    cases item with
    | executable ordinal
      statement =>
      change
        List.Perm (ordinal :: tail.map SourceItem.ordinal)
          (ordinal ::
            ((tail.filterMap SourceItem.executable?).map Prod.fst ++
              ((tail.filterMap SourceItem.localExport?).map (·.ordinal) ++
                tail.filterMap SourceItem.omitted?)))
      exact List.Perm.cons ordinal ih
    | localExport
      row =>
      let executableIds := (tail.filterMap SourceItem.executable?).map Prod.fst
      let metadataIds := (tail.filterMap SourceItem.localExport?).map (·.ordinal)
      let omittedIds := tail.filterMap SourceItem.omitted?
      have prepend :
        List.Perm (row.ordinal :: tail.map SourceItem.ordinal)
          (row.ordinal :: (executableIds ++ (metadataIds ++ omittedIds))) :=
        List.Perm.cons row.ordinal ih
      have rotate :
        List.Perm (row.ordinal :: (executableIds ++ (metadataIds ++ omittedIds)))
          (executableIds ++ row.ordinal :: (metadataIds ++ omittedIds)) := by
        exact perm_cons_append_rotate row.ordinal executableIds (metadataIds ++ omittedIds)
      change
        List.Perm (row.ordinal :: tail.map SourceItem.ordinal)
          (executableIds ++ row.ordinal :: (metadataIds ++ omittedIds))
      exact prepend.trans rotate
    | omitted
      ordinal =>
      let executableIds := (tail.filterMap SourceItem.executable?).map Prod.fst
      let metadataIds := (tail.filterMap SourceItem.localExport?).map (·.ordinal)
      let omittedIds := tail.filterMap SourceItem.omitted?
      have prepend :
        List.Perm (ordinal :: tail.map SourceItem.ordinal)
          (ordinal :: (executableIds ++ (metadataIds ++ omittedIds))) :=
        List.Perm.cons ordinal ih
      have rotate :
        List.Perm (ordinal :: (executableIds ++ (metadataIds ++ omittedIds)))
          (executableIds ++ (metadataIds ++ ordinal :: omittedIds)) := by
        simpa [List.append_assoc] using
          perm_cons_append_rotate ordinal (executableIds ++ metadataIds) omittedIds
      change
        List.Perm (ordinal :: tail.map SourceItem.ordinal)
          (executableIds ++ (metadataIds ++ ordinal :: omittedIds))
      exact prepend.trans rotate

private inductive ParsedSourceItem where
  | executable (statement : Stmt) (syntaxNode : ESTree.ModuleItem)
  | localExport (names : List (Name × Name))
  | omitted

private def ParsedSourceItem.sourceItem (ordinal : Nat) : ParsedSourceItem → SourceItem
  | .executable statement _ => .executable ordinal statement
  | .localExport names => .localExport ⟨ordinal, names⟩
  | .omitted => .omitted ordinal

private theorem ParsedSourceItem.sourceItem_ordinal (ordinal : Nat) (item : ParsedSourceItem) :
    (item.sourceItem ordinal).ordinal = ordinal := by cases item <;> rfl

private def ParsedSourceItem.unit? (ordinal : Nat) :
    ParsedSourceItem → Option (Nat × Stmt × ESTree.ModuleItem)
  | .executable statement syntaxNode => some (ordinal, statement, syntaxNode)
  | .localExport _ | .omitted => none

/-- The start offsets of the callables the dumper gave capture lists, in field-name order. -/
private partial def callableOffsets (n : ESTree.Node) (offsets : Array (Option Nat)) : Array (Option Nat) :=
  let offsets :=
    match n with
    | .expr (.function_ f) | .expr (.arrow f) | .stmt (.declaration (.function_ f)) =>
      if f.opaqueCaptures.isSome then offsets.push (f.span.map (·.start)) else offsets
    | _ => offsets
  n.children.foldl (fun acc child => callableOffsets child acc) offsets

/-- Give callables lexical ordinals within the original unit. Template sites use a
separate namespace. Both identities survive printing and reparsing. -/
private def siteHooks (unit : Nat) (parts : Std.HashMap Nat Nat) (scripts : Std.HashSet (Nat × Nat)) :
    ESTree.Map.Hooks (StateM Numbering) where
  function f := do
    unless f.opaqueCaptures.isSome do return f
    let fallback := (← get).callable
    modify fun s => { s with callable := fallback + 1 }
    let part := ((f.span.map (·.start)).bind (parts[·]?)).getD fallback
    return { f with site := some { unit, part, scripted := scripts.contains (unit, part) } }
  taggedQuasi q := do
    let t : TemplateSite := ⟨unit, (← get).templates.size, q.quasis⟩
    modify fun s => { s with templates := s.templates.push t }
    return { q with templateBinding := some t.binding }

private def sitesOf (unit : Nat) (scripts : Std.HashSet (Nat × Nat)) (node : ESTree.Node) :
    ESTree.Map.Hooks (StateM Numbering) :=
  let offsets := callableOffsets node #[]
  let starts := (offsets.toList.filterMap id).mergeSort
  let parts := Std.HashMap.ofList (starts.zipIdx.map fun (offset, index) => (offset, index + 1))
  -- Compact AST fixtures without ranges still have a deterministic traversal.
  let parts := if parts.size == offsets.size then parts else {}
  siteHooks unit parts scripts

private def numberSites (unit : Nat) (scripts : Std.HashSet (Nat × Nat)) (s : ESTree.Stmt) :
    ESTree.Stmt × Numbering :=
  (ESTree.Map.stmt (sitesOf unit scripts (.stmt s)) s).run {}

private def numberDefaultSites (unit : Nat) (scripts : Std.HashSet (Nat × Nat)) (d : ESTree.DefaultExport) :
    ESTree.DefaultExport × Numbering :=
  (ESTree.Map.defaultExport (sitesOf unit scripts (.moduleItem (.exportDefault d))) d).run {}

private structure Parsed (nodeCount : Nat) where
  imports : List Import
  exports : List (Name × Name)
  sourceItems : Array ParsedSourceItem
  templates : List TemplateSite

private def Parsed.units {nodeCount : Nat} (p : Parsed nodeCount) : List (Nat × Stmt × ESTree.ModuleItem) :=
  (List.range nodeCount).filterMap fun ordinal =>
    (p.sourceItems[ordinal]?).bind fun item => item.unit? ordinal

private def Parsed.coreSourceItems {nodeCount : Nat} (p : Parsed nodeCount) : List SourceItem :=
  (List.range nodeCount).map fun ordinal =>
    (p.sourceItems[ordinal]?).getD .omitted |>.sourceItem ordinal

private theorem Parsed.coreSourceItems_ordinals {nodeCount : Nat} (p : Parsed nodeCount) :
    p.coreSourceItems.map SourceItem.ordinal = List.range nodeCount := by
  simp only [Parsed.coreSourceItems, List.map_map]
  have ordinalFn :
    SourceItem.ordinal ∘
        (fun ordinal => (p.sourceItems[ordinal]?.getD .omitted).sourceItem ordinal) =
      id := by
    funext ordinal
    exact ParsedSourceItem.sourceItem_ordinal ordinal _
  rw [ordinalFn]
  simp

private def Parsed.body {nodeCount : Nat} (p : Parsed nodeCount) (base : Nat) : List (Nat × Stmt) :=
  (p.coreSourceItems.filterMap SourceItem.executable?).map fun (ordinal, statement) =>
    (base + ordinal, statement)

/-- A structural proof retains non-pivots. A recorded replay retains a unit
with a part-zero script and can script individual callable bodies. -/
private inductive BodyFormat where
  | linked
  /-- A unit with only relocatable `import()` requests (`ModuleLocation.relocatable`) can move. Its requests
  lower against `location.path`, or to a referrer-independent model stop for requests that the browser's
  empty import map rejects. `pinned`: the module is an original one that keeps its path,
  so other units using `import()` or `import.meta` may stay in it. A unit whose only location reads are in a
  deferred function may lower concretely at `path`, with any unresolved literal import stopping the model only
  if called. Other units retain their opaque unit fallback, or lower concretely at `path` when the fallback
  refuses their method context.
  A relocatable unit that does not lower concretely is retained there the same way. `absent`: the `import.meta`
  keys a host promise makes absent in this module (`ModuleLocation.absentImportMetaKeys`); their reads are no
  location use (`FromESTree`'s `Lowering.absent`). -/
  | operations (location : ModuleInput.Location) (pinned : Bool) (absent : List String)
  | deferredClass (ordinal : Nat)
  | structural (pivots : Std.HashSet Nat) (location : LinkedDeployment.Access) (fixed : ESTree.Files)
  | recorded (scripts : Std.HashSet (Nat × Nat))

private def BodyFormat.scripts : BodyFormat → Std.HashSet (Nat × Nat)
  | .recorded scripts => scripts
  | _ => {}

private def BodyFormat.absent : BodyFormat → List String
  | .operations _ _ absent => absent
  | _ => []

private def checkedDeclarationSyntax : ESTree.Stmt → Option String
  | .declaration (.variable d) =>
    if d.kind == .var then some "var declaration"
    else if d.declarations.any (fun v => v.init matches some (.arrow _) | some (.object _)) then
      some "closure unit"
    else none
  | .declaration (.function_ _) | .declaration (.class_ _) => some "closure unit"
  | _ => none

/-- The declaration an export statement exports, as a statement; other units unchanged. -/
private def unwrapExportedDeclaration : ESTree.ModuleItem → ESTree.ModuleItem
  | .exportNamed { declaration := some d, .. } => .statement (.declaration d)
  | .exportDefault (.function_ f) => .statement (.declaration (.function_ f))
  | .exportDefault (.class_ c) => .statement (.declaration (.class_ c))
  | item => item

/-- `location` is as for `FromESTree.linkedUnit`. -/
private def checkOperationsDeclarationContext (n : ESTree.Node) (kind : String)
    (location : Option ModuleInput.Location := none) (absent : List String := []) : Except StructuralRefusal Unit := do
  if let some why := Lower.outsideModelNode false n then
    throw (.unclassified why)
  -- Concrete lowering reads and assigns `super.x` through the home object that class and
  -- object-literal methods receive at creation. Deferred bodies refuse invocation, and a moved
  -- definition keeps its exact syntax, so each method keeps its home object. Each function entry
  -- binds the `new.target` it was invoked with; deferred bodies refuse it.
  if FromESTree.needsOpaqueContext n (wholeUnit := true) (superMembers := true) (newTarget := true) (location := location)
      (absent := absent) then
    throw (.unclassified s!"{kind} requires source-module or method context")

private def callInitializer : Option ESTree.Expr → Bool
  | some (.call ..) | some (.member _) | some (.chain _) => true
  | _ => false

/-- `const x = <call | member | chain>`. -/
private def constCallInitializer : ESTree.Stmt → Bool
  | .declaration (.variable { kind := .const, declarations, .. }) =>
    match declarations.toList with
    | [{ id := .identifier _, init, .. }] => callInitializer init
    | _ => false
  | _ => false

/-- `declaring` is as for `FromESTree.linkedUnit`. -/
private partial def BodyFormat.lower (format : BodyFormat) (profile : HostProfile) (imports : List Name)
    (declaring : Std.HashMap Name Nat) (origin : Nat) (providerSite : Option (String × Nat)) (j : ESTree.Stmt) (exported : Bool) :
    Except StructuralRefusal (Stmt × List Name × List TemplateSite) := do
  -- The scope-annotated unit, lowered by `FromESTree` at `located`.
  let lowerConcrete' (located : Option ModuleInput.Location) : Except StructuralRefusal (Stmt × List Name × List TemplateSite) := do
    let (ast, sites) := numberSites origin format.scripts j
    if exported then
      let .declaration d := ast | throw (.unclassified "expected a module declaration")
      let (bindings, s) ←
        (FromESTree.linkedDeclaration imports declaring d profile located format.absent).mapError loweringRefusal
      return (s, bindings, sites.templates.toList)
    return (← (FromESTree.linkedUnit imports declaring ast profile located format.absent).mapError loweringRefusal, [],
        sites.templates.toList)
  let lowerConcrete := lowerConcrete' none
  let retain (loaderNames : Option (List Name)) := do
    let s ←
      match format with
      | .structural _ _ _ =>
        OpaqueInput.unitStructural origin j loaderNames
      | _ =>
        (OpaqueInput.unit origin j loaderNames).mapError StructuralRefusal.unclassified
    return (s, (if exported then (Lower.topDefs (.statement j)).eraseDups else []), [])
  -- The pinned module path, once this unit's location reads lower concretely there.
  let mut located : Option ModuleInput.Location := none
  match format with
  | .structural pivots location _ =>
    if FromESTree.containsUnsupportedSparseArrayHole (.stmt j) then
      throw (.coded .unsupportedSparseArrayHole "unsupported array hole")
    unless pivots.contains origin do
      -- Generators need their own intrinsic and fresh prototype.
      if let .declaration (.function_ { generator := true, .. }) := j then
        if let some why := Lower.outsideModel (.statement j) then
          throw (.unclassified why)
      else
        let names :=
          match providerSite with
          | none => location.entryAccess.unitNames[origin]?
          | some (name, ordinal) => (location.forModule name).unitNames[ordinal]?
        return ← retain names
  | .recorded scripts =>
    if scripts.contains (origin, 0) then
      return ← retain none
  | .operations location pinned absent =>
    if ModuleLocation.relocatable absent location (.stmt j) then
      -- Concretely, so that a move carries the same requests or model stops.
      located := some location
      if pinned then
        if let .ok concrete := (BodyFormat.operations location false absent).lower profile imports declaring origin providerSite j
            exported then
          return concrete
        located := none
    if pinned && located.isNone && ModuleLocation.dependent absent (.stmt j) then
      if !ModuleLocation.dependent absent (.stmt j) (includeFunctionBodies := false) &&
          !ModuleLocation.unresolved absent location (.stmt j) (stopAtUnresolvedLiterals := true) then
        -- The closure retains its defining path. Concrete evaluation still runs any callback
        -- invoked by the initializer and stops if it reaches an unresolved request.
        let concrete := do
          checkOperationsDeclarationContext (.stmt j) (ESTree.Node.stmt j).type (some location) absent
          lowerConcrete' (some location)
        if let .ok lowered := concrete then return lowered
      -- The world runs top-level reads of the module's location in a retained unit.
      match retain (some []) with
      | .ok retained => return retained
      | .error refusal =>
        if ModuleLocation.unresolved absent location (.stmt j) then throw refusal
        located := some location
    if !exported && j matches .expression .. then
      let (ast, sites) := numberSites origin format.scripts j
      if located.isSome then
        unless sites.templates.isEmpty do
          throw (.unclassified "expected an expression statement without template sites")
        -- Concrete lowering resolves names statically, so it never sees the cells a
        -- direct `eval` reaches.
        checkOperationsDeclarationContext (.stmt j) "expression statement" located format.absent
        return ((← (FromESTree.linkedUnit imports declaring ast profile located format.absent).mapError loweringRefusal),
          [], [])
      -- Lower concretely under the declaration context check; retain what doesn't lower.
      if sites.templates.isEmpty &&
          (checkOperationsDeclarationContext (.stmt j) "expression statement" none format.absent).toBool then
        if let .ok stmt := FromESTree.linkedUnit imports declaring ast profile none format.absent then
          return (stmt, [], [])
      return ← retain none
    -- For a var header, linkedBlockDeclarations uses module bindings and
    -- Stmt.bindings hoists the initializer's vars. Keep compound body vars
    -- on the existing retained path.
    let simpleControl := located.isNone && (match j with
      | .for_ (some (.variable { kind := .var, .. })) _ _ body =>
        (Lower.topDefs (.statement body)).isEmpty
      | .if_ .. | .try_ .. | .for_ .. => (Lower.topDefs (.statement j)).isEmpty
      | _ => false)
    if !exported && (simpleControl || (j matches .switch .. | .labeled .. | .throw _)) then
      let contextCheck := checkOperationsDeclarationContext (.stmt j) (ESTree.Node.stmt j).type located format.absent
      if let .error refusal := contextCheck then
        if simpleControl then return ← retain none
        else throw refusal
      -- Concrete lowering gives the planner a precise footprint. A statement it
      -- cannot express runs as a world request with every name it can mean.
      let (ast, sites) := numberSites origin format.scripts j
      let concrete : Except String Stmt :=
        if sites.templates.isEmpty then
          (FromESTree.linkedUnit imports declaring ast profile located format.absent).mapError
            LoweringError.reason
        else .error "template sites"
      match concrete with
      | .ok stmt => return (stmt, [], [])
      | .error concreteWhy =>
        if simpleControl then return ← retain none
        return ← (retain none).mapError
          (StructuralRefusal.mapReason fun why => s!"{concreteWhy}; as an opaque unit: {why}")
    let compound :=
      match j with
      | .if_ .. | .block _ | .try_ .. | .for_ .. | .forIn .. | .forOf .. | .while_ .. | .doWhile .. => true
      | _ => false
    if located.isNone && !exported && compound then
      return ← retain none
    if located.isNone && constCallInitializer j then
      -- Lowered concretely, like a `var`; retained only where that fails, e.g.
      -- an initializer that needs its original method or module context.
      return ← (do
        checkOperationsDeclarationContext (.stmt j) ((checkedDeclarationSyntax j).getD (ESTree.Node.stmt j).type)
        lowerConcrete).tryCatch fun _ => retain none
    -- Concrete lowering resolves names statically, so it never sees the cells a
    -- direct `eval` reaches.
    checkOperationsDeclarationContext (.stmt j) ((checkedDeclarationSyntax j).getD (ESTree.Node.stmt j).type)
      located format.absent
  | .linked | .deferredClass _ =>
    pure ()
  let (ast, sites) := numberSites origin format.scripts j
  if let .deferredClass ordinal := format then
    if origin == ordinal then
      unless !exported && sites.templates.isEmpty do
        throw (.unclassified "expected a local class declaration without template sites")
      let stmt ← (FromESTree.linkedDeferredInstanceClass imports declaring ast).mapError StructuralRefusal.unclassified
      return (stmt, [], [])
  lowerConcrete' located

/-- A named default declaration exports its module binding. A retained named
declaration uses the same checked captures and execution as the corresponding
ordinary declaration. Anonymous defaults still require concrete lowering. -/
private def BodyFormat.lowerDefault (format : BodyFormat) (profile : HostProfile)
    (imports : List Name) (declaring : Std.HashMap Name Nat) (origin : Nat) (providerSite : Option (String × Nat)) (d : ESTree.DefaultExport) :
    Except StructuralRefusal (Stmt × Name × List TemplateSite) := do
  if let .structural pivots _ _ := format then
    unless pivots.contains origin do
      let (declaration, id) ←
        match d with
        | .function_ f@{ id := some id, .. } => pure (ESTree.Declaration.function_ f, id)
        | .class_ c@{ id := some id, .. } => pure (.class_ c, id)
        | _ => throw (.unclassified "unsupported opaque default export")
      let name ← (FromESTree.moduleBinding id).mapError StructuralRefusal.unclassified
      let (s, bindings, sites) ← format.lower profile imports declaring origin providerSite (.declaration declaration) true
      unless bindings == [name] do
        throw (.unclassified "expected one named default binding")
      return (s, name, sites)
  if format.scripts.contains (origin, 0) then
    throw (.unclassified "unsupported opaque default export")
  let location :=
    match format with
    | .operations location _ _ => some location
    | _ => none
  if let .operations .. := format then
    let (node, kind) :=
      match d with
      | .function_ f => (ESTree.Node.ofDeclaration (.function_ f), "closure unit")
      | .class_ c => (.ofDeclaration (.class_ c), "closure unit")
      | .expression e => (.ofExpr e, "default export expression")
    checkOperationsDeclarationContext node kind location format.absent
  let (ast, sites) := numberDefaultSites origin format.scripts d
  let (name, s) ←
    (FromESTree.linkedDefaultExport imports declaring ast profile location format.absent).mapError loweringRefusal
  return (s, name, sites.templates.toList)

/-- Lower one linked statement with the parser's callable and template
numbering. The census uses this without linking a deployment. -/
def lowerLinkedStatement (profile : HostProfile) (imports : List Name) (ordinal : Nat) (item : ESTree.ModuleItem)
    (namedExport : Bool) : Except StructuralRefusal Stmt := do
  match item with
  | .exportDefault d =>
    return (← BodyFormat.lowerDefault .linked profile imports {} ordinal none d).1
  | .statement s =>
    return (← BodyFormat.lower .linked profile imports {} ordinal none s namedExport).1
  | item =>
    .error (.unclassified s!"unsupported statement {(ESTree.Node.ofModuleItem item).type}")

/-- A retained unit can observe every live export through a namespace, even when the
source spells only a method call (the receiver is the namespace). Give opaque code
all those cells in a stable order. The source URL and local spelling are part of
each slot name; neither the namespace nor its methods are rewritten in the files. -/
private def namespaceImport (fixed : ESTree.Files) (path : String) (d : ESTree.ImportDeclaration)
    (localId : ESTree.Identifier) : Except String (Import × (Name × List Name)) := do
  let source ← ModuleInput.importSource path d
  let some file := fixed.get? source | throw "namespace import requires a fixed provider"
  let localName ← ESTreeName.identifier localId
  let mut exports := #[]
  for node in ← ESTreeUnits.nodes file do
    match node.item with
    | .exportNamed e =>
      let some decl := e.declaration | throw "namespace provider requires inline named exports"
      if e.source.isSome then
        throw "namespace provider requires inline named exports"
      exports := exports ++ (Lower.declarationDefs decl).toArray
    | .exportAll _ | .exportDefault _ =>
      throw "namespace provider requires inline named exports"
    | _ =>
      pure ()
  if exports.isEmpty then
    throw "namespace provider has no named exports"
  let names := exports.toList.mergeSort.map fun x => (x, s!":namespace:{source}:{localName}:{x}")
  return (⟨source, names⟩, (localName, names.map Prod.snd))

private def namespaceCaptures (captures : List (Name × List Name)) (stmt : Stmt) :
    Except String Stmt := do
  if captures.isEmpty then
    return stmt
  match stmt with
  | .opaque code decls funs free run =>
    return .opaque code decls funs (free.flatMap fun x => (captures.lookup x).getD [x]) run
  | _ =>
    if stmt.free.any (fun x => (captures.lookup x).isSome) then
      throw "namespace access requires a retained opaque unit"
    return stmt

/-- The least original unit ordinal that declares each module-scope binding of `nodes`, numbered as `parse`
numbers its executable units. -/
private def declaringUnits (nodes : Array ESTree.TopLevel) (base : Nat) (origins : Option (Array Nat)) :
    Std.HashMap Name Nat := Id.run do
  let mut table : Std.HashMap Name Nat := {}
  let mut executables := 0
  for (j, i) in nodes.zipIdx do
    let executable :=
      match j.item with
      | .import_ _ | .statement .empty | .statement .debugger | .exportAll _ => false
      | .exportNamed e => e.declaration.isSome
      | .exportDefault _ | .statement _ => true
    unless executable do
      continue
    let origin :=
      match origins with
      | none => some (base + i)
      | some ids => ids[executables]?
    executables := executables + 1
    let some origin := origin | continue
    for x in Lower.topDefs j.item do
      if (table[x]?).all (origin < ·) then
        table := table.insert x origin
  return table

private def parse (format : BodyFormat) (profile : HostProfile) (path : String) (nodes : Array ESTree.TopLevel)
    (base : Nat := 0) (origins : Option (Array Nat) := none) (provider : Option String := none) :
    Except StructuralRefusal (Parsed nodes.size) := do
  let mut imports := #[]
  let mut namespaces := #[]
  for j in nodes do
    if let .import_ d := j.item then
      if let .structural _ _ fixed := format then
        if let #[.namespace localId] := d.specifiers then
          let (req, capture) ←
            (namespaceImport fixed path d localId).mapError StructuralRefusal.unclassified
          imports := imports.push req
          namespaces := namespaces.push capture
          continue
      imports :=
        imports.push (← (ModuleInput.importDecl path d).mapError StructuralRefusal.unclassified)
  let names :=
    namespaces.toList.map Prod.fst ++ imports.toList.flatMap fun i => i.names.map Prod.snd
  let declaring := declaringUnits nodes base origins
  let mut exports := #[]
  let mut sourceItems : Array ParsedSourceItem := Array.replicate nodes.size .omitted
  let mut templates := #[]
  -- The executable items among `sourceItems`, all at indices before the current node.
  let mut executables := 0
  for (j, i) in nodes.zipIdx do
    let origin : Except StructuralRefusal Nat :=
      match origins with
      | none => pure (base + i)
      | some ids =>
        match ids[executables]? with
        | some id => pure id
        | none => throw (.unclassified "emitted body length differs from the placement")
    let decode (ast : ESTree.Stmt) (exported : Bool) :
      Except StructuralRefusal (Stmt × List Name × List TemplateSite) := do
      let unitOrigin ← origin
      format.lower profile names declaring unitOrigin
          (provider.map fun referrer => (referrer, unitOrigin - base)) ast exported
    match j.item with
    | .import_ _ =>
      sourceItems := sourceItems.set! i .omitted
    -- Neither statement changes the modeled state. Operations keep each as an
    -- inert unit so that the source module's placement covers it.
    | .statement .empty | .statement .debugger =>
      if let .operations .. := format then
        sourceItems := sourceItems.set! i (.executable (.block []) j.item)
      else
        sourceItems := sourceItems.set! i .omitted
    | .exportNamed e =>
      (ModuleInput.noAttributes e.attributes).mapError StructuralRefusal.unclassified
      if e.source.isSome then
        throw (.unclassified "unsupported re-export from another module")
      match e.declaration with
      | none =>
        let names ←
          e.specifiers.mapM fun sp => (ESTreeName.exportSpecifier sp).mapError StructuralRefusal.unclassified
        exports := exports ++ names
        sourceItems := sourceItems.set! i (.localExport names.toList)
      | some declaration =>
        unless e.specifiers.isEmpty do
          throw (.unclassified "expected an inline declaration export")
        let (s, names, sites) ← decode (.declaration declaration) true
        let s ← (namespaceCaptures namespaces.toList s).mapError StructuralRefusal.unclassified
        templates := templates ++ sites.toArray
        sourceItems := sourceItems.set! i (.executable s (.statement (.declaration declaration)))
        executables := executables + 1
        for name in names do
          exports := exports.push (name, name)
    | .exportDefault d =>
      let unitOrigin ← origin
      let lowered :=
        format.lowerDefault profile names declaring unitOrigin
          (provider.map fun referrer => (referrer, unitOrigin - base)) d
      let (s, name, sites) ←
        lowered.mapError (StructuralRefusal.mapReason fun why => s!"statement {i}: {why}")
      let s ← (namespaceCaptures namespaces.toList s).mapError StructuralRefusal.unclassified
      templates := templates ++ sites.toArray
      sourceItems := sourceItems.set! i (.executable s j.item)
      executables := executables + 1
      exports := exports.push ("default", name)
    | .exportAll _ =>
      throw (.unclassified s!"statement {i}: unsupported statement ExportAllDeclaration")
    | .statement stmt =>
      let (s, _, sites) ←
        (decode stmt false).mapError (StructuralRefusal.mapReason fun why => s!"statement {i}: {why}")
      let s ← (namespaceCaptures namespaces.toList s).mapError StructuralRefusal.unclassified
      templates := templates ++ sites.toArray
      sourceItems := sourceItems.set! i (.executable s j.item)
      executables := executables + 1
  return {
      imports := imports.toList
      exports := exports.toList
      sourceItems := sourceItems
      templates := templates.toList }

/-- The authenticated original units by ordinal, with the path of the original module each came from. -/
structure OriginalUnits where
  nodes : Array ESTree.TopLevel
  paths : Array String

/-- Every unit of one original module at `path`. -/
def OriginalUnits.single (path : String) (nodes : Array ESTree.TopLevel) : OriginalUnits :=
  { nodes, paths := nodes.map fun _ => path }

/-- Ordered executable slots used by the Operations readback. Import and export
metadata do not consume a position in the constructed module's body. -/
def executableSlots (nodes : Array ESTree.TopLevel) : Array Nat := Id.run do
  let mut slots := #[]
  for (node, i) in nodes.zipIdx do
    match node.item with
    | .import_ _ | .exportNamed { declaration := none, .. } => continue
    | _ => slots := slots.push i
  return slots

/-- Equal ordered expression trees (including nested constructors) after spelling
restoration. Relative dynamic imports are compared by their resolved targets.
Use this before pairing lexical constructor occurrences. -/
def sameSiteSyntax (source emitted : ESTree.ModuleItem) (sourcePath emittedPath : String) : Bool :=
  unitSyntax (unwrapExportedDeclaration source) true (importer := sourcePath) ==
    unitSyntax (unwrapExportedDeclaration emitted) true (importer := emittedPath)

/-- Lower linked output syntax using its original executable ordinals. Imports
and exports come from the syntax, and the body must account for every ordinal.
When the operation checker supplies its original nodes, independently check the
reparsed scope-annotated syntax of opaque statements and moved closures against
the original unit at each ordinal. Only operations output may reference template
sites, which keep their original bindings; the checker installs the registry. -/
def parseLinkedModuleWithOrdinals (name : String) (nodes : Array ESTree.TopLevel) (ids : List Nat)
    (profile : HostProfile := .empty) (sourceNodes : Option OriginalUnits := none)
    (pinned := false) (absentKeys : List String := []) (emptyMap := false) : Except String Module := do
  let format :=
    if sourceNodes.isSome then BodyFormat.operations ⟨name, emptyMap⟩ pinned (ModuleLocation.absentImportMetaKeys absentKeys nodes)
    else .linked
  let parsed ←
    (parse format profile name nodes 0 (some ids.toArray)).mapError StructuralRefusal.reason
  let units := parsed.units
  unless units.length == ids.length && (sourceNodes.isSome || parsed.templates.isEmpty) do
    throw s!"output body of {name} differs from the constructed layout"
  let body ← (ids.zip units).mapM fun (id, (_, stmt, ast)) => do
    if let some original := sourceNodes then
      let actual := unwrapExportedDeclaration ast
      let checkedKind := match stmt with
        | .opaque .. => some "opaque unit"
        | _ =>
          match actual with
          | .statement (.expression ..) => some "expression statement"
          | .statement s => checkedDeclarationSyntax s
          | .exportDefault (.expression _) => some "default export expression"
          | _ => none
      if let some kind := checkedKind then
        let (some expected, some origin) := (original.nodes[id]?, original.paths[id]?) |
          throw s!"source unit {id} is missing"
        unless
          unitSyntax actual (keepMalformedTemplateRaw := true) (importer := name) ==
            unitSyntax (unwrapExportedDeclaration expected.item) (keepMalformedTemplateRaw := true)
              (importer := origin) do
          throw s!"{name}: emitted syntax differs from original {kind} {id}"
    return (id, stmt)
  return {
      name
      imports := parsed.imports
      body
      exports := parsed.exports }

private def Parsed.numbered {nodeCount : Nat} (p : Parsed nodeCount) (name : String) (base : Nat) :
    Module
    where
  name := name
  imports := p.imports
  body := p.body base
  exports := p.exports

private def readProviders (format : BodyFormat) (profile : HostProfile)
    (providers : List (String × ESTree.Program)) (base : Nat) (roots : List String := []) :
    Except StructuralRefusal (List Module × List TemplateSite) := do
  let mut templates := #[]
  let names := roots ++ providers.map Prod.fst
  let mut modules := #[]
  let mut offset := base
  for (name, file) in providers do
    let nodes ←
      (ESTreeUnits.nodes file).mapError fun why => StructuralRefusal.unclassified s!"{name}: {why}"
    let p ←
      (parse format profile name nodes offset (provider := some name)).mapError
          (StructuralRefusal.mapReason fun why => s!"{name}: {why}")
    for req in p.imports do
      unless names.contains req.source do
        throw (.unclassified s!"{name}: missing provider dependency {req.source}")
    templates := templates ++ p.templates.toArray
    modules := modules.push (p.numbered name offset)
    offset := offset + nodes.size
  return (modules.toList, templates.toList)

private def readSplit (format : BodyFormat) (profile : HostProfile) (files : ESTree.Files)
    (P : EsmSplit.Plan) (providers : List String) {nodeCount : Nat} (original : Parsed nodeCount)
    (originalSyntax : Std.HashMap Nat ESTree.ModuleItem) (m : EsmSplit.Module) (base : Nat := 0)
    (provider : Option String := none) : Except StructuralRefusal (Module × List TemplateSite) := do
  let some file := files.get? m.name | throw (.unclassified s!"missing output module {m.name}")
  let nodes ← (ESTreeUnits.nodes file).mapError StructuralRefusal.unclassified
  let placed := m.stmts.filterMap fun i => originalSyntax[i]?.map (base + i, ·)
  let p ← parse format profile m.name nodes base (some (placed.map Prod.fst).toArray) provider
  let (external, glue) := p.imports.partition fun req => providers.contains req.source
  if m.name == P.entry then
    unless
      p.imports.take original.imports.length == original.imports && external == original.imports do
      throw (.unclassified "entry requests for providers differ from the original entry")
  else
    for req in external do
      unless
        !req.names.isEmpty &&
          original.imports.any
            (fun i => i.source == req.source && req.names.all i.names.contains) do
        throw (.unclassified s!"unexpected provider import from {req.source}")
  let exportsOf (md : EsmSplit.Module) :=
    md.exports ++ (if md.name == P.entry then original.exports else [])
  let expectedGlue : List Import :=
    m.imports.map fun (source, names) =>
      let exports := ((P.find source).map exportsOf).getD []
      { source,
        names := names.map fun localName => (EsmSplit.exportNameFor exports localName, localName) }
  unless glue = expectedGlue do
    throw (.unclassified "module's glue imports differ from the plan")
  unless p.exports.Perm (exportsOf m) do
    throw (.unclassified "module's named exports differ from the plan")
  unless p.units.length == placed.length do
    throw (.unclassified "emitted body length differs from the placement")
  let body ←
    (p.units.zip placed).mapM fun ((_, actual, ast), (id, expected)) => do
        unless unitSyntax ast == unitSyntax expected do
          throw (.unclassified s!"emitted syntax differs from original unit {id}")
        return (id, actual)
  return ({ name := m.name, imports := p.imports, body, exports := p.exports }, p.templates)

/-- Only the tag evaluator can name these bindings. The synthetic provider allocates each
pair once per linked realm, before any consumer can call the tag, including a hoisted
function invoked from an import cycle. Initializers contain only primitive literals and
intrinsic array allocation. Sites with identical strings still receive distinct bindings.
The entry imports the provider first, so it runs before every other module whichever
modules read its bindings: a move never reorders its units. -/
def installTemplates (p : Program) (sites : List TemplateSite) : Except String Program := do
  if sites.isEmpty then
    return p
  let provider := templateProviderName
  if (p.find provider).isSome then
    throw "reserved template provider name"
  let used :=
    Std.HashSet.ofList (p.modules.flatMap fun m => m.body.flatMap fun (_, stmt) => stmt.free)
  let live :=
    (sites.filter fun site => used.contains site.binding).mergeSort fun a b =>
      decide (a.unit < b.unit || (a.unit == b.unit && a.part ≤ b.part))
  if live.isEmpty then
    return p
  let names := live.map TemplateSite.binding
  let table := Std.HashSet.ofList names
  let mut body := #[]
  for site in live do
    let segments := site.quasis
    if segments.isEmpty then
      throw "empty tagged template"
    let mut raw := #[]
    let mut cooked := #[]
    for q in segments do
      unless q.rawWellFormed && q.cookedWellFormed do
        throw "tagged template contains an isolated UTF-16 surrogate"
      raw := raw.push (.str q.raw)
      cooked := cooked.push (match q.cooked with
        | none => Expr.undef
        | some text => .str text)
    let array :=
      Expr.prim (.templateArray true) (.prim (.templateArray false) raw.toList :: cooked.toList)
    body := body.push (p.regions + body.size, Stmt.decl .const site.binding array)
  let registry : Module := ⟨provider, [], body.toList, names.map fun name => (name, name)⟩
  let modules :=
    p.modules.map fun m =>
      let needs := (m.body.flatMap fun (_, stmt) => stmt.free.filter table.contains).eraseDups
      if needs.isEmpty then m
      else
        { m with
          imports :=
            { source := provider, names := needs.map fun name => (name, name) } :: m.imports }
  let modules := modules.map fun m =>
    if m.name == p.entry && !m.imports.any (·.source == provider) then
      { m with imports := { source := provider, names := [] } :: m.imports }
    else m
  return { p with modules := registry :: modules }

private def explain : Abort → String
  | .error _ why | .unknown why => why

private def scopes (p : Program) : Except String (List (Module × Env)) := do
  unless p.evalOrder.Perm (p.modules.map (·.name)) do
    throw "linked files are missing or unreachable from the entry"
  let .ok frames _ := declareTops (W := World.probe) p.tops (initialState World.probe p.regions [])
    | throw "the linked linker could not allocate declaration cells"
  for m in p.modules do
    let locals := (m.scope frames).map Prod.fst
    unless (locals ++ m.imports.flatMap (fun i => i.names.map Prod.snd)).Nodup do
      throw s!"{m.name}: repeated local or imported binding"
    unless (m.exports.map Prod.fst).Nodup do
      throw s!"{m.name}: repeated exported name"
  let linked ← (p.scopes frames p.loaded).mapError explain
  for (m, env) in linked do
    for (publicName, localName) in m.exports do
      unless (env.vars.lookup localName).isSome do
        throw s!"{m.name}: unbound export {publicName}"
  return linked

private def checkScopes (before after : Program) : Except String Unit := do
  let a ← (scopes before).mapError ("original linker: " ++ ·)
  let b ← (scopes after).mapError ("candidate linker: " ++ ·)
  let original ← (EntryExports.resolve before.entry a).mapError ("original entry: " ++ ·)
  let candidate ← (EntryExports.resolve after.entry b).mapError ("candidate entry: " ++ ·)
  unless original.Perm candidate do
    throw (EntryExports.mismatch original candidate)
  -- Placement is checked in decodePair. Provider ordinals follow the
  -- source and use disjoint ranges, so each ordinal has only one linked unit.
  let bs := Std.HashMap.ofList (unitsOf b)
  for (id, s, env) in unitsOf a do
    let some (s', env') := bs[id]? | throw s!"missing linked unit {id}"
    for x in (s.free ++ s'.free).eraseDups do
      let some cell :=
        env.vars.lookup x | throw s!"original unit {id} has an unbound reference to {x}"
      unless env'.vars.lookup x == some cell do
        throw s!"unit {id}: reference to {x} resolves to a different linked cell"

private structure Fragment where
  sourceModule : Module
  emitted : List Module
  unitCount : Nat
  sourceTemplates : List TemplateSite
  emittedTemplates : List TemplateSite

structure DecodedDeployment where
  before : Program
  after : Program
  assignment : List UnitPlacement

def DecodedDeployment.programs (decoded : DecodedDeployment) : Program × Program :=
  (decoded.before, decoded.after)

/-- Plans also number import and export lists. Keep only the ordinals present
in the original executable body when building the CoreJS assignment. -/
private def plannedPlacements (plan : EsmSplit.Plan) (source : Module) (base : Nat) :
    List UnitPlacement :=
  let ids := Std.HashSet.ofList (source.body.map Prod.fst)
  plan.mods.flatMap fun m =>
    m.stmts.filterMap fun ordinal =>
      let id := base + ordinal
      if ids.contains id then some (id, m.name) else none

private def decodeFragment (format : BodyFormat) (profile : HostProfile) (source : ESTree.Program)
    (files : ESTree.Files)
    (P : EsmSplit.Plan) (sourcePath : String) (providerNames : List String) (base : Nat)
    (provider : Option String := none) : Except StructuralRefusal Fragment := do
  let fs := files.keys
  (EsmSplit.validateModulePaths (P.entry :: fs ++ providerNames)).mapError
      StructuralRefusal.unclassified
  unless fs.Perm (P.mods.map (·.name)) && fs.contains P.entry do
    throw (.unclassified "output filenames differ from the plan")
  unless !fs.any providerNames.contains do
    throw (.unclassified "providers overlap emitted modules")
  let nodes ← (ESTreeUnits.nodes source).mapError StructuralRefusal.unclassified
  unless (P.mods.flatMap (·.stmts)).Perm (List.range nodes.size) do
    throw (.unclassified "placement must cover every original unit once")
  let some entry := P.find P.entry | throw (.unclassified "missing entry placement")
  for (j, i) in nodes.zipIdx do
    if j.item matches .import_ _ | .exportNamed _ | .exportDefault _ then
      unless entry.stmts.contains i do
        throw (.unclassified s!"original import or export unit {i} must stay in the entry")
  let original ← parse format profile sourcePath nodes base (provider := provider)
  if let .structural pivots _ _ := format then
    let bodyIds := Std.HashSet.ofList (original.units.map fun u => base + u.1)
    for pivot in pivots do
      unless bodyIds.contains pivot do
        throw (.unclassified s!"pivot {pivot} is not an executable source unit")
  for req in original.imports do
    unless providerNames.contains req.source do
      throw (.unclassified s!"missing original dependency {req.source}")
  let originalSyntax := Std.HashMap.ofList (original.units.map fun (i, _, ast) => (i, ast))
  let split ←
    P.mods.mapM fun m =>
        (readSplit format profile files P providerNames original originalSyntax m base
              provider).mapError
          (StructuralRefusal.mapReason fun why => s!"{m.name}: {why}")
  return ⟨original.numbered P.entry base, split.map Prod.fst, nodes.size, original.templates,
      split.flatMap Prod.snd⟩

/-- Importer modules decoded from source and emitted files, before provider linking.
The caller must supply and check the provider modules and their behavior. -/
structure StructuralImporterFragment where
  source : Module
  emitted : List Module
  assignment : List UnitPlacement
  nextIdentity : Nat

/-- Proof-facing access to the same structural fragment decoder used by the
production path. Template sites need the deployment's shared registry and are
therefore refused by this standalone wrapper. No provider body is synthesized. -/
def decodeStructuralImporterFragment (source : ESTree.Program) (files : ESTree.Files) (P : EsmSplit.Plan)
    (providerNames : List String) (pivots : List Nat) (profile : HostProfile := .empty) :
    Except StructuralRefusal StructuralImporterFragment := do
  let format : BodyFormat := .structural (Std.HashSet.ofList pivots) {} {}
  let fragment ← decodeFragment format profile source files P "bundle.mjs" providerNames 0
  unless fragment.sourceTemplates.isEmpty && fragment.emittedTemplates.isEmpty do
    throw (.unclassified "standalone importer fragment does not install template sites")
  return ⟨fragment.sourceModule, fragment.emitted, plannedPlacements P fragment.sourceModule 0,
      fragment.unitCount⟩

private def decode (format : BodyFormat) (source : ESTree.Program) (providers files : ESTree.Files)
    (P : EsmSplit.Plan)
    (profile : HostProfile) : Except StructuralRefusal DecodedDeployment := do
  let ps := providers.toList
  let fragment ← decodeFragment format profile source files P "bundle.mjs" (ps.map Prod.fst) 0
  let (shared, providerSites) ← readProviders format profile ps fragment.unitCount
  let before ←
    (installTemplates { entry := P.entry, modules := fragment.sourceModule :: shared }
            (fragment.sourceTemplates ++ providerSites)).mapError
        StructuralRefusal.unclassified
  let after ←
    (installTemplates { entry := P.entry, modules := fragment.emitted ++ shared }
            (fragment.emittedTemplates ++ providerSites)).mapError
        StructuralRefusal.unclassified
  let (before, after) ←
    match format with
    | .linked | .operations .. | .deferredClass _ | .recorded _ =>
      pure (before, after)
    | .structural _ location _ =>
      pure
          (← (location.attach before).mapError StructuralRefusal.unclassified,
            ← (location.attach after).mapError StructuralRefusal.unclassified)
  (checkScopes before after).mapError StructuralRefusal.unclassified
  let assignment :=
    plannedPlacements P fragment.sourceModule 0 ++ shared.flatMap Module.unitPlacements
  return ⟨before, after, assignment⟩

/-- The original entry is at the virtual root. Provider and emitted file keys are canonical
relative filenames in that same root, with no overlap. Plan ordinals refer to the full
source unit array, including imports and export lists. The two programs share the
providers, whose stable identities start after that array. The assignment comes from
the requested plan and executable source units, including the fixed providers. -/
def decodeSingleton (source : ESTree.Program) (providers files : ESTree.Files) (P : EsmSplit.Plan)
    (profile : HostProfile := .empty) : Except String DecodedDeployment :=
  (decode .linked source providers files P profile).mapError StructuralRefusal.reason

def decodePair (source : ESTree.Program) (providers files : ESTree.Files) (P : EsmSplit.Plan)
    (profile : HostProfile := .empty) : Except String (Program × Program) :=
  DecodedDeployment.programs <$> decodeSingleton source providers files P profile

/-- Only this explicitly selected local class may retain unresolved field
references. Source and reread syntax, ownership and real linked cells are still
checked by the normal decoder. This is not a publication route. -/
def decodeDeferredClassPair (source : ESTree.Program) (files : ESTree.Files) (P : EsmSplit.Plan) (ordinal : Nat) :
    Except String (Program × Program) :=
  (decode (.deferredClass ordinal) source {} files P .empty).map
    DecodedDeployment.programs |>.mapError StructuralRefusal.reason

/-! The one-pass decoded source shape is available before construction-specific
coverage is enforced. Callers that need to distinguish an unsupported source
slot from a different route can inspect these nodes and classifications, then
check construction coverage without parsing the input again. -/

structure DecodedSource where
  nodes : Array ESTree.TopLevel
  program : Program
  source : Module
  singleton : program.modules = [source]
  localExports : List EsmSplit.LocalExportUnit
  hasTemplates : Bool
  sourceItems : List SourceItem
  localExportProjection : localExports = sourceItems.filterMap SourceItem.localExport?
  executableProjection : source.body = sourceItems.filterMap SourceItem.executable?
  sourceOrdinals : sourceItems.map SourceItem.ordinal = List.range nodes.size
  sourceProjection :
    List.Perm (sourceItems.map SourceItem.ordinal)
      (((source.body.map Prod.fst ++ localExports.map (·.ordinal)) ++
        sourceItems.filterMap SourceItem.omitted?))

private def decodeSourceNodes (format : BodyFormat) (profile : HostProfile)
    (nodes : Array ESTree.TopLevel) (entry importer : String) :
    Except String DecodedSource := do
  let original ← (parse format profile importer nodes 0).mapError StructuralRefusal.reason
  let source := original.numbered entry 0
  have sourceOrdinals : original.coreSourceItems.map SourceItem.ordinal = List.range nodes.size :=
    original.coreSourceItems_ordinals
  have executableProjection :
    source.body = original.coreSourceItems.filterMap SourceItem.executable? := by
    simp [source, Parsed.numbered, Parsed.body, Parsed.coreSourceItems]
  let localExports := original.coreSourceItems.filterMap SourceItem.localExport?
  let sourceItems := original.coreSourceItems
  have localExportProjection : localExports = sourceItems.filterMap SourceItem.localExport? := rfl
  have sourceProjection :
    List.Perm (sourceItems.map SourceItem.ordinal)
      (((source.body.map Prod.fst ++ localExports.map (·.ordinal)) ++
        sourceItems.filterMap SourceItem.omitted?)) := by
    simpa [executableProjection, localExportProjection] using
      sourceItemOrdinalsPermProjections sourceItems
  return {
      nodes := nodes
      program := { entry, modules := [source] }
      source := source
      singleton := rfl
      localExports := localExports
      hasTemplates := !original.templates.isEmpty
      sourceItems := sourceItems
      localExportProjection := localExportProjection
      executableProjection := executableProjection
      sourceOrdinals := sourceOrdinals
      sourceProjection := sourceProjection }

/-- Classify already extracted nodes. Callers requiring authenticated source
must obtain them from `ESTreeUnits.checkedNodes`. -/
def decodeSingletonSourceNodes (nodes : Array ESTree.TopLevel) (entry : String) (importer := "bundle.mjs")
    (profile : HostProfile := .empty) : Except String DecodedSource :=
  decodeSourceNodes .linked profile nodes entry importer

/-- Operations lower eligible retained statements and const initializers as
whole world requests. Other declarations use the linked lowering. Units that use
`import()` or `import.meta` lower as in a graph member (`BodyFormat.operations`). -/
def decodeOperationsSourceNodes (nodes : Array ESTree.TopLevel) (entry : String) (absentKeys : List String)
    (emptyMap := false) : Except String DecodedSource :=
  decodeSourceNodes (.operations ⟨entry, emptyMap⟩ true (ModuleLocation.absentImportMetaKeys absentKeys nodes)) .openWorldReferences
    nodes entry "bundle.mjs"

/-- Decode an unchanged member of an operations input graph. Its source slots
follow the preceding files in the graph-wide identity space. The graph checker
pins units with nonrelocatable `import()` or `import.meta` uses (see `BodyFormat.operations`).
The module's template sites are returned for `installTemplates`. -/
def decodeOperationsModule (name : String) (nodes : Array ESTree.TopLevel) (base : Nat) (absentKeys : List String)
    (emptyMap := false) : Except String (Module × List TemplateSite) := do
  let parsed ← (parse (.operations ⟨name, emptyMap⟩ true (ModuleLocation.absentImportMetaKeys absentKeys nodes)) .openWorldReferences
    name nodes base).mapError StructuralRefusal.reason
  return (parsed.numbered name base, parsed.templates)

/-- Select the captured member, the conditional writer calling it, and an exported
sequence-bodied wrapper calling the writer. Selection controls *which* source rows
to lower. The decoder keeps the original expressions, parameters and scopes. -/
private def fieldHelperRows? (nodes : Array ESTree.TopLevel) (exports : List (String × String))
    (base : Nat) : Option (Std.HashSet Nat) := do
  let declarations := nodes.zipIdx.filterMap fun (node, i) => do
    let #[{ id := .identifier id, init := some e, .. }] := ESTreeUnits.declarators node | none
    guard (id.declares && id.binding == some .module)
    return (id.name, e, base + i)
  let (capture, _, c) ← declarations.find? fun (_, e, _) => e matches
    .member ⟨.identifier { name := "Object", binding := some .global, .. }, .identifier { name := "defineProperty", .. }, false⟩
  let (writer, _, w) ← declarations.find? fun (_, e, _) =>
    match e with
    | .arrow { body := .expression (.conditional (.binary .in_ ..)
        (.call (.identifier id) _ false) (.assign .assign (.member _) _)), async := false, .. } =>
      id.binding == some .module && id.name == capture
    | _ => false
  let (_, _, p) ← declarations.find? fun (name, e, _) =>
    match e with
    | .arrow { body := .expression (.sequence #[.call (.identifier id) _ false, .identifier _]), async := false, .. } =>
      id.binding == some .module && id.name == writer && exports.any (·.2 == name)
    | _ => false
  return ({} : Std.HashSet Nat).insertMany [c, w, p]

/-- Lower a field helper inside an untouched provider. Every intervening declaration
is a separate world action with the declarations and free cells of its source row.
Failure to recognize or lower the helper leaves the whole-module stand-in available. -/
def decodeFieldHelperStandIn? (original : Module) (nodes : Array ESTree.TopLevel) (base : Nat) : Option Module := do
  let selected ← fieldHelperRows? nodes original.exports base
  for (node, i) in nodes.zipIdx do
    if selected.contains (base + i) then
      let .statement stmt := node.item | none
      let _ ← (checkOperationsDeclarationContext (.stmt stmt) "helper initializer").toOption
  let parsed ← (parse (.structural selected {} {}) .openWorldReferences original.name nodes base).toOption
  let m := parsed.numbered original.name base
  guard (parsed.templates.isEmpty && m.imports == original.imports && m.exports == original.exports)
  for (id, stmt) in m.body do
    if selected.contains id then
      guard (stmt matches .decl _ _ (.get _ _) | .decl _ _ (.func (.mk ..)))
  return m

/-- Lower an import-free original in one pass, retaining each actual standalone
local export list's original ordinal and ordered `(public, local)` names. Inline
and default exports remain in the module export table. -/
def decodeSingletonSourceWithLocalExports (source : ESTree.Program) (entry : String) :
    Except String (Program × List EsmSplit.LocalExportUnit) := do
  let decoded ← decodeSingletonSourceNodes (← ESTreeUnits.nodes source) entry
  unless decoded.source.imports.isEmpty do
    throw "checked construction requires an import-free original"
  unless !decoded.hasTemplates do
    throw "checked construction does not install template objects"
  return (decoded.program, decoded.localExports)

/-- Project the program from the same source decoder for rules that do not use
standalone export-unit identities. -/
def decodeSingletonSource (source : ESTree.Program) (entry : String) : Except String Program :=
  Prod.fst <$> decodeSingletonSourceWithLocalExports source entry

/-- Experimental input for a structural schedule proof. The body of each returned module retains the
original source ordinals, including when an emitted module has different positions. Providers use
disjoint ordinals. Selected pivots have their actual CoreJS statements on both sides. Retained statements
are decoded from their own syntax and carry the same source code ID between layouts.
This verifies placement, unchanged unit syntax, import/export links and resolved captures. A proof
of the order change and correspondence with the emitted source files are separate obligations. -/
def decodeStructuralSingleton (source : ESTree.Program) (providers files : ESTree.Files) (P : EsmSplit.Plan)
    (pivots : List Nat) (profile : HostProfile := .empty)
    (deployment : Option LinkedDeployment.Input := none) :
    Except StructuralRefusal DecodedDeployment := do
  let location ←
    deployment.mapM fun d =>
        (LinkedDeployment.check d source providers P).mapError StructuralRefusal.unclassified
  decode
      (.structural (Std.HashSet.ofList pivots) (location.getD {})
        (if deployment.isSome then providers else {}))
      source providers files P profile

def decodeStructuralPair (source : ESTree.Program) (providers files : ESTree.Files) (P : EsmSplit.Plan)
    (pivots : List Nat)
    (profile : HostProfile := .empty) (deployment : Option LinkedDeployment.Input := none) :
    Except StructuralRefusal (Program × Program) :=
  DecodedDeployment.programs <$>
    decodeStructuralSingleton source providers files P pivots profile deployment

/-- One original path and the reparsed output files of its plan. Filenames
in both plans live in the same deployment root. -/
structure StaticSplit where
  source : ESTree.Program
  files : ESTree.Files
  plan : EsmSplit.Plan

/-- Lower and link an unsplit graph for the recorded Node world, or under `profile`. Source ordinals
include the entry's import and export syntax. Provider ordinals follow the entry. -/
def program (source : ESTree.Program) (providers : ESTree.Files) (scripts : Std.HashSet (Nat × Nat))
    (entry : String := "main") (profile : HostProfile := .nodeRecording) : Except String Program := do
  let nodes ← (ESTreeUnits.nodes source).mapError id
  let format := BodyFormat.recorded scripts
  let original ← (parse format profile entry nodes).mapError StructuralRefusal.reason
  let ps := providers.toList
  for req in original.imports do
    unless ps.any (·.1 == req.source) do
      throw s!"missing original dependency {req.source}"
  let (shared, providerSites) ←
    (readProviders format profile ps nodes.size [entry]).mapError StructuralRefusal.reason
  let p ←
    installTemplates { entry, modules := original.numbered entry 0 :: shared }
        (original.templates ++ providerSites)
  let _ ← scopes p
  return p

/-- Public paths are the original module records, including unchanged dependencies.
The candidate can also contain private files and model-only helper modules. -/
def publicPaths (parts : List StaticSplit) (shared : ESTree.Files) : List String :=
  parts.map (·.plan.entry) ++ shared.keys

/-- Decode all placements in one namespace. IDs follow the input list and the
sorted fixed-file map, independently of either graph's evaluation order. In
structural mode each fragment's hints and capabilities use its local ordinals. -/
def decodeDeployment (entry : String) (parts : List StaticSplit) (shared : ESTree.Files)
    (inputs : Option LinkedDeployment.Input) (profile : HostProfile) (hints : String → List Nat) :
    Except StructuralRefusal DecodedDeployment := do
  let fixedFiles := shared.toList
  let originals := publicPaths parts shared
  let outputs := parts.flatMap fun part => part.plan.mods.map (·.name)
  let all := outputs ++ fixedFiles.map Prod.fst
  (EsmSplit.validateModulePaths (entry :: originals ++ all)).mapError StructuralRefusal.unclassified
  unless originals.Nodup && all.Nodup do
    throw (.unclassified "joint output path collision")
  unless originals.contains entry do
    throw (.unclassified s!"missing deployment root: {entry}")
  let access ←
    match inputs with
    | some snapshot =>
      do
        unless snapshot.entry == entry do
          throw (.unclassified "deployment root differs")
        (LinkedDeployment.checkGraph snapshot (parts.map fun p => (p.source, p.plan))
                shared).mapError
            StructuralRefusal.unclassified
    | none =>
      do
        for (path, ast) in parts.map (fun p => (p.plan.entry, p.source)) ++ fixedFiles do
          let uses ← ast.body.toList.flatMapM fun t =>
            Array.toList <$> (ModuleLocation.uses path (.ofModuleItem t.item)).mapError StructuralRefusal.unclassified
          unless uses.isEmpty do
            throw (.unclassified s!"{path}: joint static split requires location-independent units")
        pure {}
  let format (ids : List Nat) : BodyFormat :=
    if inputs.isSome then .structural (Std.HashSet.ofList ids) access shared else .linked
  let mut fragments := #[]
  let mut planned := #[]
  let mut base := 0
  for part in parts do
    let name := part.plan.entry
    let f ←
      (decodeFragment (format ((hints name).map (base + ·))) profile part.source part.files
              part.plan name (originals.erase name) base (some name)).mapError
          (StructuralRefusal.mapReason fun why => s!"{name}: {why}")
    fragments := fragments.push f
    planned := planned ++ (plannedPlacements part.plan f.sourceModule base).toArray
    base := base + f.unitCount
  let (fixed, fixedSites) ←
    readProviders (format []) profile fixedFiles base (parts.map (·.plan.entry))
  let fs := fragments.toList
  let before ←
    (installTemplates ⟨entry, fs.map (·.sourceModule) ++ fixed⟩
            (fs.flatMap (·.sourceTemplates) ++ fixedSites)).mapError
        StructuralRefusal.unclassified
  let after ←
    (installTemplates ⟨entry, fs.flatMap (·.emitted) ++ fixed⟩
            (fs.flatMap (·.emittedTemplates) ++ fixedSites)).mapError
        StructuralRefusal.unclassified
  let before ← (access.attach before).mapError StructuralRefusal.unclassified
  let after ← (access.attach after).mapError StructuralRefusal.unclassified
  (checkScopes before after).mapError StructuralRefusal.unclassified
  return ⟨before, after, planned.toList ++ fixed.flatMap Module.unitPlacements⟩

end CoreJS.LinkedInput
