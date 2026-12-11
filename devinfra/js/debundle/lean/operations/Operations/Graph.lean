import Operations.PhysicalExecution
import Operations.PhysicalPresentation
import EsmSplit.CoreJS.ConstructedOutput
import Operations.ScheduleReport
import Operations.Move
import Operations.Rename
import EsmSplit.CoreJS.EntryExports
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.ModuleInput
import EsmSplit.CoreJS.ModuleLocation
import EsmSplit.CoreJS.Split
import EsmSplit.CoreJS.StandIn
import EsmSplit.ESTree.StandInSummary
import EsmSplit.ESTreeUnits

/-! Each original module owns a disjoint interval of source IDs. Its output
modules share that interval's AST and the original module's lexical scope. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A source-unit ordinal within one graph module. Move requests and CoreJS
still use `Nat` at their public boundaries; the graph planner keeps file-local
ordinals distinct from graph-wide identities while translating between them. -/
structure FileUnitOrdinal where
  value : Nat
  deriving Repr, BEq, Hashable, Inhabited

def FileUnitOrdinal.ofNat (value : Nat) : FileUnitOrdinal := ⟨value⟩

def FileUnitOrdinal.toNat (ordinal : FileUnitOrdinal) : Nat := ordinal.value

instance (value : Nat) : OfNat FileUnitOrdinal value where
  ofNat := ⟨value⟩

/-- A source-unit identity in the flattened graph passed to CoreJS. -/
structure GraphUnitId where
  value : Nat
  deriving Repr, BEq, Hashable, Inhabited

def GraphUnitId.ofNat (value : Nat) : GraphUnitId := ⟨value⟩

def GraphUnitId.toNat (unit : GraphUnitId) : Nat := unit.value

/-- The graph-wide identity of a module-local source-unit ordinal. -/
def GraphUnitId.forOrdinal (base : GraphUnitId) (ordinal : FileUnitOrdinal) : GraphUnitId :=
  ⟨base.value + ordinal.value⟩

/-- The ordinal of `unit` within the `unitCount` identities beginning at
`base`, if it belongs to that bounded interval. -/
def GraphUnitId.localOrdinal (unit base : GraphUnitId) (unitCount : Nat) : Option FileUnitOrdinal :=
  if base.value ≤ unit.value then
    let offset := unit.value - base.value
    if offset < unitCount then some ⟨offset⟩ else none
  else none

def GraphUnitId.advance (unit : GraphUnitId) (count : Nat) : GraphUnitId :=
  ⟨unit.value + count⟩

/-- Convert CoreJS's flattened IDs into file-local source-unit ordinals,
checking the graph offset and the file's upper bound in one place. -/
def graphUnitsToFileOrdinals (base : GraphUnitId) (unitCount : Nat)
    (body : List (Nat × CoreJS.Stmt)) : Except String (List (FileUnitOrdinal × CoreJS.Stmt)) := do
  body.mapM fun (id, stmt) => do
    let some ordinal := GraphUnitId.localOrdinal (GraphUnitId.ofNat id) base unitCount
      | throw s!"graph unit {id} is outside module base {base.toNat} and its {unitCount} source units"
    return (ordinal, stmt)

/-- Units that should execute in a fresh module at their existing startup positions. -/
structure StartupPhase where
  target : String
  units : List Nat
  deriving Repr

def StartupPhase.move (source : String) (phase : StartupPhase) : MoveOperation :=
  ⟨source, phase.target, phase.units, .declared []⟩

/-- One entry of an operation log. A batch applies its moves, in order, as one
checked transition: only the layout after its last move is checked. Its
`imports` declare the import lists of modules that exist before it
(`GraphPart.declared`); a move declares its new target's list (`ImportOrder.declared`). -/
inductive Operation where
  | move (m : MoveOperation)
  | phases (source : String) (phases : List StartupPhase)
  | rename (r : RenameOperation)
  | batch (moves : List MoveOperation) (imports : List (String × List String))

/-- The current modules an operation names, in order. -/
def Operation.modules : Operation → List String
  | .phases source _ => [source]
  | .move m => [m.source]
  | .rename r => [r.module]
  | .batch moves _ => moves.map (·.source)

/-- The modules an operation creates. -/
def Operation.targets : Operation → List String
  | .phases _ stages => stages.map (·.target)
  | .move m => [m.target]
  | .rename _ => []
  | .batch moves _ => moves.map (·.target)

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

/-- The checker phase that determines whether an authored-import hint would be redundant. -/
inductive RefusalKind where
  | importList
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
  let disposition := if r.primaryCause == .dependencyRefused then "blocked" else "unproved"
  ("reason", .str r.reason) ::
    (r.implicated.map fun moves => [("implicated", Lean.toJson moves)]).getD [] ++
    [("primaryCause", .str r.primaryCause.label), ("disposition", .str disposition)] ++
    (if dependencies.isEmpty then [] else [("missingDependencies", .arr dependencies.toArray)]) ++
    (r.scheduleFailure.map fun detail => [("scheduleFailure", detail.toJson)]).getD []

/-- A refused operation and its number (from 1) in the log. -/
structure LogRefusal where
  operation : Nat
  refusal : Refusal

instance : ToString LogRefusal := ⟨fun r => s!"operation {r.operation}: {r.refusal.reason}"⟩

structure GraphModule where
  name : String
  ast : ESTree.Program
  source : String
  nodes : Array ESTree.TopLevel
  writtenImports : Option (List String) := none
  constructorOffsets : Option (Array Nat) := none

def GraphModule.fromAST (name : String) (ast : ESTree.Program)
    (writtenImports : Option (List String) := none) (constructorOffsets : Option (Array Nat) := none) :
    Except String GraphModule := do
  let some source := ast.sourceText | throw "missing source text"
  return { name, ast, source, nodes := ← ESTreeUnits.checkedNodes ast source, writtenImports, constructorOffsets }

/-- Resolve only ordinary static requests from the parsed source, with the same
URL rules the linker will use. The host must load the source and emitted files
as ES modules. Reject unsupported paths before opening them. -/
def GraphModule.dependencies (file : GraphModule) : Except String (List String) := do
  let mut deps := #[]
  for node in file.nodes do
    match node.item with
    | .import_ d =>
      let req ← ModuleInput.importDecl file.name d
      validateModulePaths [req.source]
      unless req.source.endsWith ".mjs" || req.source.endsWith ".js" do
        throw s!"expected a local .mjs or .js dependency: {req.source}"
      deps := deps.push req.source
    | .exportAll _ => throw "unsupported re-export from another module"
    | .exportNamed d =>
      if d.source.isSome then throw "unsupported re-export from another module"
    | _ => pure ()
  return deps.toList

/-- Resolvable relative string-literal `import()` targets in one source unit. Unresolvable requests
are deferred to CoreJS, which stops modeling if the request is reached. Other requests stay under
the deployment premise in the README's dynamic import section. -/
private partial def literalDynamicTargets (importer : String) (n : ESTree.Node) :
    Except String (List String) := do
  let own ← if let .expr (.importCall (.literal l) _) := n then do
      let request ← ESTreeName.stringLiteral l
      if request.startsWith "./" || request.startsWith "../" then
        pure (ModuleInput.resolve importer request).toOption.toList
      else pure []
    else pure []
  return own ++ (← n.children.toList.flatMapM (literalDynamicTargets importer))

/-- Whether any original unit uses `import()` or `import.meta`, and the targets of
relative string-literal `import()` requests. -/
structure LocationUses where
  dependent : Bool := false
  targets : List String := []

/-- `files` pairs each original module path with its units. -/
def LocationUses.scan (files : List (String × Array ESTree.TopLevel)) : Except String LocationUses := do
  let mut uses : LocationUses := {}
  for (name, nodes) in files do
    for node in nodes do
      let node := ESTree.Node.ofModuleItem node.item
      if ModuleLocation.dependent [] node then
        uses := { dependent := true, targets := uses.targets ++ (← (literalDynamicTargets name node).mapError
          fun why => s!"{name}: {why}") }
  return uses

/-- `existing` lists the requested targets that already exist next to the
input. An input that uses `import()` or `import.meta` may request them at run
time, so it refuses those targets and the targets of its literal requests. -/
def LocationUses.checkTarget (uses : LocationUses) (existing : List String) (target : String) :
    Except String Unit := do
  if uses.dependent && existing.contains target then
    throw s!"the operation target `{target}` already exists beside the input, and a dynamic request may load it"
  if uses.targets.contains target then
    throw s!"the operation target `{target}` is requested by import()"

/-- Require all modules to participate in the loader's evaluation schedule.
Import cycles are admitted: the linked model evaluates them in ECMA-262 order
("Programs" in `CoreJS/Eval.lean`), and each move compares the actual linked
schedules, so a read that a cycle would run before its binding's
initialization is refused there. -/
private def checkGraph (program : Program) : Except String Unit := do
  let names := program.modules.map (·.name)
  unless names.Nodup && decide (program.evalOrder.Perm names) do
    throw "static graph has missing or unreachable modules"
  for m in program.modules do
    for req in m.imports do
      unless names.contains req.source do throw s!"{m.name}: missing static provider {req.source}"

/-- The planner's row for each node of `file`, inside the original lexical
scope of `original`, whose unit IDs start at `base`. -/
private def summarizeNodes (file : GraphModule) (base : GraphUnitId) (original : CoreJS.Module) :
    Except String (Array EsmSplit.Stmt) := do
  let rowList ← graphUnitsToFileOrdinals base file.nodes.size original.body
  let rows := Std.HashMap.ofList rowList
  let mut summaries : Array EsmSplit.Stmt := #[]
  for (node, i) in file.nodes.zipIdx do
    let summary ← match rows[FileUnitOrdinal.ofNat i]? with
      | some stmt => pure (summarizeUnit [] node stmt)
      | none => do
        unless node.item matches .import_ _ | .exportNamed { declaration := none, .. } do
          throw s!"unsupported omitted source node {i}"
        pure default
    summaries := summaries.push summary
  return summaries

/-- Original syntax, its offset in the authenticated node array, and the current
owners of its executable rows. Each worker has exactly one source file. -/
structure GraphPart where
  file : GraphModule
  base : GraphUnitId
  original : CoreJS.Module
  modules : List CoreJS.Module
  /-- `summarizeNodes`, shared by every move out of this part. -/
  summaries : Thunk (Except String (Array EsmSplit.Stmt)) :=
    Thunk.mk fun _ => summarizeNodes file base original
  /-- The module uses a stand-in: it cannot be a move's source, and its output is its input bytes. -/
  standIn : Bool := false
  /-- Display names of the original module's bindings, shared by every module split from it. -/
  renames : Renames := []
  /-- Declared import lists of this part's modules: each module's static imports, in order.
  An entry the module does not read is a bare import. Planning keeps them, and
  `GraphState.settle` refuses a layout whose dependencies a list does not cover. -/
  declared : Std.HashMap String (List String) := {}
  /-- The `import.meta` keys a host promise makes absent in this module (`ModuleLocation.absentImportMetaKeys`). -/
  absent : List String := []
  emptyMap : Bool := false

private def GraphPart.location (part : GraphPart) : ModuleInput.Location :=
  ⟨part.file.name, part.emptyMap⟩

/-- Plan `spec` inside the original lexical scope of `part` and build its
modules. `priority` orders a module's imports; `retain` says whether a module
keeps the earlier requests it no longer uses; `exact` is a target whose import
list is checked exactly. -/
private def GraphPart.build (part : GraphPart) (spec : EsmSplit.Spec)
    (priority : String → List String) (retain : String → Bool) (exact : Option MoveOperation) :
    Except String (List CoreJS.Module) := do
  -- The extra planner row keeps the public interface in the original module,
  -- even for moved inline exports.
  let rowList ← graphUnitsToFileOrdinals part.base part.file.nodes.size part.original.body
  let rows := Std.HashMap.ofList rowList
  let summaries ← part.summaries.get
  let interface := summaries.size
  let publicRow : EsmSplit.Stmt := {
    src := ""
    lazy := part.original.exports.map Prod.snd
    exports := part.original.exports.map fun (pub, loc) => (pub, some loc) }
  let bundle : EsmSplit.Bundle := summaries.toList ++ [publicRow]
  let spec := { spec with modules := spec.modules.map fun (owner, units) =>
    (owner, if owner == spec.entry then units ++ [.stmt interface] else units) }
  let plan := EsmSplit.mkPlan bundle spec
  let rowsOf := bundle.toArray
  let modules ← plan.mods.mapM fun planned => do
    -- `moduleOfIndexed (localRows part.original)`, looking rows up by ID.
    let m := { moduleOfIndexed [] bundle plan planned with
      body := planned.stmts.filterMap fun id =>
        rows[FileUnitOrdinal.ofNat id]?.map fun stmt => (id, stmt) }
    -- A worker borrows only the original import bindings its body uses,
    -- directly from their providers (including default and aliased imports).
    -- Only workers need the names their bodies use: the original module, which
    -- holds most of the chunk, keeps its imports.
    let mut external := part.original.imports
    if m.name != part.file.name then
      let used : Std.HashSet Name :=
        m.body.foldl (fun used (_, stmt) => used.insertMany stmt.free) {}
      external := []
      for provider in (part.original.imports.map (·.source)).eraseDups do
        let names := (part.original.imports.filter (·.source == provider)).flatMap (·.names)
        let selected := names.filter fun (_, loc) => used.contains loc
        unless selected.isEmpty do
          external := external ++ [⟨provider, selected⟩]
    let priority := priority m.name
    let named := external ++ m.imports
    let retained : List CoreJS.Import :=
      if retain m.name then
        priority.eraseDups.filterMap fun source =>
          if named.any (·.source == source) then none else some ⟨source, []⟩
      else []
    let imports := EsmSplit.sortBy (fun (req : CoreJS.Import) => priority.idxOf req.source)
      (named ++ retained)
    if let some request := exact then
      if m.name == request.target then request.checkImportOrder { m with imports }
    let imported := imports.flatMap fun req => req.names.map Prod.snd
    for (id, _) in m.body do
      if let some name := (rowsOf.getD id default).assigns.find? imported.contains then
        throw s!"unit {id} would introduce an assignment to imported binding {name}"
    return { m with imports, body := m.body.map fun (i, stmt) =>
      ((GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat i)).toNat, stmt) }
  -- Keep every other unit that uses `import()` or `import.meta` at its original module path.
  for m in modules do
    if m.name != part.file.name then
      for (id, stmt) in m.body do
        let some ordinal := GraphUnitId.localOrdinal (GraphUnitId.ofNat id) part.base part.file.nodes.size
          | throw s!"graph unit {id} is outside module base {part.base.toNat} and its {part.file.nodes.size} source units"
        if part.file.nodes[ordinal.toNat]?.any fun node =>
            originalPathRequirement part.location part.absent node stmt matches some .locationSensitive then
          throw s!"unit {ordinal.toNat} uses import() or import.meta and must stay in {part.file.name}"
  return modules

/-- The part's modules with local unit IDs, as the planner sees them. -/
private def GraphPart.current (part : GraphPart) : Except String Program := do
  let modules ← part.modules.mapM fun m => do
    let rows ← graphUnitsToFileOrdinals part.base part.file.nodes.size m.body
    let body := rows.map fun (ordinal, stmt) => (ordinal.toNat, stmt)
    return { m with body }
  return ⟨part.file.name, modules⟩

/-- With `retainRequests`, a module keeps every module it requested before the
move, as a side-effect import where it no longer uses a binding. Its last named
use may have moved into a later worker, which would otherwise load that module
after the modules this one still requests directly. -/
private def GraphPart.move (part : GraphPart) (current : Program) (request : MoveOperation)
    (retainRequests : Bool) : Except String GraphPart := do
  let modules ← part.build (placement current request)
    (fun name => (part.declared[name]?).getD (request.importPriority current name))
    (fun name => retainRequests && name != request.target && !part.declared.contains name)
    (if request.importOrder matches .exact _ then some request else none)
  let declared := match request.importOrder with
    | .declared order => part.declared.insert request.target order
    | .exact _ => part.declared
  return { part with modules, declared }

/-- `requests`, each moving units out of the part's original module and
declaring its import list, planned at once. Every other module of the part
has a declared list (the caller checks), so each module's import order is
its list at every step of `GraphPart.move`, nothing is retained, and the last
step's placement is the one below: `move` applied in order gives these
modules. Each request's selection was checked against the layout it would
see (`GraphState.planDeclared?`). -/
private def GraphPart.moveAll (part : GraphPart) (requests : List MoveOperation) :
    Except String GraphPart := do
  let current ← part.current
  let moved : Std.HashSet FileUnitOrdinal := requests.foldl (fun s r =>
    s.insertMany (r.units.map FileUnitOrdinal.ofNat)) {}
  let spec : EsmSplit.Spec :=
    { entry := current.entry
      modules := (current.modules.map fun m =>
        (m.name, m.body.filterMap fun (id, _) =>
          if m.name == part.file.name && moved.contains (FileUnitOrdinal.ofNat id) then none
          else some (Selector.stmt id))) ++
        requests.map fun r => (r.target, r.units.map .stmt) }
  let declared := requests.foldl (fun d r => d.insert r.target r.importOrder.order) part.declared
  let modules ← part.build spec (fun name => (declared[name]?).getD []) (fun _ => false) none
  return { part with modules, declared }

/-- Graph modules in reading order, each decoded at its offset in the
graph-wide identity space. Decoding a module as soon as it is read lets an
unsupported unit refuse before the rest of the graph is parsed. -/
structure GraphInput where
  files : Array (GraphModule × CoreJS.Module × List LinkedInput.TemplateSite) := #[]
  /-- Next graph-wide identity available when another file is decoded. -/
  nextUnit : GraphUnitId := GraphUnitId.ofNat 0
  /-- Names of the files that use stand-ins. -/
  standIns : List String := []
  /-- `import()` and `import.meta` uses supplied by the stand-in summaries. -/
  standInUses : LocationUses := {}
  /-- The `import.meta` keys the host promises make absent (`HostPromise.importMetaAbsentKeys`); each module
  decodes with those its own code cannot add (`ModuleLocation.absentImportMetaKeys`). -/
  absentKeys : List String := []
  emptyMap : Bool := false

/-- Executable units that the move guard keeps at the original module path. -/
def GraphInput.originalPathUnits (input : GraphInput) (file : GraphModule)
    (rows : List (FileUnitOrdinal × CoreJS.Stmt)) : List Nat :=
  let absent := ModuleLocation.absentImportMetaKeys input.absentKeys file.nodes
  let origin : ModuleInput.Location := ⟨file.name, input.emptyMap⟩
  rows.filterMap fun (ordinal, stmt) => do
    let node ← file.nodes[ordinal.toNat]?
    let _ ← originalPathRequirement origin absent node stmt
    some ordinal.toNat

def GraphInput.push (input : GraphInput) (file : GraphModule) : Except String GraphInput := do
  let (original, sites) ← (LinkedInput.decodeOperationsModule file.name file.nodes input.nextUnit.toNat input.absentKeys input.emptyMap).mapError
    fun why => s!"{file.name}: {why}"
  return { input with
    files := input.files.push (file, original, sites),
    nextUnit := input.nextUnit.advance file.nodes.size }

/-- An untouched module has either a single opaque placeholder or the actual source
nodes when its imported field helper and captured member lower selectively. -/
def GraphInput.pushStandIn (input : GraphInput) (name : String) (summary : ESTree.StandInSummary.Summary) :
    Except String (GraphInput × List String) := (do
  let source := summary.sourceText
  let original ← StandIn.ofSummary name summary input.nextUnit.toNat
  let mut deps := #[]
  for req in original.imports do
    validateModulePaths [req.source]
    unless req.source.endsWith ".mjs" || req.source.endsWith ".js" do
      throw s!"expected a local .mjs or .js dependency: {req.source}"
    deps := deps.push req.source
  let targets ← summary.dynamicImports.mapM fun request =>
    (ModuleInput.resolve name request).mapError fun why => s!"dynamic import {request}: {why}"
  let uses := input.standInUses
  let uses : LocationUses :=
    { dependent := uses.dependent || summary.dependent
      targets := uses.targets ++ targets }
  let detailed := do
    let program ← summary.helperProgram
    guard (program.sourceText == some source)
    let file ← (GraphModule.fromAST name program (some [])).toOption
    let modeled ← LinkedInput.decodeFieldHelperStandIn? original file.nodes input.nextUnit.toNat
    return (file, modeled)
  let (file, original) := detailed.getD <|
    (⟨name, { body := #[], sourceType := .module, sourceText := source }, source, #[default], none, none⟩, original)
  let next : GraphInput :=
    { input with
      files := input.files.push (file, original, []),
      nextUnit := input.nextUnit.advance file.nodes.size,
      standIns := input.standIns ++ [name], standInUses := uses }
  return (next, deps.toList)).mapError
  fun why => s!"{name}: {why}"

/-- The physical program that readback must reconstruct and the installation
of its template registry used by the checked linker. -/
structure OrderedOutput (raw : Program) where
  baseline : Program
  templates : List LinkedInput.TemplateSite
  proof : ∃ source candidate, LinkedInput.installTemplates baseline templates = .ok source ∧
    LinkedInput.installTemplates raw templates = .ok candidate ∧ OrderedLinks source candidate

theorem OrderedOutput.readback {raw : Program} (output : OrderedOutput raw)
    {actual : Except String Program} (read : actual = .ok raw) :
    ∃ source candidate, LinkedInput.installTemplates output.baseline output.templates = .ok source ∧
      (actual >>= (LinkedInput.installTemplates · output.templates)) = .ok candidate ∧ OrderedLinks source candidate := by
  rw [read]
  exact output.proof

/-- Equal runs of the installed original and candidate at every bound, in each world that keeps
`promises`. A run the model stops on is equal only with the same complete state at the stop, so
an exchange that separates the two orders before a stop does not qualify. -/
abbrev EqualRuns (promises : List HostPromise) (source candidate : Program) : Prop :=
  Strength.Holds .runs (HostPromise.Worlds promises) source candidate

/-- The readback target for a layout that changes statement order under an all-outcomes proof. -/
structure ExactOutput (raw : Program) where
  promises : List HostPromise
  baseline : Program
  templates : List LinkedInput.TemplateSite
  proof : ∃ source candidate, LinkedInput.installTemplates baseline templates = .ok source ∧
    LinkedInput.installTemplates raw templates = .ok candidate ∧ EqualRuns promises source candidate

theorem ExactOutput.readback {raw : Program} (output : ExactOutput raw)
    {actual : Except String Program} (read : actual = .ok raw) :
    ∃ source candidate, LinkedInput.installTemplates output.baseline output.templates = .ok source ∧
      (actual >>= (LinkedInput.installTemplates · output.templates)) = .ok candidate ∧
      EqualRuns output.promises source candidate := by
  rw [read]
  exact output.proof

namespace StockReadback

def originalDecoder (baseline : Program) (templates : List LinkedInput.TemplateSite) (sources : PhysicalContext.Sources)
    (pinned absentKeys : List String) (emptyMap : Bool) : PhysicalPresentation.Decoder := fun files => do
  let input ← PhysicalContext.sourceUnits sources files pinned
  let ⟨_original⟩ ← ConstructedOutput.checkConstructedOutput files baseline .openWorldReferences
    (some ⟨input.nodes, input.paths⟩) pinned [] absentKeys emptyMap
  return (baseline, ← LinkedInput.installTemplates baseline templates)

def emittedDecoder (raw : Program) (pinned absentKeys : List String) (emptyMap : Bool) :
    PhysicalPresentation.Decoder := fun files => do
  let placement := raw.modules.map fun m => (m.name, m.body.map Prod.fst)
  let printed ← LinkedInput.decodePhysicalNames files raw.entry placement pinned absentKeys emptyMap
  return (printed, printed)

/-- Publisher evidence for this actual canonical decode result and these exact source trees.
`Agrees` relates the installed canonical programs: `OrderedLinks`, or `EqualRuns` for a layout
that changes statement order. The syntax witness resolves physical names. -/
structure Certificate (raw baseline : Program) (templates : List LinkedInput.TemplateSite)
    (Agrees : Program → Program → Prop) (actual : Except String Program)
    (original emitted : PhysicalContext.Sources) (display : PhysicalPresentation.Display)
    (policy : PhysicalPresentation.ImportPolicy) (pinned absentKeys : List String) (emptyMap : Bool) : Prop where
  decoded : actual = .ok raw
  agreement : ∃ source candidate, LinkedInput.installTemplates baseline templates = .ok source ∧
    (actual >>= (LinkedInput.installTemplates · templates)) = .ok candidate ∧ Agrees source candidate
  physical : PhysicalPresentation.Readback original emitted (originalDecoder baseline templates original pinned absentKeys emptyMap)
    (emittedDecoder raw pinned absentKeys emptyMap) display policy

def check {raw baseline actual} {templates : List LinkedInput.TemplateSite} {Agrees : Program → Program → Prop}
    (agreement : ∃ source candidate, LinkedInput.installTemplates baseline templates = .ok source ∧
      (actual >>= (LinkedInput.installTemplates · templates)) = .ok candidate ∧ Agrees source candidate)
    (decoded : actual = .ok raw)
    (original emitted : PhysicalContext.Sources) (display : PhysicalPresentation.Display)
    (policy : PhysicalPresentation.ImportPolicy) (pinned absentKeys : List String) (emptyMap : Bool) :
    Except String (PLift (Certificate raw baseline templates Agrees actual original emitted display policy pinned absentKeys emptyMap)) := do
  let ⟨physical⟩ ← PhysicalPresentation.checkReadback original emitted (originalDecoder baseline templates original pinned absentKeys emptyMap)
    (emittedDecoder raw pinned absentKeys emptyMap) display policy
  return ⟨decoded, agreement, physical⟩

/-- The report can outlive the layout's dependent type. Its counts remain attached to the proof
of the concrete stock publication that produced them; the proof fields erase at runtime. -/
structure Receipt where
  units : Nat
  modules : Nat
  authoredNames : Nat
  witnessed : ∃ (raw baseline : Program) (templates : List LinkedInput.TemplateSite)
    (Agrees : Program → Program → Prop) (actual : Except String Program)
    (original emitted : PhysicalContext.Sources) (display : PhysicalPresentation.Display)
    (policy : PhysicalPresentation.ImportPolicy) (pinned absentKeys : List String) (emptyMap : Bool),
    Certificate raw baseline templates Agrees actual original emitted display policy pinned absentKeys emptyMap ∧
    units = (raw.modules.map (·.body.length)).sum ∧ modules = emitted.size ∧
    authoredNames = (display.map (·.2.length)).sum

def Certificate.receipt {raw baseline templates Agrees actual original emitted display policy pinned absentKeys emptyMap}
    (proof : Certificate raw baseline templates Agrees actual original emitted display policy pinned absentKeys emptyMap) : Receipt :=
  ⟨(raw.modules.map (·.body.length)).sum, emitted.size, (display.map (·.2.length)).sum,
    raw, baseline, templates, Agrees, actual, original, emitted, display, policy, pinned, absentKeys, emptyMap, proof, rfl, rfl, rfl⟩

/-- Independent of any evaluator: in every world and display the two programs link to the same
post-hoist state and the same ordered executable statements over the same cells. A statement the
model cannot evaluate is the same statement on both sides. -/
theorem Certificate.links {raw baseline templates actual original emitted display policy pinned absentKeys emptyMap}
    (proof : Certificate raw baseline templates OrderedLinks actual original emitted display policy pinned absentKeys emptyMap) :
    ∃ source candidate, LinkedInput.installTemplates baseline templates = .ok source ∧
      (actual >>= (LinkedInput.installTemplates · templates)) = .ok candidate ∧
      ∀ {w : World} {shown : Display} (a : CoreJS.LinkedBehavior.CheckedLink source w shown)
        (b : CoreJS.LinkedBehavior.CheckedLink candidate w shown),
        a.ready = b.ready ∧ (unitsOf a.linked).isEmpty = (unitsOf b.linked).isEmpty ∧
        CoreJS.HoistedFunctionLink.executableSchedule a.linked =
          CoreJS.HoistedFunctionLink.executableSchedule b.linked := by
  obtain ⟨source, candidate, hs, ht, links⟩ := proof.agreement
  exact ⟨source, candidate, hs, ht, fun a b => links.linked a b⟩

/-- CoreJS runs that return or throw agree in every world. The certificate ties both programs to
the supplied bytes under `display`, so a host that reads a renamed function's `name` or source
text sees the same answer in both only under that shared display. Says nothing about a run the
model stops on; `Certificate.links` covers those. -/
theorem Certificate.execution {raw baseline templates actual original emitted display policy pinned absentKeys emptyMap}
    (proof : Certificate raw baseline templates OrderedLinks actual original emitted display policy pinned absentKeys emptyMap) :
    ∃ source candidate, LinkedInput.installTemplates baseline templates = .ok source ∧
      (actual >>= (LinkedInput.installTemplates · templates)) = .ok candidate ∧
      PhysicalContext.Execution source candidate := by
  obtain ⟨source, candidate, hs, ht, links⟩ := proof.agreement
  exact ⟨source, candidate, hs, ht, PhysicalContext.Execution.ofOrdered links⟩

/-- A layout that changes statement order: equal runs at every bound in each promised world. -/
theorem Certificate.equalRuns {promises raw baseline templates actual original emitted display policy pinned absentKeys emptyMap}
    (proof : Certificate raw baseline templates (EqualRuns promises) actual original emitted display policy pinned absentKeys emptyMap) :
    ∃ source candidate, LinkedInput.installTemplates baseline templates = .ok source ∧
      (actual >>= (LinkedInput.installTemplates · templates)) = .ok candidate ∧
      ∀ w, HostPromise.Worlds promises w → ∀ shown n, runProgram w shown n source = runProgram w shown n candidate :=
  proof.agreement

end StockReadback

structure CheckedGraph where
  program : Program
  parts : List GraphPart
  nodes : Array ESTree.TopLevel
  ordered : Option (OrderedOutput program) := none
  exact : Option (ExactOutput program) := none

/-- In the linked graph, each original module's public names resolve to its
original live cells, including when a generated module now owns a cell. -/
def PreservesPublicExports (originals : List CoreJS.Module) (source candidate : Program) : Prop :=
  ∀ {w : World} {display : Display} (before : CheckedLink source w display)
    (after : CheckedLink candidate w display) (original : CoreJS.Module),
    original ∈ originals →
    ∀ cells, EntryExports.resolve original.name before.linked = .ok cells →
      ∃ published, EntryExports.resolve original.name after.linked = .ok published ∧ cells.Perm published

private theorem linkedScopes_eq {p : Program} {w : World} {display : Display}
    (a b : CheckedLink p w display) : a.linked = b.linked := by
  have same := a.equation.symm.trans b.equation
  simp only [Res.ok.injEq] at same
  exact same.1

private theorem preservesPublicExports_refl (originals : List CoreJS.Module) (program : Program) :
    PreservesPublicExports originals program program := by
  intro w display before after original _ cells resolved
  exact ⟨cells, by rwa [linkedScopes_eq after before], .refl _⟩

/-- A checked layout of the graph and its guarantee against `baseline` in every
world that satisfies `promises` (`checkLinkedMove`). Both programs include
the template objects' provider. -/
structure CheckedLayout (promises : List HostPromise) (baseline : Program)
    (originals : List CoreJS.Module) (templates : List LinkedInput.TemplateSite) where
  raw : Program
  installed : Program
  installation : LinkedInput.installTemplates raw templates = .ok installed
  strength : Strength
  holds : strength.Holds (HostPromise.Worlds promises) baseline installed
  ordered : Option (PLift (OrderedLinks baseline installed)) := none
  publicExports : PreservesPublicExports originals baseline installed
  allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none

/-- The link of the original graph, and its incoming-region index once a check
needs it: every check links the same original program. -/
structure OriginalLink (p : Program) where
  link : CheckedLink p World.probe []
  incoming : Thunk (Option (IncomingRegions link.ready))

/-- The graph between operations. Every check compares the current layout,
`parts`, with the original one, `before` (`installed` with template objects),
so a state depends only on the operations that were applied to it. `layout`
is the guarantee of the last check. -/
structure GraphState where
  /-- The host promises that every move check assumes (`checkLinkedMove`). -/
  promises : List HostPromise
  entry : String
  nodes : Array ESTree.TopLevel
  parts : Array GraphPart
  templates : List LinkedInput.TemplateSite
  uses : LocationUses
  before : Program
  installed : Program
  installation : LinkedInput.installTemplates before templates = .ok installed
  /-- The link of `installed`, shared by every check: each links the same program. -/
  originalLink : Except String (OriginalLink installed)
  /-- Source declarations shared by candidate links. Each link allocates its own cells. -/
  bindings : Thunk BindingCache
  layout : CheckedLayout promises installed before.modules templates

/-- The source file, local ordinal, and node for a graph-wide unit. -/
structure GraphUnitSource where
  module : String
  ordinal : FileUnitOrdinal
  node : ESTree.TopLevel

private def GraphState.locatePartUnit (state : GraphState) (unit : GraphUnitId) :
    Option (GraphPart × FileUnitOrdinal) :=
  state.parts.toList.findSome? fun part =>
    (unit.localOrdinal part.base part.file.nodes.size).map fun ordinal => (part, ordinal)

/-- The source file and its local ordinal for a graph-wide unit. -/
def GraphState.locateUnit (state : GraphState) (unit : GraphUnitId) : Option (String × FileUnitOrdinal) :=
  (state.locatePartUnit unit).map fun (part, ordinal) => (part.file.name, ordinal)

/-- Resolve the source node for a graph-wide unit, using the same bounded
module scan as `locateUnit`. -/
def GraphState.locateUnitSource (state : GraphState) (unit : GraphUnitId) : Except String GraphUnitSource := do
  let some (part, ordinal) := state.locatePartUnit unit
    | throw s!"no source for scheduled unit {unit.toNat}"
  let some node := part.file.nodes[ordinal.toNat]?
    | throw "invalid source ordinal"
  return { module := part.file.name, ordinal, node }

/-- Every accepted operation, a batch included, preserves the original graph. -/
theorem GraphState.preservesBaseline (state : GraphState) :
    Preserves (HostPromise.Worlds state.promises) state.installed state.layout.installed :=
  state.layout.holds.preserves

/-- Generated modules can export internal binding cells. Every original
module retains its public export names and the live cell of each name. -/
theorem GraphState.preservesPublicExports (state : GraphState) :
    PreservesPublicExports state.before.modules state.installed state.layout.installed :=
  state.layout.publicExports

/-- An ordinary string-keyed read on a module namespace. Each call reads the
live cell in its current state, including its current initialization status. -/
def readPublicBinding {w : World} (cells : EntryExports.Bindings) (name : Name) : M w Val :=
  match cells.lookup name with
  | some addr => readCell addr
  | none => pure .undef

private theorem readPublicBinding_perm {w : World} {a b : EntryExports.Bindings}
    (unique : (a.map Prod.fst).Nodup) (perm : a.Perm b) :
    readPublicBinding (w := w) a = readPublicBinding b := by
  funext name
  have lookup : a.lookup name = b.lookup name := by
    cases found : a.lookup name with
    | none =>
      symm
      apply lookup_none_iff_not_mem_keys.mpr
      intro member
      exact (lookup_none_iff_not_mem_keys.mp found) (((perm.map Prod.fst).mem_iff).mpr member)
    | some addr =>
      have member := lookup_mem found
      exact (lookup_of_mem (perm.mem_iff.mp member)
        (fun _ other => nodup_keys unique (perm.mem_iff.mpr other) member)).symm
  simp only [readPublicBinding, lookup]

/-- A client returns a value or throws after effects in its final state. -/
def clientResult {w : World} {α : Type} (outcome : Except Val α) (final : State w) : Res w α :=
  match outcome with
  | .ok value => .ok value final
  | .error reason => .throw reason final

/-- After successful startup a client of an original module can retain handles,
call exports, and read bindings again after effects. The continuation receives
the namespace's live reader and executes in the actual final CoreJS state.
The correspondence only starts at a normal completion of module evaluation. -/
theorem GraphState.preservesPublicClient (state : GraphState) {w : World} {display : Display}
    (admissible : HostPromise.Worlds state.promises w)
    (before : CheckedLink state.installed w display) (after : CheckedLink state.layout.installed w display)
    (original : CoreJS.Module) (member : original ∈ state.before.modules) (cells : EntryExports.Bindings)
    (resolved : EntryExports.resolve original.name before.linked = .ok cells)
    (unique : (cells.map Prod.fst).Nodup) :
    ∃ published, EntryExports.resolve original.name after.linked = .ok published ∧
      ∀ {α : Type} (client : (Name → M w Val) → M w α) (outcome : Except Val α) (final : State w),
        (∃ s, Ends w display state.installed (.ok () s) ∧ client (readPublicBinding cells) s = clientResult outcome final) ↔
        (∃ s, Ends w display state.layout.installed (.ok () s) ∧ client (readPublicBinding published) s = clientResult outcome final) := by
  obtain ⟨published, found, perm⟩ := state.preservesPublicExports before after original member cells resolved
  refine ⟨published, found, ?_⟩
  intro α client outcome final
  rw [readPublicBinding_perm unique perm]
  exact exists_congr fun s => and_congr_left fun _ => state.preservesBaseline.1 w admissible display s

private def GraphState.together (state : GraphState) (parts : Array GraphPart) : Program :=
  ⟨state.entry, parts.toList.flatMap (·.modules)⟩

private def installForLayout (raw : Program) (templates : List LinkedInput.TemplateSite) :
    Except String { p // LinkedInput.installTemplates raw templates = .ok p } :=
  match LinkedInput.installTemplates raw templates with
  | .ok p => .ok ⟨p, rfl⟩
  | .error why => .error why

def GraphState.init (promises : List HostPromise) (entry : String) (input : GraphInput) :
    Except String GraphState := do
  -- The modules decoded with `input.absentKeys`; the move checks assume exactly those promises.
  unless input.absentKeys == HostPromise.importMetaAbsentKeys promises do
    throw "the graph was decoded under other import.meta promises than the checks assume"
  let mut nodes := #[]
  let mut parts : Array GraphPart := #[]
  let mut templates := #[]
  let scanned ← LocationUses.scan (input.files.toList.filterMap fun (file, _, _) =>
    if input.standIns.contains file.name then none else some (file.name, file.nodes))
  let uses : LocationUses :=
    { dependent := scanned.dependent || input.standInUses.dependent
      targets := scanned.targets ++ input.standInUses.targets }
  for (file, original, sites) in input.files do
    templates := templates ++ sites.toArray
    let part : GraphPart :=
      { file, base := GraphUnitId.ofNat nodes.size, original, modules := [original]
        standIn := input.standIns.contains file.name
        absent := ModuleLocation.absentImportMetaKeys input.absentKeys file.nodes
        emptyMap := input.emptyMap }
    parts := parts.push part
    nodes := nodes ++ file.nodes
  let before : Program := ⟨entry, parts.toList.flatMap (·.modules)⟩
  checkGraph before
  -- A site keeps its binding wherever its unit moves, so both layouts read the
  -- one template object the registry allocates for it.
  let ⟨installed, installation⟩ ← installForLayout before templates.toList
  return { promises, entry, nodes, parts, templates := templates.toList, uses, before, installed, installation
           originalLink := (checkLink installed).map fun link =>
             ⟨link, Thunk.mk fun _ => IncomingRegions.prepare? link.ready⟩
           bindings := Thunk.mk fun _ => BindingCache.ofProgram before
           layout := { raw := before, installed, installation, strength := .runs, holds := Strength.Holds.refl .runs _ installed
                       publicExports := preservesPublicExports_refl before.modules installed } }

/-- Apply a rename to the part that holds its module. `facts` gives an
original module's rename facts, so a caller renaming many bindings can scan
each module once. -/
def GraphState.rename (state : GraphState) (facts : GraphModule → RenameFacts) (op : RenameOperation) :
    Except RenameRefusal GraphState := do
  let refuse {α : Type} (reason : String) : Except RenameRefusal α := throw { category := .module, reason }
  let parts := state.parts
  let some (part, index) := parts.toList.zipIdx.find? (fun (pair : GraphPart × Nat) =>
      pair.1.modules.any (·.name == op.module)) |
    refuse s!"the rename module `{op.module}` does not name a current module"
  if part.standIn then
    refuse s!"the rename module `{op.module}` was read as an opaque stand-in"
  let some current := part.modules.find? (·.name == op.module) |
    refuse s!"the rename module `{op.module}` does not name a current module"
  let identity ← op.check (facts part.file) part.renames
    (fun unit => current.body.any (·.1 ==
      (GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat unit)).toNat)) (opaqueMeans part.modules)
  return { state with parts := parts.set! index { part with renames := part.renames.set identity op.to } }

/-- A layout refusal. `units` are graph-wide (`exportUnits`). -/
private structure Refused where
  reason : String
  units : List GraphUnitId := []
  backEdges : List BackEdge := []
  scheduleFailure : Option ScheduleFailure := none

private def Refused.toRefusal (refused : Refused) (kind : RefusalKind) : Refusal :=
  { reason := refused.reason, kind, backEdges := refused.backEdges, scheduleFailure := refused.scheduleFailure }

/-- The units an export mismatch of `original` implicates: those declaring a
public binding whose cell differs, and, for a public name only `after` has
(a binding left behind for a worker to import), the units elsewhere that read it. -/
private def exportUnits (original : CoreJS.Module) (after : Program) (a b : EntryExports.Bindings) : List GraphUnitId :=
  let differs := (a.filter fun (name, cell) => b.lookup name != some cell).map (·.1)
  let extra := (b.filter fun (name, _) => (a.lookup name).isNone).map (·.1)
  let locals := original.exports.filterMap fun (pub, loc) => if differs.contains pub then some loc else none
  let exported := ((after.find original.name).map (·.exports)).getD []
  let glue := exported.filterMap fun (pub, loc) => if extra.contains pub then some loc else none
  let readers := after.modules.flatMap fun m =>
    if m.name == original.name then [] else
      m.body.filterMap fun (id, stmt) => if stmt.free.any glue.contains then some id else none
  (readers ++ original.body.filterMap fun (id, stmt) =>
    if stmt.bindings.any (locals.contains ·.1) then some id else none).map GraphUnitId.ofNat

/-- The back edges behind the public names only `b` has. -/
private def backEdges (parts : Array GraphPart) (original : CoreJS.Module) (after : Program)
    (a b : EntryExports.Bindings) : List BackEdge :=
  let localUnit (module : String) (id : Nat) : Option FileUnitOrdinal := do
    let part ← parts.find? (·.modules.any (·.name == module))
    (GraphUnitId.ofNat id).localOrdinal part.base part.file.nodes.size
  let kept := after.find original.name
  let exported := (kept.map (·.exports)).getD []
  (b.filter fun (name, _) => (a.lookup name).isNone).filterMap fun (publicName, _) => do
    let binding ← exported.lookup publicName
    let declaring := ((kept.map (·.body)).getD []).filterMap fun (id, stmt) => do
      if stmt.bindings.any (·.1 == binding) then do
        let ordinal ← localUnit original.name id
        some ordinal
      else none
    if declaring.isEmpty then none else do
      -- Only modules that import the new public name read it: other modules'
      -- free names are their own bindings, whatever their spelling.
      let readers := after.modules.filterMap fun m => do
        let locals := (m.imports.filter (·.source == original.name)).flatMap fun req =>
          (req.names.filter (·.1 == publicName)).map (·.2)
        if locals.isEmpty then none else
          match m.body.filterMap fun (id, stmt) => do
              if stmt.free.any locals.contains then do
                let ordinal ← localUnit m.name id
                some ordinal
              else none with
          | [] => none
          | units => some (m.name, units)
      return { module := original.name, publicName, binding, declaring, readers }

private def named (result : Except String α) : Except Refused α :=
  result.mapError fun reason => { reason }

private def checkedExportCells (resolution : Except String EntryExports.Bindings) :
    Except Refused { cells // resolution = .ok cells } :=
  match resolution with
  | .ok cells => .ok ⟨cells, rfl⟩
  | .error reason => .error { reason }

/-- Check each original namespace once and retain both resolutions and their
permutation. A name in a generated module is outside this comparison. -/
private def checkPublicExports (parts : Array GraphPart) (candidate : Program)
    (before after : List (CoreJS.Module × Env)) : (originals : List CoreJS.Module) →
    Except Refused (PLift (∀ original ∈ originals, ∃ a b,
      EntryExports.resolve original.name before = .ok a ∧
      EntryExports.resolve original.name after = .ok b ∧ a.Perm b))
  | [] => .ok ⟨by simp⟩
  | original :: rest => do
    let ⟨a, ha⟩ ← checkedExportCells (EntryExports.resolve original.name before)
    let ⟨b, hb⟩ ← checkedExportCells (EntryExports.resolve original.name after)
    if same : a.Perm b then
      let ⟨tail⟩ ← checkPublicExports parts candidate before after rest
      return ⟨by
        intro m hm
        rcases List.mem_cons.mp hm with rfl | hm
        · exact ⟨a, b, ha, hb, same⟩
        · exact tail m hm⟩
    else
      throw { reason := s!"{original.name}: {EntryExports.mismatch a b}"
              units := exportUnits original candidate a b
              backEdges := backEdges parts original candidate a b }

/-- Check the layout `parts` against the original graph: the linked schedules
and every original module's public live cells. A refusal names graph-wide units. -/
private def GraphState.check (state : GraphState) (parts : Array GraphPart) :
    Except Refused (CheckedLayout state.promises state.installed state.before.modules state.templates) := do
  let after := state.together parts
  named (checkGraph after)
  let ⟨candidate, installation⟩ ← named (installForLayout after state.templates)
  -- `checkProbePair state.installed candidate`, with the original side shared.
  let shared ← named (state.originalLink.mapError ("original linker: " ++ ·))
  let pair : CheckedProbePair state.installed candidate :=
    ⟨shared.link, ← named ((checkLinkCached candidate state.bindings.get).mapError ("candidate linker: " ++ ·))⟩
  -- The schedule check may refuse first while public names also differ.
  let edges : Unit → List BackEdge := fun _ => state.before.modules.flatMap fun original =>
    let resolve := (EntryExports.resolve original.name ·)
    match resolve pair.before.linked, resolve pair.after.linked with
    | .ok a, .ok b => backEdges parts original after a b
    | _, _ => []
  let checked ← (checkMoveNaming state.promises pair (allowInitializerSwap := true)
      (incoming := shared.incoming)).mapError
    fun (refused : MoveRefusal) =>
      ({ reason := refused.reason, units := refused.units.map GraphUnitId.ofNat, backEdges := edges (),
         scheduleFailure := refused.scheduleFailure } : Refused)
  let ⟨matched⟩ ← checkPublicExports parts after pair.before.linked pair.after.linked state.before.modules
  return {
    raw := after
    installed := candidate
    installation
    strength := checked.strength
    holds := checked.holds
    ordered := checked.ordered
    allOutcomesFailure := checked.allOutcomesFailure
    publicExports := by
      intro w display sourceLink candidateLink m hm cells resolved
      have beforeScopes : sourceLink.linked = pair.before.linked :=
        linkedScopes_eq sourceLink (pair.before.forWorld w display)
      have afterScopes : candidateLink.linked = pair.after.linked :=
        linkedScopes_eq candidateLink (pair.after.forWorld w display)
      obtain ⟨a, b, ha, hb, same⟩ := matched m hm
      rw [beforeScopes, ha] at resolved
      cases resolved
      exact ⟨b, by rwa [afterScopes], same⟩ }

private structure ValidatedMove where
  part : GraphPart
  index : Nat
  current : Program
  units : List GraphUnitId

/-- Validate a move against a layout before constructing it. The batch planner
also supplies the targets taken by preceding moves it has not built yet. -/
private def GraphState.validateMove (state : GraphState) (parts : Array GraphPart)
    (existing : List String) (taken : String → Bool) (request : MoveOperation) :
    Except String ValidatedMove := do
  validateModulePaths [request.target]
  unless request.target.endsWith ".mjs" do throw "expected an .mjs graph output module"
  if taken request.target then
    throw s!"the operation target `{request.target}` must be a new module"
  state.uses.checkTarget existing request.target
  let some (index, part) := (parts.findIdx? (·.modules.any (·.name == request.source))).bind
      (fun index => (parts[index]?).map (index, ·)) |
    throw s!"the operation source `{request.source}` does not name a current module"
  if part.standIn then
    throw s!"the operation source `{request.source}` was read as an opaque stand-in"
  let current ← part.current.mapError fun why => s!"{part.file.name}: {why}"
  (request.checkSelection current part.location (some part.file.nodes) part.absent).mapError
    fun why => s!"{part.file.name}: {why}"
  return { part, index, current, units := request.units.map fun unit =>
    GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat unit) }

/-- Apply `request` to `parts` without checking the layout, returning its graph-wide units. -/
private def GraphState.plan (state : GraphState) (parts : Array GraphPart) (existing : List String)
    (request : MoveOperation) (retainRequests : Bool) : Except String (Array GraphPart × List GraphUnitId) := do
  let ⟨part, index, current, units⟩ ← state.validateMove parts existing
    (fun name => ((state.together parts).find name).isSome) request
  let moved ← (part.move current request retainRequests).mapError fun why => s!"{part.file.name}: {why}"
  return (parts.set! index moved, units)

/-- Declare the import lists of modules that exist before a batch, replacing earlier declarations. -/
private def declare (parts : Array GraphPart) (imports : List (String × List String)) :
    Except String (Array GraphPart) :=
  imports.foldlM (init := parts) fun parts (module, order) => do
    let some index := parts.findIdx? (·.modules.any (·.name == module))
      | throw s!"imports: `{module}` does not name a module that exists before the batch"
    return parts.modify index fun part => { part with declared := part.declared.insert module order }

/-- Build each declared module's imports from its list, in order, a bare import for each entry
it does not read. Refuse, never repair, a list that does not fit the layout: one that omits a
dependency, repeats an entry, lists the module itself, or names no current module. Runs on
the planned layout before `GraphState.check`; inside a batch, a list may name a later target. -/
private def GraphState.settle (state : GraphState) (parts : Array GraphPart) :
    Except Refused (Array GraphPart) := do
  let names := (state.together parts).modules.map (·.name)
  parts.mapM fun part => do
    if part.declared.isEmpty then return part
    let modules ← part.modules.mapM fun m => do
      let some order := part.declared[m.name]? | return m
      if let some entry := order.find? fun source => order.count source > 1 then
        throw { reason := s!"{m.name}: imports: {entry} is listed more than once" }
      if order.contains m.name then
        throw { reason := s!"{m.name}: imports: lists the module itself" }
      -- Named imports, and an original module's own side-effect imports, are dependencies.
      -- Other bare imports only order the module, so a list may drop them.
      let required := m.imports.filter fun req =>
        !req.names.isEmpty || (m.name == part.file.name && part.original.imports.any (·.source == req.source))
      for source in (required.map (·.source)).eraseDups do
        unless order.contains source do
          let locals := (required.filter (·.source == source)).flatMap fun req => req.names.map (·.2)
          let readers := m.body.filterMap fun (id, stmt) => if stmt.free.any locals.contains then some id else none
          let readerOrdinals ← readers.mapM fun id => do
            let some ordinal := (GraphUnitId.ofNat id).localOrdinal part.base part.file.nodes.size
              | throw { reason := s!"{m.name}: graph unit {id} is outside module base {part.base.toNat} and its {part.file.nodes.size} source units",
                        units := [GraphUnitId.ofNat id] }
            return ordinal.toNat
          let why := if locals.isEmpty then "a side-effect import of the original module"
            else s!"read by units {readerOrdinals}"
          throw { reason := s!"{m.name}: imports: missing {source} ({why})",
                  units := readers.map GraphUnitId.ofNat }
      for entry in order do
        unless names.contains entry do
          throw { reason := s!"{m.name}: imports: {entry} is not moved" }
      let imports := order.flatMap fun source =>
        match m.imports.filter fun req => req.source == source && !req.names.isEmpty with
        | [] => [⟨source, []⟩]
        | named => named
      if part.standIn && imports != part.original.imports then
        throw { reason := s!"{m.name}: cannot rewrite the imports of an opaque stand-in" }
      return { m with imports }
    return { part with modules }

/-- `planAll` in one plan per part, for a batch of moves that each leave
their part's original module and declare their import list, into parts
whose modules all have declared lists. Each move's checks run against the
layout `GraphState.plan` would show it. `none` when the batch does not
qualify or any check fails; `planAll` then plans move by move, which also
names a refusal's move. -/
private def GraphState.planDeclared? (state : GraphState) (parts : Array GraphPart)
    (existing : List String) (moves : List MoveOperation) :
    Option (Array GraphPart × List (List GraphUnitId)) := do
  let mut taken : Std.HashSet String := Std.HashSet.ofList
    ((state.together parts).modules.map (·.name))
  let mut moved : Std.HashSet (Nat × FileUnitOrdinal) := {}
  let mut byPart : Std.HashMap Nat (Array MoveOperation) := {}
  let mut selected := #[]
  for request in moves do
    guard (request.importOrder matches .declared _)
    let ⟨part, index, _, units⟩ ← (state.validateMove parts existing taken.contains request).toOption
    guard (request.source == part.file.name)
    guard (part.modules.all fun m => part.declared.contains m.name)
    -- The original layout shows every unit-local condition; a unit an earlier
    -- move of the batch took is no longer in the original module.
    guard (request.units.all fun unit =>
      !moved.contains (index, FileUnitOrdinal.ofNat unit))
    moved := request.units.foldl (fun s unit =>
      s.insert (index, FileUnitOrdinal.ofNat unit)) moved
    taken := taken.insert request.target
    byPart := byPart.insert index ((byPart.getD index #[]).push request)
    selected := selected.push units
  let mut parts := parts
  for (index, requests) in byPart.toList do
    let part ← parts[index]?
    parts := parts.set! index (← (part.moveAll requests.toList).toOption)
  return (parts, selected.toList)

/-- Apply `moves` to `parts` in order without checking any layout. A planning
refusal names the position (from 1) of its move. -/
private def GraphState.planAll (state : GraphState) (parts : Array GraphPart) (existing : List String)
    (moves : List MoveOperation) (retainRequests : Bool) :
    Except (Nat × String) (Array GraphPart × List (List GraphUnitId)) := do
  if let some planned := state.planDeclared? parts existing moves then
    return planned
  let mut parts := parts
  let mut selected := #[]
  for (request, k) in moves.zipIdx do
    let (next, units) ← (state.plan parts existing request retainRequests).mapError fun why => (k + 1, why)
    parts := next
    selected := selected.push units
  return (parts, selected.toList)

/-- Check `moves` as one transition: plan every move, then check the final
layout once. A plain layout is tried first; the layout in which every move
keeps its modules' earlier requests (`GraphPart.move`) is tried only when the
plain one is refused and evaluates modules in another order. -/
private def GraphState.batch (state : GraphState) (existing : List String) (moves : List MoveOperation)
    (imports : List (String × List String)) : Except Refusal GraphState := do
  let declared ← (declare state.parts imports).mapError Refusal.ofReason
  let implicate (selected : List (List GraphUnitId)) (kind : RefusalKind) (refused : Refused) : Refusal :=
    let implicated := (selected.zipIdx.filter fun (units, _) => units.any refused.units.contains).map (·.2 + 1)
    { refused.toRefusal kind with implicated := if implicated.isEmpty then none else some implicated }
  let attempt (retainRequests : Bool) : Except Refusal (Array GraphPart × List (List GraphUnitId)) := do
    let (parts, selected) ← (state.planAll declared existing moves retainRequests).mapError
      fun (k, why) => ({ reason := s!"move {k}: {why}", implicated := some [k], planned := true } : Refusal)
    return (← (state.settle parts).mapError (implicate selected .importList), selected)
  let (plain, selected) ← attempt false
  let refusal ← match state.check plain with
    | .ok layout => return { state with parts := plain, layout }
    | .error refused => pure (implicate selected .other refused)
  let some (kept, _) := (attempt true).toOption | throw refusal
  if (state.together kept).evalOrder == (state.together plain).evalOrder then throw refusal
  match state.check kept with
  | .ok layout => return { state with parts := kept, layout }
  | .error _ => throw refusal

/-- Evaluation visits providers first; the globally unique IDs distinguish units
from different source modules even when their local ordinals coincide. -/
private def evaluationUnits (p : Program) : List Nat :=
  p.loaded.flatMap fun m => m.body.map Prod.fst

/-- The evaluation order of the current input units, before model-only template setup. -/
def GraphState.startupUnits (state : GraphState) : List Nat :=
  evaluationUnits (state.together state.parts)

/-- Keep the original source in the chain at its remaining body. The final
continuation is a new request immediately before each existing request for the
source, so taking that edge still reaches every member of the chain. -/
def GraphState.extractPhases (state : GraphState) (existing : List String) (source : String)
    (phases : List StartupPhase) : Except Refusal { next : GraphState // next.startupUnits = state.startupUnits } := do
  if phases.isEmpty then throw (Refusal.ofReason "expected at least one startup phase")
  let before := state.together state.parts
  let some fromModule := before.find source |
    throw (Refusal.ofReason s!"the phase source `{source}` does not name a current module")
  let requests := phases.map (StartupPhase.move source)
  let (planned, _) ← (state.planAll state.parts existing requests false).mapError
    fun (k, why) => ({ reason := s!"phase {k}: {why}", implicated := some [k], planned := true } : Refusal)
  let graph := state.together planned
  let units (name : String) := ((graph.find name).map (·.body.map Prod.fst)).getD []
  let retained := units source
  let (prefixPhases, continuation) ← match retained with
    | [] => pure (phases, [])
    | first :: rest => do
      let last := rest.getLast?.getD first
      let prefixPhases := phases.takeWhile fun phase => (units phase.target).all (· < first)
      let continuation := phases.drop prefixPhases.length
      if continuation.all (fun phase => (units phase.target).all (· > last)) then
        unless continuation.isEmpty do
          if source == state.entry then
            throw (Refusal.ofReason "a retained startup interval requires a non-entry source")
          unless state.parts.any (·.file.name == source) do
            throw (Refusal.ofReason "a retained startup interval requires an original source module")
        pure (prefixPhases, continuation)
      else pure (phases, [])
  let dependencies := fun (name : String) =>
    ((graph.find name).map fun m => m.imports.map (·.source)).getD []
  let chain := prefixPhases.map (·.target) ++ [source] ++ continuation.map (·.target)
  let mut orders := []
  let mut predecessor : Option String := none
  for name in chain do
    let originalRequests := if name == source then fromModule.imports.map (·.source) else []
    let order := (originalRequests ++ predecessor.toList ++ dependencies name).eraseDups
    orders := (name, order) :: orders
    predecessor := some name
  if let some last := continuation.getLast? then
    let mut routed := false
    let loaded := before.evalOrder
    for importer in before.modules do
      let requests := (importer.imports.map (·.source)).eraseDups
      if importer.name != source && requests.contains source then
        let order := requests.flatMap fun request =>
          if request == source then [last.target, source] else [request]
        orders := (importer.name, (order ++ dependencies importer.name).eraseDups) :: orders
        routed := routed || loaded.contains importer.name
    unless routed do
      throw (Refusal.ofReason "startup continuations require a reachable static importer of the source")
  let declared ← (declare planned orders).mapError Refusal.ofReason
  let parts ← (state.settle declared).mapError (·.toRefusal .importList)
  let after := state.together parts
  let originalOrder := evaluationUnits before
  let candidateOrder := evaluationUnits after
  if same : candidateOrder = originalOrder then
    let layout ← (state.check parts).mapError (·.toRefusal .other)
    return ⟨{ state with parts, layout }, same⟩
  else
    let shared := (originalOrder.zip candidateOrder).takeWhile fun (a, b) => a == b
    let describe := fun (order : List Nat) => match order[shared.length]? with
      | none => "end of startup"
      | some id => match state.locateUnit (GraphUnitId.ofNat id) with
        | some (module, ordinal) => s!"{module} unit {ordinal.toNat}"
        | none => s!"linked unit {id}"
    throw (Refusal.ofReason s!"phases change startup order at position {shared.length}: expected {describe originalOrder}, found {describe candidateOrder}")

/-- Check one operation against `state`. `existing` lists the requested
targets that already exist next to the input. A graph that uses `import()` or
`import.meta` may request them at run time, so it refuses those targets and
the targets of its literal requests. -/
def GraphState.apply (state : GraphState) (operation : Operation) (existing : List String) :
    Except Refusal GraphState := do
  match operation with
  | .rename op => (state.rename (RenameFacts.ofNodes ·.nodes) op).mapError (Refusal.ofReason ·.reason)
  | .phases source stages => (·.val) <$> state.extractPhases existing source stages
  | .batch moves imports => state.batch existing moves imports
  | .move request =>
    let attempt (retainRequests : Bool) : Except Refusal GraphState := do
      let (next, _) ← (state.plan state.parts existing request retainRequests).mapError Refusal.ofReason
      let next ← (state.settle next).mapError (·.toRefusal .importList)
      let layout ← (state.check next).mapError (·.toRefusal .other)
      return { state with parts := next, layout }
    match attempt false with
    | .ok next => pure next
    | .error refusal =>
      -- Keep earlier requests when that gives a different module order.
      let order (retainRequests : Bool) : Option (List String) :=
        (state.plan state.parts existing request retainRequests).toOption.map
          fun (planned : Array GraphPart × List GraphUnitId) => (state.together planned.1).evalOrder
      if order false == order true then throw refusal
      else (attempt true).mapError fun _ => refusal

def GraphState.checked (state : GraphState) : CheckedGraph :=
  { program := state.layout.raw, parts := state.parts.toList, nodes := state.nodes
    ordered := state.layout.ordered.map fun witness =>
      ⟨state.before, state.templates, state.installed, state.layout.installed,
        state.installation, state.layout.installation, witness.down⟩
    exact := match h : state.layout.strength with
      | .runs => some ⟨state.promises, state.before, state.templates, state.installed, state.layout.installed,
          state.installation, state.layout.installation,
          (h ▸ state.layout.holds : Strength.Holds .runs (HostPromise.Worlds state.promises) state.installed state.layout.installed)⟩
      | .stops | .endings => none }

/-- Apply `step` to each operation in order. A refusal names its operation
(from 1) and refuses the whole log. -/
def applyAll {σ α : Type} (step : σ → α → Except Refusal σ) (init : σ) (operations : List α) :
    Except LogRefusal σ :=
  operations.zipIdx.foldlM (init := init) fun state (operation, i) =>
    (step state operation).mapError fun refusal => { operation := i + 1, refusal }

/-- Apply `step` to each operation in order, skipping refused ones. A refusal
leaves the state as it was, so the result is the state `applyAll` reaches on
the log without the refused operations. Each refusal is returned with its
operation's number (from 1). -/
def applyKeepGoing {σ α : Type} (step : σ → α → Except Refusal σ) (init : σ) (operations : List α) :
    σ × List LogRefusal :=
  let (state, refused) := operations.zipIdx.foldl (init := (init, #[])) fun (state, refused) (operation, i) =>
    match step state operation with
    | .ok next => (next, refused)
    | .error refusal => (state, refused.push { operation := i + 1, refusal })
  (state, refused.toList)

end EsmSplit.Approaches.Operations
