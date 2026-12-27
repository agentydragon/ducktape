module

public import CoreJS.Modules.DeploymentPlacement
public import CoreJS.Modules.EntryExports
import CoreJS.Modules.HostModule
public import CoreJS.Lowering.FromESTree
import CoreJS.Opaque.Context
public import CoreJS.Modules.LinkedDeployment
public import CoreJS.Modules.ModuleInput
import CoreJS.Modules.ModuleLocation
public import CoreJS.Opaque.Input
import CoreJS.Modules.ProgramLink
import CoreJS.Opaque.StructuralRefusal
public import ESTree.Map
public import ESTree.Units
public import ESTree.Scan
public import SplitPlan.LocalExportUnit
public import SplitPlan.ModulePath
public import SplitPlan.Plan

public section

/-! Lower the original and emitted module trees, with shared, unchanged
providers. The parser's AST, scope annotations and literals are frontend premises.
Placement gives emitted units their original identities; the actual module syntax
gives both programs their bodies and links. -/

namespace CoreJS.LinkedInput

open CoreJS.LinkedBehavior

private def loweringRefusal (error : LoweringError) : StructuralRefusal :=
  .concreteLowering error

/-- Why an executable source unit has the representation returned by lowering.
An error from the decoder is a hard refusal; successful opaque fallbacks keep
the concrete failure that caused them so callers can distinguish unsupported
syntax from deliberate retention. -/
inductive LoweringDisposition where
  | concrete
  | deliberatelyRetained (reason : String)
  | unsupportedSyntax (reason : String)
  deriving Repr, BEq, Inhabited

/-- Reparsing can change offsets, literal spellings, and local binder indices. A module
binding marked `T` can become an import marked `V`. The linker checks its actual cell.
A tag observes segment spellings, so a tagged template keeps its raw text.
With `importer`, the unit's module path, each relative `import()` specifier is the module path it requests: a
moved unit keeps its requests although its specifiers change. -/
private def unitSyntax (item : ESTree.ModuleItem)
    (importer : Option String := none) (staticResolve := false) : ESTree.ModuleItem :=
  Id.run <| ESTree.Map.moduleItem {
    span := fun _ => none
    importSpecifier := fun l =>
      match importer.bind (ModuleInput.literalImportTarget · (.importCall (.literal l) none)) with
      | some target => { key := some (.string target), value := some (.string target) }
      | none => l
    identifier := fun id =>
      { id with span := none, binder := none, binding := if id.binding == some .imported then some .module else id.binding }
    literal := fun l => { l with raw := none }
    expression := fun e =>
      if !staticResolve then e
      else match importer with
        | none => e
        | some path =>
          let target :=
            if ModuleInput.isImportMetaUrl e then some path
            else ModuleInput.resolvedMetaTarget path e
          match target with
          | some target => .unknown ("static-import-meta-url:" ++ target) none #[]
          | none => e
    templateElement := fun tagged t =>
      if tagged then t else { t with raw := "" }
    function := fun f => pure { f with site := none }
    taggedQuasi := fun q => pure { q with templateBinding := none } } item

/-- One tagged template call site: its original unit ordinal and lexical position
in that unit. Both survive a move, so a moved site keeps its binding. -/
structure TemplateSite where
  unit : Nat
  part : Nat
  quasis : Array ESTree.TemplateElement

structure LoweredUnit where
  statement : Stmt
  bindings : List Name
  templates : List TemplateSite
  disposition : LoweringDisposition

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
  | localExport (row : SplitPlan.LocalExportUnit)
  | omitted (ordinal : Nat)

@[expose]
def SourceItem.ordinal : SourceItem → Nat
  | .executable ordinal _ => ordinal
  | .localExport row => row.ordinal
  | .omitted ordinal => ordinal

@[expose]
def SourceItem.executable? : SourceItem → Option (Nat × Stmt)
  | .executable ordinal statement => some (ordinal, statement)
  | .localExport _ | .omitted _ => none

@[expose]
def SourceItem.localExport? : SourceItem → Option SplitPlan.LocalExportUnit
  | .executable _ _ | .omitted _ => none
  | .localExport row => some row

@[expose]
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
  | executable (statement : Stmt) (syntaxNode : ESTree.ModuleItem) (disposition : LoweringDisposition)
  | localExport (names : List ESTree.ExportBinding)
  | omitted

private def ParsedSourceItem.sourceItem (ordinal : Nat) : ParsedSourceItem → SourceItem
  | .executable statement _ _ => .executable ordinal statement
  | .localExport names => .localExport ⟨ordinal, names⟩
  | .omitted => .omitted ordinal

private theorem ParsedSourceItem.sourceItem_ordinal (ordinal : Nat) (item : ParsedSourceItem) :
    (item.sourceItem ordinal).ordinal = ordinal := by cases item <;> rfl

private def ParsedSourceItem.unit? (ordinal : Nat) :
    ParsedSourceItem → Option (Nat × Stmt × ESTree.ModuleItem)
  | .executable statement syntaxNode _ => some (ordinal, statement, syntaxNode)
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
    unless f.opaqueCaptures.isSome do return { f with site := none }
    let fallback := (← get).callable
    modify fun s => { s with callable := fallback + 1 }
    let ordinal := f.span.bind fun span => parts[span.start]?
    let part := ordinal.getD fallback
    let ranged := ordinal.isSome && f.span.any fun span => span.start < span.stop
    return { f with site := some { unit, part, scripted := scripts.contains (unit, part), ranged } }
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

/-- Recover the operations decoder's callable coordinates on the syntax
it numbers, before lowering. Only the syntax is needed for source slices. -/
def numberedSyntax (unit : Nat) : ESTree.ModuleItem → ESTree.Node
  | .statement s => .stmt (numberSites unit {} s).1
  | .exportNamed { declaration := some d, .. } => .stmt (numberSites unit {} (.declaration d)).1
  | .exportDefault d => .moduleItem (.exportDefault (numberDefaultSites unit {} d).1)
  | item => .ofModuleItem item

private structure Parsed (nodeCount : Nat) where
  imports : List Import
  exports : List ESTree.ExportBinding
  sourceItems : Array ParsedSourceItem
  templates : List TemplateSite

private def Parsed.loweringDispositions {nodeCount : Nat} (p : Parsed nodeCount) : Array (Nat × LoweringDisposition) :=
  p.sourceItems.zipIdx.filterMap fun
    | (.executable _ _ disposition, ordinal) => some (ordinal, disposition)
    | _ => none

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
  lower against `location.path`. `pinned`: the module is an original one that keeps its path,
  so other units using `import()` or `import.meta` may stay in it. A unit whose only location reads are in a
  deferred function may lower concretely at `path`, with any unresolved literal import stopping the model only
  if called. Other units retain their opaque unit fallback, or lower concretely at `path` when the fallback
  refuses their method context.
  A relocatable unit that does not lower concretely is retained there the same way. `shared`: the uses of
  `import.meta` that a host promise makes the same in every module (`ModuleLocation.ofModule`); they are no
  location use (`FromESTree`'s `Lowering.shared`). -/
  | operations (location : ModuleInput.Location) (pinned : Bool) (shared : List SharedMeta)
  | structural (pivots : Std.HashSet Nat) (location : LinkedDeployment.Access) (fixed : ESTree.Files)
  | recorded (scripts : Std.HashSet (Nat × Nat))

private def BodyFormat.scripts : BodyFormat → Std.HashSet (Nat × Nat)
  | .recorded scripts => scripts
  | _ => {}

private def BodyFormat.shared : BodyFormat → List SharedMeta
  | .operations _ _ shared => shared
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
    (location : Option ModuleInput.Location := none) (shared : List SharedMeta := []) : Except StructuralRefusal Unit := do
  if let some why := ESTree.Scan.outsideModelNode false n then
    throw (.unclassified why)
  -- Concrete lowering reads and assigns `super.x` through the home object that class and
  -- object-literal methods receive at creation. Deferred bodies refuse invocation, and a moved
  -- definition keeps its exact syntax, so each method keeps its home object. Each function entry
  -- binds the `new.target` it was invoked with; deferred bodies refuse it.
  if OpaqueContext.needsOpaqueContext n (wholeUnit := true) (superMembers := true) (newTarget := true) (location := location)
      (shared := shared) then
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

/-- Only direct identifier vars in a module block. The module binder checks the annotation,
and `Stmt.bindings` hoists the cell before the body runs. Do not cross a nested scope
(e.g. a catch parameter can redirect an initializer write). -/
private def simpleBlockVars : ESTree.Stmt → Bool
  | .block body => body.all fun
    | .declaration (.variable { kind := .var, declarations, .. }) =>
      -- Keep inferred names on the opaque path: renaming the var would also
      -- change the observable name of an anonymous function or class.
      declarations.all fun d => (d.id matches .identifier _) && !FromESTree.isAnonymousDefinition d.init
    | stmt => (ESTree.Scan.varNames stmt).isEmpty
  | stmt => (ESTree.Scan.varNames stmt).isEmpty

private def BodyFormat.retainUnit (format : BodyFormat) (origin : Nat) (j : ESTree.Stmt)
    (exported : Bool) (loaderNames : Option (List Name)) : Except StructuralRefusal LoweredUnit := do
  let s ←
    match format with
    | .structural _ _ _ => OpaqueInput.unitStructural origin j loaderNames
    | _ => (OpaqueInput.unit origin j loaderNames format.shared).mapError StructuralRefusal.unclassified
  return ⟨s, (if exported then (ESTree.Scan.topDefs (.statement j)).eraseDups else []), [],
    .deliberatelyRetained "opaque retention selected by the lowering policy"⟩

private def simpleControlFlow (declaring : Std.HashMap Name Nat) (j : ESTree.Stmt) : Bool :=
  match j with
  | .block _ => simpleBlockVars j
  | .if_ _ yes no => simpleBlockVars yes && no.all simpleBlockVars
  -- The head and body use separate binders. A lexical head gets a
  -- fresh cell even when a direct body var belongs to the module.
  | .for_ _ _ _ body
  | .forIn (.variable _) _ body
  | .forOf false (.variable _) _ body => simpleBlockVars body
  -- An assignment head declares nothing. Require a local module binding
  -- before lowering its per-key assignment, even if no keys are visited.
  | .forIn (.pattern (.identifier id)) _ body
  | .forOf false (.pattern (.identifier id)) _ body =>
      id.binding == some .module && declaring.contains id.name && simpleBlockVars body
  -- Lowering validates each destination of a destructuring assignment.
  | .forIn (.pattern _) _ body
  | .forOf false (.pattern _) _ body => simpleBlockVars body
  -- Module vars declared directly in the protected block have the same
  -- binder as in a standalone block. In particular do not admit a var
  -- initializer inside a catch: its parameter can shadow the hoisted name.
  | .try_ stmts handler cleanup => simpleBlockVars (.block stmts) &&
      handler.all (fun h => (ESTree.Scan.varNames (.block h.body)).isEmpty) &&
      cleanup.all (fun block => (ESTree.Scan.varNames (.block block)).isEmpty)
  | _ => false

private def BodyFormat.lowerControlFlow (format : BodyFormat) (profile : HostProfile)
    (imports : List Name) (declaring : Std.HashMap Name Nat) (origin : Nat)
    (j : ESTree.Stmt) (exported : Bool) (located : Option ModuleInput.Location) :
    Except StructuralRefusal (Option LoweredUnit) := do
  let simpleControl := located.isNone && simpleControlFlow declaring j
  unless !exported && (simpleControl || (j matches .switch .. | .labeled .. | .throw _)) do
    return none
  let contextCheck := checkOperationsDeclarationContext (.stmt j) (ESTree.Node.stmt j).type located format.shared
  if let .error refusal := contextCheck then
    if simpleControl then
      return some (← format.retainUnit origin j false none)
    throw refusal
  -- Concrete lowering gives the planner a precise footprint. A statement it
  -- cannot express runs as a world request with every name it can mean.
  let (ast, sites) := numberSites origin format.scripts j
  let concrete : Except String Stmt :=
    if sites.templates.isEmpty then
      (FromESTree.linkedUnit origin imports declaring ast profile located format.shared).mapError
        LoweringError.reason
    else .error "template sites"
  match concrete with
  | .ok stmt => return some ⟨stmt, [], [], .concrete⟩
  | .error concreteWhy =>
    if simpleControl then
      let retained ← format.retainUnit origin j false none
      return some { retained with disposition := .unsupportedSyntax concreteWhy }
    let retained ← (format.retainUnit origin j false none).mapError
      (StructuralRefusal.mapReason fun why => s!"{concreteWhy}; as an opaque unit: {why}")
    return some { retained with disposition := .unsupportedSyntax concreteWhy }

private def BodyFormat.lowerCallInitializer (format : BodyFormat) (origin : Nat) (j : ESTree.Stmt)
    (exported : Bool) (located : Option ModuleInput.Location)
    (lowerConcrete : Except StructuralRefusal LoweredUnit) : Except StructuralRefusal (Option LoweredUnit) := do
  unless located.isNone && constCallInitializer j do
    return none
  let kind := (checkedDeclarationSyntax j).getD (ESTree.Node.stmt j).type
  let checked : Except StructuralRefusal LoweredUnit := do
    checkOperationsDeclarationContext (.stmt j) kind none format.shared
    lowerConcrete
  match checked with
  | .ok lowered => return some lowered
  | .error refusal =>
    let retained ← format.retainUnit origin j exported none
    return some { retained with disposition := .unsupportedSyntax refusal.reason }

/-- `declaring` is as for `FromESTree.linkedUnit`. -/
private partial def BodyFormat.lower (format : BodyFormat) (profile : HostProfile) (imports : List Name)
    (declaring : Std.HashMap Name Nat) (origin : Nat) (providerSite : Option (String × Nat)) (j : ESTree.Stmt) (exported : Bool) :
    Except StructuralRefusal LoweredUnit := do
  -- The scope-annotated unit, lowered by `FromESTree` at `located`.
  let lowerConcrete' (located : Option ModuleInput.Location) : Except StructuralRefusal LoweredUnit := do
    let (ast, sites) := numberSites origin format.scripts j
    if exported then
      let .declaration d := ast | throw (.unclassified "expected a module declaration")
      let (bindings, s) ←
        (FromESTree.linkedDeclaration origin imports declaring d profile located format.shared).mapError loweringRefusal
      return ⟨s, bindings, sites.templates.toList, .concrete⟩
    return ⟨(← (FromESTree.linkedUnit origin imports declaring ast profile located format.shared).mapError loweringRefusal), [],
        sites.templates.toList, .concrete⟩
  let lowerConcrete := lowerConcrete' none
  -- The pinned module path, once this unit's location reads lower concretely there.
  let mut located : Option ModuleInput.Location := none
  match format with
  | .structural pivots location _ =>
    if FromESTree.containsUnsupportedSparseArrayHole (.stmt j) then
      throw (.coded .unsupportedSparseArrayHole "unsupported array hole")
    unless pivots.contains origin do
      -- Generators need their own intrinsic and fresh prototype.
      if let .declaration (.function_ { generator := true, .. }) := j then
        if let some why := ESTree.Scan.outsideModel (.statement j) then
          throw (.unclassified why)
      else
        let names :=
          match providerSite with
          | none => location.entryAccess.unitNames[origin]?
          | some (name, ordinal) => (location.forModule name).unitNames[ordinal]?
        return ← format.retainUnit origin j exported names
  | .recorded scripts =>
    if scripts.contains (origin, 0) then
      return ← format.retainUnit origin j exported none
  | .operations location pinned shared =>
    if ModuleLocation.relocatable shared location (.stmt j) ||
        (!pinned && location.staticResolve && ModuleLocation.dependent shared (.stmt j) &&
          !ModuleLocation.unresolved shared location (.stmt j)) then
      -- Concretely, so that a move carries the same requests or model stops.
      located := some location
      if pinned then
        if let .ok concrete := (BodyFormat.operations location false shared).lower profile imports declaring origin providerSite j
            exported then
          return concrete
        located := none
    if pinned && located.isNone && ModuleLocation.dependent shared (.stmt j) then
      if !ModuleLocation.dependent shared (.stmt j) (includeFunctionBodies := false) &&
          !ModuleLocation.unresolved shared location (.stmt j) (stopAtUnresolvedLiterals := true) then
        -- The closure retains its defining path. Concrete evaluation still runs any callback
        -- invoked by the initializer and stops if it reaches an unresolved request.
        let concrete := do
          checkOperationsDeclarationContext (.stmt j) (ESTree.Node.stmt j).type (some location) shared
          lowerConcrete' (some location)
        if let .ok lowered := concrete then return lowered
      -- The world runs top-level reads of the module's location in a retained unit.
      match format.retainUnit origin j exported (some []) with
      | .ok retained => return retained
      | .error refusal =>
        if ModuleLocation.unresolved shared location (.stmt j) then throw refusal
        located := some location
    if !exported && j matches .expression .. then
      let (ast, sites) := numberSites origin format.scripts j
      if located.isSome then
        unless sites.templates.isEmpty do
          throw (.unclassified "expected an expression statement without template sites")
        -- Concrete lowering resolves names statically, so it never sees the cells a
        -- direct `eval` reaches.
        checkOperationsDeclarationContext (.stmt j) "expression statement" located format.shared
        return ⟨(← (FromESTree.linkedUnit origin imports declaring ast profile located format.shared).mapError loweringRefusal),
          [], [], .concrete⟩
      -- Lower concretely under the declaration context check; retain what doesn't lower.
      let concrete : Except StructuralRefusal Stmt := do
        unless sites.templates.isEmpty do throw (.unclassified "template sites")
        checkOperationsDeclarationContext (.stmt j) "expression statement" none format.shared
        (FromESTree.linkedUnit origin imports declaring ast profile none format.shared).mapError loweringRefusal
      match concrete with
      | .ok stmt => return ⟨stmt, [], [], .concrete⟩
      | .error refusal =>
        let retained ← format.retainUnit origin j exported none
        return { retained with disposition := .unsupportedSyntax refusal.reason }
    if let some lowered ← format.lowerControlFlow profile imports declaring origin j exported located then
      return lowered
    let compound :=
      match j with
      | .if_ .. | .block _ | .try_ .. | .for_ .. | .forIn .. | .forOf .. | .while_ .. | .doWhile .. => true
      | _ => false
    if located.isNone && !exported && compound then
      return ← format.retainUnit origin j exported none
    if let some lowered ← format.lowerCallInitializer origin j exported located lowerConcrete then
      return lowered
    -- Concrete lowering resolves names statically, so it never sees the cells a
    -- direct `eval` reaches.
    checkOperationsDeclarationContext (.stmt j) ((checkedDeclarationSyntax j).getD (ESTree.Node.stmt j).type)
      located format.shared
  | .linked =>
    pure ()
  lowerConcrete' located

/-- A named default declaration exports its module binding. A retained named
declaration uses the same checked captures and execution as the corresponding
ordinary declaration. Anonymous defaults still require concrete lowering. -/
private def BodyFormat.lowerDefault (format : BodyFormat) (profile : HostProfile)
    (imports : List Name) (declaring : Std.HashMap Name Nat) (origin : Nat) (providerSite : Option (String × Nat)) (d : ESTree.DefaultExport) :
    Except StructuralRefusal (Stmt × Name × List TemplateSite × LoweringDisposition) := do
  if let .structural pivots _ _ := format then
    unless pivots.contains origin do
      let (declaration, id) ←
        match d with
        | .function_ f@{ id := some id, .. } => pure (ESTree.Declaration.function_ f, id)
        | .class_ c@{ id := some id, .. } => pure (.class_ c, id)
        | _ => throw (.unclassified "unsupported opaque default export")
      let name ← (FromESTree.moduleBinding id).mapError StructuralRefusal.unclassified
      let lowered ← format.lower profile imports declaring origin providerSite (.declaration declaration) true
      unless lowered.bindings == [name] do
        throw (.unclassified "expected one named default binding")
      return (lowered.statement, name, lowered.templates, lowered.disposition)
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
    checkOperationsDeclarationContext node kind location format.shared
  let (ast, sites) := numberDefaultSites origin format.scripts d
  let (name, s) ←
    (FromESTree.linkedDefaultExport origin imports declaring ast profile location format.shared).mapError loweringRefusal
  return (s, name, sites.templates.toList, .concrete)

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
  for node in ← ESTree.Units.nodes file do
    match node.item with
    | .exportNamed e =>
      let some decl := e.declaration | throw "namespace provider requires inline named exports"
      if e.source.isSome then
        throw "namespace provider requires inline named exports"
      exports := exports ++ (ESTree.Scan.declarationDefs decl).toArray
    | .exportAll _ | .exportDefault _ =>
      throw "namespace provider requires inline named exports"
    | _ =>
      pure ()
  if exports.isEmpty then
    throw "namespace provider has no named exports"
  let names := exports.toList.mergeSort.map fun x =>
    { imported := x, localName := s!":namespace:{source}:{localName}:{x}" : ESTree.ImportBinding }
  return (⟨source, names⟩, (localName, names.map (·.localName)))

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
def declaringUnits (nodes : Array ESTree.TopLevel) (base : Nat) (origins : Option (Array Nat)) :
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
    for x in ESTree.Scan.topDefs j.item do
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
    namespaces.toList.map Prod.fst ++ imports.toList.flatMap fun i => i.names.map (·.localName)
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
    let decode (ast : ESTree.Stmt) (exported : Bool) : Except StructuralRefusal LoweredUnit := do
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
        sourceItems := sourceItems.set! i (.executable (.block []) j.item .concrete)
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
        let lowered ← decode (.declaration declaration) true
        let s ← (namespaceCaptures namespaces.toList lowered.statement).mapError StructuralRefusal.unclassified
        templates := templates ++ lowered.templates.toArray
        sourceItems := sourceItems.set! i (.executable s (.statement (.declaration declaration)) lowered.disposition)
        executables := executables + 1
        for name in lowered.bindings do
          exports := exports.push { publicName := name, localName := name }
    | .exportDefault d =>
      let unitOrigin ← origin
      let lowered :=
        format.lowerDefault profile names declaring unitOrigin
          (provider.map fun referrer => (referrer, unitOrigin - base)) d
      let (s, name, sites, disposition) ←
        lowered.mapError (StructuralRefusal.mapReason fun why => s!"statement {i}: {why}")
      let s ← (namespaceCaptures namespaces.toList s).mapError StructuralRefusal.unclassified
      templates := templates ++ sites.toArray
      sourceItems := sourceItems.set! i (.executable s j.item disposition)
      executables := executables + 1
      exports := exports.push { publicName := "default", localName := name }
    | .exportAll _ =>
      throw (.unclassified s!"statement {i}: unsupported statement ExportAllDeclaration")
    | .statement stmt =>
      let lowered ←
        (decode stmt false).mapError (StructuralRefusal.mapReason fun why => s!"statement {i}: {why}")
      let s ← (namespaceCaptures namespaces.toList lowered.statement).mapError StructuralRefusal.unclassified
      templates := templates ++ lowered.templates.toArray
      sourceItems := sourceItems.set! i (.executable s j.item lowered.disposition)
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
def sameSiteSyntax (source emitted : ESTree.ModuleItem) (sourcePath emittedPath : String)
    (staticResolve := false) : Bool :=
  unitSyntax (unwrapExportedDeclaration source) (importer := sourcePath) (staticResolve := staticResolve) ==
    unitSyntax (unwrapExportedDeclaration emitted) (importer := emittedPath) (staticResolve := staticResolve)

/-- Lower linked output syntax using its original executable ordinals. Imports
and exports come from the syntax, and the body must account for every ordinal.
When the operation checker supplies its original nodes, independently check the
reparsed scope-annotated syntax of opaque statements and moved closures against
the original unit at each ordinal. Only operations output may reference template
sites, which keep their original bindings; the checker installs the registry. -/
def parseLinkedModuleWithOrdinals (name : String) (nodes : Array ESTree.TopLevel) (ids : List Nat)
    (profile : HostProfile := .openWorldReferences) (sourceNodes : Option OriginalUnits := none)
    (pinned := false) (sharedMeta : List SharedMeta := []) (staticResolve := false) : Except String Module := do
  if SplitPlan.hostModuleName name then
    let [id] := ids | throw s!"{name}: expected one host module unit"
    let some original := sourceNodes | throw s!"{name}: missing host module source rows"
    let m ← HostModule.decode name id nodes
    for (node, i) in nodes.zipIdx do
      unless original.paths[id + i]? == some name && original.nodes[id + i]? == some node do
        throw s!"{name}: host module differs from original at unit {id + i}"
    return m
  let (location, shared) := ModuleLocation.ofModule sharedMeta name staticResolve nodes
  let format := if sourceNodes.isSome then BodyFormat.operations location pinned shared else .linked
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
          unitSyntax actual (importer := name) (staticResolve := location.staticResolve) ==
            unitSyntax (unwrapExportedDeclaration expected.item)
              (importer := origin) (staticResolve := location.staticResolve) do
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
      (ESTree.Units.nodes file).mapError fun why => StructuralRefusal.unclassified s!"{name}: {why}"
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
  let collecting := p.modules.map fun m => (m, Task.spawn fun _ => m.body.flatMap fun (_, stmt) => stmt.free)
  let free := collecting.map fun (m, names) => (m, names.get)
  let used := Std.HashSet.ofList (free.flatMap Prod.snd)
  let live :=
    (sites.filter fun site => used.contains site.binding).mergeSort fun a b =>
      decide (a.unit < b.unit || (a.unit == b.unit && a.part ≤ b.part))
  if live.isEmpty then
    return p
  let names := live.map TemplateSite.binding
  let table := Std.HashSet.ofList names
  let regions := p.regions
  let mut body := #[]
  for site in live do
    let segments := site.quasis
    if segments.isEmpty then
      throw "empty tagged template"
    let mut raw := #[]
    let mut cooked := #[]
    for q in segments do
      unless q.rawWellFormed do
        throw "tagged template contains an isolated UTF-16 surrogate"
      raw := raw.push (.str q.raw)
      cooked := cooked.push (match ← FromESTree.cookedText q with
        | none => Expr.undef
        | some text => .str text)
    let array :=
      Expr.prim (.templateArray true) (.prim (.templateArray false) raw.toList :: cooked.toList)
    body := body.push (regions + body.size, Stmt.decl .const site.binding array)
  let registry : Module := ⟨provider, [], body.toList, names.map fun name => { publicName := name, localName := name }⟩
  let modules :=
    free.map fun (m, free) =>
      let needs := (free.filter table.contains).eraseDups
      if needs.isEmpty then m
      else
        { m with
          imports :=
            { source := provider, names := needs.map fun name => { imported := name, localName := name } } :: m.imports }
  let modules := modules.map fun m =>
    if m.name == p.entry && !m.imports.any (·.source == provider) then
      { m with imports := { source := provider, names := [] } :: m.imports }
    else m
  return { p with modules := registry :: modules }

private def explain : Abort → String
  | .resource bound => (UnknownReason.resource bound).message
  | .error _ why | .unknown why => why

private def scopes (p : Program) : Except String (List (Module × Env)) := do
  unless p.evalOrder.Perm (p.modules.map (·.name)) do
    throw "linked files are missing or unreachable from the entry"
  let .ok frames _ := declareTops (W := World.probe) p.tops (initialState World.probe p.regions [])
    | throw "the linked linker could not allocate declaration cells"
  for m in p.modules do
    let locals := (m.scope frames).map Prod.fst
    unless (locals ++ m.imports.flatMap (fun i => i.names.map (·.localName))).Nodup do
      throw s!"{m.name}: repeated local or imported binding"
    unless (m.exports.map (·.publicName)).Nodup do
      throw s!"{m.name}: repeated exported name"
  let linked ← (p.scopes frames p.loaded).mapError explain
  for (m, env) in linked do
    for binding in m.exports do
      unless (env.vars.lookup binding.localName).isSome do
        throw s!"{m.name}: unbound export {binding.publicName}"
  return linked

/-! The one-pass decoded source shape is available before construction-specific
coverage is enforced. Callers that need to distinguish an unsupported source
slot from a different route can inspect these nodes and classifications, then
check construction coverage without parsing the input again. -/

structure DecodedSource where
  nodes : Array ESTree.TopLevel
  program : Program
  source : Module
  singleton : program.modules = [source]
  localExports : List SplitPlan.LocalExportUnit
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
must obtain them from `ESTree.Units.checkedNodes`. -/
def decodeSingletonSourceNodes (nodes : Array ESTree.TopLevel) (entry : String) (importer := "bundle.mjs")
    (profile : HostProfile := .openWorldReferences) : Except String DecodedSource :=
  decodeSourceNodes .linked profile nodes entry importer

/-- Decode an unchanged operations module and report each executable source
unit's lowering decision. A refusal is a hard refusal and remains the `Except`
error. `unsupportedSyntax` records a failed concrete attempt whose opaque
fallback succeeded; `deliberatelyRetained` records a policy-selected fallback
that did not require such an attempt. -/
def decodeOperationsModuleWithDecisions (name : String) (nodes : Array ESTree.TopLevel) (base : Nat)
    (sharedMeta : List SharedMeta) (staticResolve := false) (profile : HostProfile := .openWorldReferences) :
    Except String (Module × List TemplateSite × Array (Nat × LoweringDisposition)) := do
  if SplitPlan.hostModuleName name then return (← HostModule.decode name base nodes, [], #[])
  let (location, shared) := ModuleLocation.ofModule sharedMeta name staticResolve nodes
  let parsed ← (parse (.operations location true shared) profile name nodes base).mapError StructuralRefusal.reason
  return (parsed.numbered name base, parsed.templates, parsed.loweringDispositions)

/-- Decode an unchanged member of an operations input graph. Its source slots
follow the preceding files in the graph-wide identity space. The graph checker
pins units with nonrelocatable `import()` or `import.meta` uses (see `BodyFormat.operations`).
The module's template sites are returned for `installTemplates`. -/
def decodeOperationsModule (name : String) (nodes : Array ESTree.TopLevel) (base : Nat) (sharedMeta : List SharedMeta)
    (staticResolve := false) (profile : HostProfile := .openWorldReferences) : Except String (Module × List TemplateSite) := do
  let (module, sites, _) ← decodeOperationsModuleWithDecisions name nodes base sharedMeta staticResolve profile
  return (module, sites)

/-- Select the captured member, the conditional writer calling it, and an exported
sequence-bodied wrapper calling the writer. Selection controls *which* source rows
to lower. The decoder keeps the original expressions, parameters and scopes. -/
private def fieldHelperRows? (nodes : Array ESTree.TopLevel) (exports : List ESTree.ExportBinding)
    (base : Nat) : Option (Std.HashSet Nat) := do
  let declarations := nodes.zipIdx.filterMap fun (node, i) => do
    let #[{ id := .identifier id, init := some e, .. }] := ESTree.Units.declarators node | none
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
      id.binding == some .module && id.name == writer && exports.any (·.localName == name)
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
    Except String (Program × List SplitPlan.LocalExportUnit) := do
  let decoded ← decodeSingletonSourceNodes (← ESTree.Units.nodes source) entry
  unless decoded.source.imports.isEmpty do
    throw "checked construction requires an import-free original"
  unless !decoded.hasTemplates do
    throw "checked construction does not install template objects"
  return (decoded.program, decoded.localExports)

/-- Project the program from the same source decoder for rules that do not use
standalone export-unit identities. -/
def decodeSingletonSource (source : ESTree.Program) (entry : String) : Except String Program :=
  Prod.fst <$> decodeSingletonSourceWithLocalExports source entry

/-- Lower and link an unsplit graph, by default as the `debundle` CLI does. Source ordinals
include the entry's import and export syntax. Provider ordinals follow the entry. -/
def program (source : ESTree.Program) (providers : ESTree.Files) (scripts : Std.HashSet (Nat × Nat))
    (entry : String := "main") (profile : HostProfile := .openWorldReferences) : Except String Program := do
  let nodes ← (ESTree.Units.nodes source).mapError id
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

end CoreJS.LinkedInput
