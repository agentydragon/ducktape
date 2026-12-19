module

public import Operations.Schedule
public import Operations.ScheduleReport
public import Operations.Move
public import Operations.LiteralWriterRoute
public import Operations.PlacementIntent
public import Operations.Rename
import Operations.ImportProviders
public import EsmSplit.CoreJS.EntryExports
public import EsmSplit.CoreJS.LinkedInput
public import EsmSplit.CoreJS.ModuleInput
public import EsmSplit.CoreJS.ModuleLocation
public import EsmSplit.CoreJS.OrderedLinks
import EsmSplit.CoreJS.Reachability
public import EsmSplit.CoreJS.StandIn
public import EsmSplit.ESTree.StandInSummary
public import EsmSplit.ESTreeUnits
import EsmSplit.FilePlan
import EsmSplit.CoreJS.SplitProgram

public section

/-! Each original module owns a disjoint interval of source IDs. Its output
modules share that interval's AST and the original module's lexical scope. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A source-unit ordinal within one graph module. Move requests and CoreJS
still use `Nat` at their public boundaries; the graph planner keeps file-local
ordinals distinct from graph-wide identities while translating between them. -/
structure FileUnitOrdinal where
  value : Nat
  deriving Repr, BEq, DecidableEq, Hashable, Inhabited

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

/-- A normal batch may exchange units when the checker proves the exchange.
A batch requesting the current order infers its edges from the selected units
and also checks the exact startup sequence against the preceding layout. -/
inductive BatchOrder where
  | checked
  | preserve
  deriving DecidableEq

/-- One entry of an operation log. A batch applies its moves, in order, as one
checked transition: only the layout after its last move is checked. Its
`imports` declare the import lists of modules that exist before it
(`GraphPart.declared`); a move declares its new target's list (`ImportOrder.declared`). -/
inductive Operation where
  | move (m : MoveOperation)
  | rename (r : RenameOperation)
  | batch (moves : List MoveOperation) (imports : List (String × List String)) (order : BatchOrder := .checked)

/-- The current modules an operation names, in order. -/
def Operation.modules : Operation → List String
  | .move m => [m.source]
  | .rename r => [r.module]
  | .batch moves _ _ => moves.map (·.source)

/-- The modules an operation creates. -/
def Operation.targets : Operation → List String
  | .move m => [m.target]
  | .rename _ => []
  | .batch moves _ _ => moves.map (·.target)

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
  retainedFailure : Option RetainedFailure := none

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

private def Refusal.bothFailed (plain retained : Refusal) : Refusal :=
  { plain with retainedFailure := some {
      reason := retained.reason, scheduleFailure := retained.scheduleFailure
      implicated := retained.implicated, planning := retained.planned, importList := retained.kind == .importList } }

private def RetainedFailure.toJson (r : RetainedFailure) : Lean.Json :=
  let stage := if r.planning then "planning" else if r.importList then "imports"
    else if r.scheduleFailure.isSome then "schedule" else "layout"
  Lean.Json.mkObj <|
    [("stage", .str stage), ("reason", .str r.reason)] ++
    (r.implicated.map fun moves => [("implicated", Lean.toJson moves)]).getD [] ++
    (r.scheduleFailure.map fun detail => [("scheduleFailure", detail.toJson)]).getD []

def Refusal.fields (r : Refusal) : List (String × Lean.Json) :=
  let dependencies := r.missingDependencies.map (·.map DependencyRow.toJson) |>.getD (r.backEdges.map (·.toJson))
  ("reason", .str r.reason) ::
    (r.implicated.map fun moves => [("implicated", Lean.toJson moves)]).getD [] ++
    [("primaryCause", .str r.primaryCause.label)] ++
    (if dependencies.isEmpty then [] else [("missingDependencies", .arr dependencies.toArray)]) ++
    (r.retainedFailure.map fun detail => [("retainedRequestsFailure", detail.toJson)]).getD [] ++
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

private def hexDigit (b : UInt8) : Except String UInt8 :=
  if 48 ≤ b && b ≤ 57 then .ok (b - 48)
  else if 65 ≤ b && b ≤ 70 then .ok (b - 55)
  else if 97 ≤ b && b ≤ 102 then .ok (b - 87)
  else .error "invalid percent escape in local import() path"

/-- Decode once, after separating the URL suffix. Encoded separators cannot
be interpreted as path components in a local file URL. -/
private def decodePath : List UInt8 → ByteArray → Except String String
  | [], bytes => do
    let some path := String.fromUTF8? bytes | throw "invalid UTF-8 in local import() path"
    return path
  | 37 :: hi :: lo :: rest, bytes => do
    let b := (← hexDigit hi) * 16 + (← hexDigit lo)
    if b == 0 || b == 47 || b == 92 then throw "unsupported encoded separator or NUL in local import() path"
    decodePath rest (bytes.push b)
  | 37 :: _, _ => .error "incomplete percent escape in local import() path"
  | 0 :: _, _ => .error "NUL in local import() path"
  | b :: rest, bytes => decodePath rest (bytes.push b)

/-- Physical reservation only, never a module cache key or a replacement
specifier. For relative file URLs, discard raw trailing URL whitespace
before decoding (a final %20 is part of the filename). Resolve dot segments
before collapsing repeated filesystem separators: an empty URL segment
can itself be the component removed by "..". -/
private def dynamicResource (importer request : String) : Except String String := do
  let chars := (request.toList.reverse.dropWhile (·.toNat ≤ 32)).reverse
  let path := String.ofList (((chars.takeWhile fun c => c != '?' && c != '#').filter
    fun c => c != '\t' && c != '\n' && c != '\r').map fun c => if c == '\\' then '/' else c)
  let decoded ← decodePath path.toUTF8.data.toList ByteArray.empty
  let mut dir := (importer.splitOn "/").reverse.drop 1
  for part in decoded.splitOn "/" do
    if part == ".." then
      match dir with
      | [] | ".." :: _ => dir := ".." :: dir
      | _ :: parent => dir := parent
    else if part != "." then
      dir := part :: dir
  return "/".intercalate (dir.reverse.filter (!·.isEmpty))

/-- Reserve relative literal resources even for pinned requests the
static linker cannot resolve. -/
private partial def literalDynamicTargets (importer : String) (n : ESTree.Node) :
    Except String (List String) := do
  let own ← if let .expr (.importCall (.literal l) _) := n then do
      let request ← ESTreeName.stringLiteral l
      if request.startsWith "./" || request.startsWith "../" then
        pure [← dynamicResource importer request]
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
def summarizeNodes (file : GraphModule) (base : GraphUnitId) (original : CoreJS.Module) :
    Except String (Array EsmSplit.UnitSummary) := do
  let rowList ← graphUnitsToFileOrdinals base file.nodes.size original.body
  let rows := Std.HashMap.ofList rowList
  let mut summaries : Array EsmSplit.UnitSummary := #[]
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
owners of its executable rows. Each generated module has exactly one source file. -/
structure GraphPart where
  file : GraphModule
  base : GraphUnitId
  original : CoreJS.Module
  modules : List CoreJS.Module
  /-- `summarizeNodes`, shared by every move out of this part. -/
  summaries : Thunk (Except String (Array EsmSplit.UnitSummary)) :=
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
  literalOrigin : Option LiteralWriterRoute.Origin := none
  selectionRows : Option (SelectionRows (some file.nodes) ⟨file.name, emptyMap⟩ absent) := none

private def GraphPart.location (part : GraphPart) : ModuleInput.Location :=
  ⟨part.file.name, part.emptyMap⟩

/-- The planner can recognize the checked source row while it is still using
file-local ordinals. The final provider and raw linked capture are checked again
after import order is settled. -/
private def GraphPart.literalRequest? (part : GraphPart) (m : CoreJS.Module) : Option LiteralWriterRoute.Request := do
  let origin ← part.literalOrigin
  let h := origin.localWriter.source
  guard (!part.standIn && part.renames.isEmpty && m.name != part.file.name)
  let _ ← SyntaxMatch.programEq origin.localWriter.program ⟨part.file.name, [part.original]⟩
  guard (m.imports == [⟨part.file.name, [(h.x,h.x)]⟩])
  return ⟨origin, m.name, part.file.name⟩

/-- Plan `spec` inside the original lexical scope of `part` and build its
modules. `priority` orders a module's imports unless the caller defers ordering
to `GraphState.settle`. `retain` keeps earlier requests the module no longer uses.
`exact` is a target whose import list is checked exactly. -/
private def GraphPart.build (part : GraphPart) (spec : EsmSplit.ModuleAssignment)
    (priority : String → List String) (retain : String → Bool) (exact : Option MoveOperation)
    (deferOrder := false) :
    Except String (List CoreJS.Module) := do
  let rowList ← graphUnitsToFileOrdinals part.base part.file.nodes.size part.original.body
  let rows := Std.HashMap.ofList rowList
  let summaries ← part.summaries.get
  let (bundle, plan) := EsmSplit.planFile summaries part.original.exports spec
  let rowsOf := bundle.toArray
  let modules ← plan.mods.mapM fun planned => do
    -- `moduleOfIndexed (localRows part.original)`, looking rows up by ID.
    let m := { moduleOfIndexed [] bundle plan planned with
      body := planned.stmts.filterMap fun id =>
        rows[FileUnitOrdinal.ofNat id]?.map fun stmt => (id, stmt) }
    -- A generated module borrows only the original import bindings its body uses,
    -- directly from their providers (including default and aliased imports).
    -- Only generated modules need the names their bodies use: the original module, which
    -- holds most of the chunk, keeps its imports.
    let mut external := part.original.imports
    if m.name != part.file.name then
      let used : Std.HashSet Name :=
        m.body.foldl (fun used (_, stmt) => used.insertMany stmt.free) {}
      external := ImportProviders.usedBy part.original.imports used.contains
    let priority := priority m.name
    let named := external ++ m.imports
    let retained : List CoreJS.Import :=
      if retain m.name then
        priority.eraseDups.filterMap fun source =>
          if named.any (·.source == source) then none else some ⟨source, []⟩
      else []
    let imports := if deferOrder then named ++ retained
      else EsmSplit.orderFileImports priority (·.source) named retained
    if let some request := exact then
      if m.name == request.target then request.checkImportOrder { m with imports }
    let imported := imports.flatMap fun req => req.names.map Prod.snd
    for (id, _) in m.body do
      if let some name := (rowsOf.getD id default).assigns.find? imported.contains then
        let admitted := (part.literalRequest? { m with imports }).any fun r =>
          let h := r.localWriter.source
          name == h.x && (GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat id)).toNat == h.writerId
        unless admitted do throw s!"unit {id} would introduce an assignment to imported binding {name}"
    return { m with imports, body := m.body.map fun (i, stmt) =>
      ((GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat i)).toNat, stmt) }
  -- Keep every other unit that uses `import()` or `import.meta` at its original module path.
  for m in modules do
    if m.name != part.file.name then
      for (id, stmt) in m.body do
        let some ordinal := GraphUnitId.localOrdinal (GraphUnitId.ofNat id) part.base part.file.nodes.size
          | throw s!"graph unit {id} is outside module base {part.base.toNat} and its {part.file.nodes.size} source units"
        if part.file.nodes[ordinal.toNat]?.any fun node =>
            let n := ESTree.Node.ofModuleItem node.item
            ModuleLocation.dependent part.absent n &&
              !(ModuleLocation.relocatable part.absent part.location n && !stmt matches .opaque ..) then
          throw s!"unit {ordinal.toNat} uses import() or import.meta and must stay in {part.file.name}"
  return modules

/-- The part's modules with local unit IDs, as the planner sees them. -/
private def GraphPart.current (part : GraphPart) : Except String Program := do
  let modules ← part.modules.mapM fun m => do
    let rows ← graphUnitsToFileOrdinals part.base part.file.nodes.size m.body
    let body := rows.map fun (ordinal, stmt) => (ordinal.toNat, stmt)
    return { m with body }
  return ⟨part.file.name, modules⟩

/-- With `retainRequests`, a module keeps its original dependencies. If the last
use of an imported name moves to a new module, keep a side-effect import so the
provider still loads in the same order relative to the other dependencies. -/
private def GraphPart.move (part : GraphPart) (current : Program) (request : MoveOperation)
    (retainRequests checkExact : Bool) : Except String GraphPart := do
  let modules ← part.build (placement current request)
    (fun name => (part.declared[name]?).getD (request.importPriority current name))
    (fun name => retainRequests && name != request.target && !part.declared.contains name)
    (if checkExact && request.importOrder matches .exact _ then some request else none)
  let declared := match request.importOrder with
    | .declared order => part.declared.insert request.target order
    | .exact _ => part.declared
  return { part with modules, declared }

/-- `requests`, each moving units out of the part's original module and
declaring its import list, planned at once. Every other module of the part
has a declared list, so no move retains earlier requests. `GraphState.planDeclared?`
checks each selection against the layout it would see in sequential moves.

For checked batches, `settle` already groups imports in declared order. Skipping
the stable sort preserves order within each provider and among missing providers,
so the same missing dependency is reported first. Inferred batches still need
the provisional order because `inferEdges` reads it before `settle`. -/
private def GraphPart.moveAll (part : GraphPart) (current : Program) (requests : List MoveOperation)
    (order : BatchOrder) : Except String GraphPart := do
  let moved : Std.HashSet FileUnitOrdinal := requests.foldl (fun s r =>
    s.insertMany (r.units.map FileUnitOrdinal.ofNat)) {}
  let spec : EsmSplit.ModuleAssignment :=
    { entry := current.entry
      modules := (current.modules.map fun m =>
        (m.name, m.body.filterMap fun (id, _) =>
          if m.name == part.file.name && moved.contains (FileUnitOrdinal.ofNat id) then none
          else some id)) ++
        requests.map fun r => (r.target, r.units) }
  let declared := requests.foldl (fun d r => d.insert r.target r.importOrder.order) part.declared
  let modules ← part.build spec (fun name => (declared[name]?).getD []) (fun _ => false) none
    (deferOrder := decide (order = .checked))
  return { part with modules, declared }

/-- Graph modules in reading order, each decoded at its offset in the
graph-wide identity space. Decoding a module as soon as it is read lets an
unsupported unit refuse before the rest of the graph is parsed. -/
structure GraphInput where
  files : Array (GraphModule × CoreJS.Module × List LinkedInput.TemplateSite) := #[]
  literalOrigin : Option LiteralWriterRoute.Origin := none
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
  /-- Authored atomic placement may check the same source again with new import lists. -/
  repeatSelections : Bool := false
  /-- Shared by every concrete module and the staged output decoder. -/
  profile : HostProfile := .openWorldReferences

/-- Finish lowering after discovery. The original parsed module graph, rather
than a proposed placement, determines the common representation. -/
def GraphInput.finishLowering (input : GraphInput) (entry : String) : GraphInput := Id.run do
  unless input.standIns.isEmpty do return input
  let original : Program := ⟨entry, input.files.toList.map (·.2.1)⟩
  let some h := ConstWriterLowering.check? original | return input
  let modules := h.program
  let files := input.files.map fun (file, raw, sites) =>
    (file, (modules.find raw.name).getD raw, sites)
  return { input with files, literalOrigin := some ⟨original, h⟩ }

def GraphInput.push (input : GraphInput) (file : GraphModule) : Except String GraphInput := do
  let (original, sites) ← (LinkedInput.decodeOperationsModule file.name file.nodes input.nextUnit.toNat
    input.absentKeys input.emptyMap input.profile).mapError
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
    (dynamicResource name request).mapError fun why => s!"dynamic import {request}: {why}"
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

structure CheckedGraph where
  program : Program
  parts : List GraphPart
  nodes : Array ESTree.TopLevel

/-- In the linked graph, each original module's public names resolve to its
original live cells, including when a generated module now owns a cell. -/
@[expose] def PreservesPublicExports (originals : List CoreJS.Module) (source candidate : Program) : Prop :=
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
    (originals : List CoreJS.Module) where
  installed : Program
  /-- Reuse the installed link at startup. Initialization may still have
  a linker error; a successful move has already linked its candidate. -/
  link : Except String (CheckedLink installed World.probe [])
  proof : MoveProof promises baseline installed
  publicExports : PreservesPublicExports originals baseline installed
  /-- The accepted selections, in request order, independent of the planner's modules. -/
  moves : List MoveOperation := []
  allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none

@[expose]
def CheckedLayout.strength {ps baseline originals} (layout : CheckedLayout ps baseline originals) : Strength :=
  layout.proof.strength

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
  widths : List Nat
  installed : Program
  /-- The link of `installed`, shared by every check: each links the same program. -/
  originalLink : Except String (OriginalLink installed)
  /-- Source declarations shared by candidate links. Each link allocates its own cells. -/
  bindings : Thunk BindingCache
  layout : CheckedLayout promises installed before.modules

/-- Reinstall the model-only provider on the decoded files. A decoder
failure must propagate before we consult the template registry. -/
@[expose]
def reinstall (actual : Except String Program) (templates : List LinkedInput.TemplateSite) :
    Except String Program :=
  actual >>= (LinkedInput.installTemplates · templates)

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

/-- Generated modules can export internal binding cells. Every original
module retains its public export names and the live cell of each name. -/
theorem GraphState.preservesPublicExports (state : GraphState) :
    PreservesPublicExports state.before.modules state.installed state.layout.installed :=
  state.layout.publicExports

private def GraphState.together (state : GraphState) (parts : Array GraphPart) : Program :=
  ⟨state.entry, parts.toList.flatMap (·.modules)⟩

def GraphState.checked (state : GraphState) : CheckedGraph :=
  { program := state.together state.parts, parts := state.parts.toList, nodes := state.nodes }

def literalSplit? (parts : Array GraphPart) : Option LiteralWriterRoute.Request := do
  let [part] := parts.toList | none
  let [a,b] := part.modules | none
  part.literalRequest? (if a.name == part.file.name then b else a)

theorem GraphState.checked_parts (state : GraphState) : state.checked.parts = state.parts.toList := by
  simp [GraphState.checked]

/-- The deployment guard scans the graph's array. Publication takes the
originals of precisely the flagged parts of the checked output. -/
theorem GraphState.noStandIns_iff (state : GraphState) :
    state.parts.any (·.standIn) = false ↔
      (state.checked.parts.filterMap fun part => if part.standIn then some part.original else none) = [] := by
  simp [checked, Array.any_eq_false, List.filterMap_eq_nil_iff]
  constructor
  · intro h part mem
    obtain ⟨i, hi, rfl⟩ := Array.mem_iff_getElem.mp mem
    exact h i hi
  · exact fun h i hi => h _ (Array.mem_iff_getElem.mpr ⟨i, hi, rfl⟩)

private def GraphState.Installed (state : GraphState) : Prop :=
  LinkedInput.installTemplates state.checked.program state.templates = .ok state.layout.installed ∧
    PlacementIntent.Realizes state.before state.widths state.layout.moves state.checked.program

def GraphInput.widths (input : GraphInput) : List Nat :=
  input.files.toList.map fun (file, _, _) => file.nodes.size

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
    let absent := ModuleLocation.absentImportMetaKeys input.absentKeys file.nodes
    let part : GraphPart :=
      { file, base := GraphUnitId.ofNat nodes.size, original, modules := [original]
        literalOrigin := input.literalOrigin
        standIn := input.standIns.contains file.name
        absent, emptyMap := input.emptyMap
        selectionRows := if input.repeatSelections then
          some (SelectionRows.prepare file.nodes ⟨file.name, input.emptyMap⟩ absent) else none }
    parts := parts.push part
    nodes := nodes ++ file.nodes
  let before : Program := ⟨entry, parts.toList.flatMap (·.modules)⟩
  checkGraph before
  let ⟨_⟩ ← PlacementIntent.check before input.widths [] before
  -- A site keeps its binding wherever its unit moves, so both layouts read the
  -- one template object the registry allocates for it.
  let installed ← LinkedInput.installTemplates before templates.toList
  let original := checkLink installed
  return { promises, entry, nodes, parts, templates := templates.toList, uses, before, installed, widths := input.widths
           originalLink := original.map fun link =>
             ⟨link, Thunk.mk fun _ => IncomingRegions.prepare? link.ready⟩
           bindings := Thunk.mk fun _ => BindingCache.ofProgram before
           layout := { installed, link := original, proof := .behavioral .allOutcomes (.initial rfl) (.initial rfl)
                       publicExports := preservesPublicExports_refl before.modules installed } }

private theorem GraphState.init_installed {ps entry input state}
    (initialized : GraphState.init ps entry input = .ok state) :
    state.Installed ∧ state.layout.moves = [] ∧ state.widths = input.widths ∧
      LinkedInput.installTemplates state.before state.templates = .ok state.installed := by
  simp only [GraphState.init, bind, Except.bind, pure, Except.pure] at initialized
  repeat' first | contradiction | split at initialized
  cases initialized
  have installed := ‹LinkedInput.installTemplates _ _ = .ok _›
  exact ⟨⟨installed, ‹PLift _›.down⟩, rfl, rfl, installed⟩

/-- The original link uses the input graph with its registered templates installed. -/
theorem GraphState.init_installation {ps entry input state}
    (initialized : GraphState.init ps entry input = .ok state) :
    LinkedInput.installTemplates state.before state.templates = .ok state.installed :=
  (init_installed initialized).2.2.2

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

/-- A successful graph rename leaves both checked CoreJS programs intact.
Their units, links and runs can be reused at any common display table. -/
theorem GraphState.rename_programs {state next : GraphState} {facts : GraphModule → RenameFacts}
    {op : RenameOperation} (accepted : state.rename facts op = .ok next) :
    next.installed = state.installed ∧ next.layout.installed = state.layout.installed := by
  dsimp only [GraphState.rename, bind, Except.bind] at accepted
  repeat' first | contradiction | split at accepted
  cases accepted
  exact ⟨rfl, rfl⟩

/-- Display edits leave the template registry used by output decoding intact. -/
theorem GraphState.rename_templates {state next : GraphState} {facts : GraphModule → RenameFacts}
    {op : RenameOperation} (accepted : state.rename facts op = .ok next) :
    next.templates = state.templates := by
  dsimp only [GraphState.rename, bind, Except.bind] at accepted
  repeat' first | contradiction | split at accepted
  cases accepted
  rfl

/-- Requests may use spellings introduced by earlier requests. Each step
checks the updated graph, but both installed programs stay fixed. -/
theorem GraphState.rename_sequence {state next : GraphState} {facts : GraphModule → RenameFacts}
    {ops : List RenameOperation}
    (accepted : ops.foldlM (fun s op => s.rename facts op) state = .ok next) :
    next.installed = state.installed ∧ next.layout.installed = state.layout.installed := by
  induction ops generalizing state with
  | nil => cases accepted; exact ⟨rfl, rfl⟩
  | cons op ops ih =>
    rw [List.foldlM_cons] at accepted
    cases step : state.rename facts op with
    | error why => rw [step] at accepted; contradiction
    | ok mid =>
      rw [step] at accepted
      obtain ⟨a, b⟩ := rename_programs step
      obtain ⟨c, d⟩ := ih (state := mid) accepted
      exact ⟨c.trans a, d.trans b⟩

private def GraphState.SafeNames (state : GraphState) (facts : GraphModule → RenameFacts) : Prop :=
  ∀ (i : Nat) (part : GraphPart), state.parts[i]? = some part →
    part.renames.Separated (facts part.file) ∧
    ∀ x, (facts part.file).namedInBody.contains x → part.renames.display x = x

private theorem GraphState.rename_safeNames {state next : GraphState} {facts : GraphModule → RenameFacts}
    {op : RenameOperation} (initial : state.SafeNames facts) (accepted : state.rename facts op = .ok next) :
    next.SafeNames facts := by
  dsimp only [GraphState.rename, bind, Except.bind] at accepted
  repeat' first | contradiction | split at accepted
  cases accepted
  rename_i part i found _ _ _ _ _ _ checked
  have atIndex : state.parts[i]? = some part := by
    simpa using List.mem_zipIdx_iff_getElem?.mp (List.mem_of_find?_eq_some found)
  obtain ⟨separated, named⟩ := initial _ _ atIndex
  obtain ⟨bound, rfl⟩ := Array.getElem?_eq_some_iff.mp atIndex
  intro j other member
  by_cases same : i = j
  · subst j
    simp [Array.set!, bound] at member
    subst other
    exact ⟨op.check_separated separated checked,
      fun x hx => (RenameOperation.check_preserves_body_name checked hx).trans (named x hx)⟩
  · apply initial j other
    simpa [Array.set!, same] using member

/-- Starting with fresh tables, renames may interleave parts and use intermediate
spellings. Each final table restores resolved identities and leaves targets that
the body scan flagged for inferred names unchanged. -/
theorem GraphState.rename_readback {state next : GraphState} {facts : GraphModule → RenameFacts}
    {ops : List RenameOperation}
    (fresh : ∀ (i : Nat) (part : GraphPart), state.parts[i]? = some part → part.renames = [])
    (accepted : ops.foldlM (fun s op => s.rename facts op) state = .ok next)
    {i : Nat} {part : GraphPart} (member : next.parts[i]? = some part) :
    (∀ x, (facts part.file).resolved.contains x → part.renames.restore (part.renames.display x) = x) ∧
    ∀ x, (facts part.file).namedInBody.contains x → part.renames.display x = x := by
  have initial : state.SafeNames facts := by
    intro j p hp
    rw [fresh j p hp]
    exact ⟨Renames.separated_empty _, fun _ _ => rfl⟩
  clear fresh
  have final : next.SafeNames facts := by
    induction ops generalizing state with
    | nil => cases accepted; exact initial
    | cons op ops ih =>
      rw [List.foldlM_cons] at accepted
      cases step : state.rename facts op with
      | error why => rw [step] at accepted; contradiction
      | ok mid =>
        rw [step] at accepted
        exact ih accepted (rename_safeNames initial step)
  obtain ⟨separated, named⟩ := final _ _ member
  exact ⟨fun _ hx => separated.restore_display hx, named⟩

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
(a binding left behind for a new module to import), the units elsewhere that read it. -/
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

/-- Recover the entry cells from the schedule proof on this exact link. -/
private theorem resolvedEntry {p : Program} {cells : EntryExports.Bindings}
    (link : CheckedLink p World.probe []) (found : exports World.probe p = some cells) :
    EntryExports.resolve p.entry link.linked = .ok cells := by
  rw [exports, link.equation, readExports] at found
  cases h : EntryExports.resolve p.entry link.linked <;> simp [h, Except.toOption] at found
  rw [found]

/-- Check the remaining original namespaces in order and retain both resolutions
and their permutation. Generated modules are outside this comparison. -/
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

/-- IDs index the original graph's flattened nodes, independently of evaluation
order. A comma-separated declaration shares one statement span across units;
use the individual declarator. Synthetic units have no source range. -/
def unitRange (nodes : Array ESTree.TopLevel) (id : Nat) : Option (Nat × Nat) := do
  let node ← nodes[id]?
  let span := match ESTreeUnits.declarators node with
    | #[d] => d.span <|> node.span
    | _ => node.span
  span.map fun s => (s.start, s.stop)

private def locateSource (nodes : Array ESTree.TopLevel) (unit : ScheduleUnit) : ScheduleUnit :=
  { unit with source := { unit.source with range := unitRange nodes unit.id } }

private def ScheduleFailure.withSources (failure : ScheduleFailure) (nodes : Array ESTree.TopLevel) :
    ScheduleFailure :=
  { failure with
    namedUnits := failure.namedUnits.map (locateSource nodes)
    movedUnits := failure.movedUnits.map (locateSource nodes)
    crossedUnits := failure.crossedUnits.map (locateSource nodes) }

private def AllOutcomesFailure.withSources (failure : AllOutcomesFailure) (nodes : Array ESTree.TopLevel) :
    AllOutcomesFailure :=
  { failure with
    namedUnits := failure.namedUnits.map (locateSource nodes)
    exchangeInventory := Thunk.mk fun _ => failure.exchangeInventory.get.map fun inventory =>
      { inventory with units := inventory.units.map (locateSource nodes) } }

private def checkLiteralRoute (parts : Array GraphPart) (after : Program) : Except String Unit := do
  if let some req := literalSplit? parts then
    unless (LiteralWriterRoute.route? req after).isSome do
      throw "cannot verify the imported writer and provider cell"

/-- One settled attempt. Keep the link and its lazy incoming-region index together.
Neither a successful link nor a planned placement is a motion proof. -/
private structure PreparedLayout (state : GraphState) where
  parts : Array GraphPart
  program : Program
  moves : List MoveOperation
  candidate : Program
  pair : CheckedProbePair state.installed candidate
  incoming : Thunk (Option (IncomingRegions pair.before.ready))

private def GraphState.beforeMotion (state : GraphState) (parts : Array GraphPart) (moves : List MoveOperation) :
    Except Refused (PreparedLayout state) := do
  let after := state.together parts
  named (checkGraph after)
  named (checkLiteralRoute parts after)
  let requested := state.layout.moves ++ moves
  let ⟨_⟩ ← named (PlacementIntent.check state.before state.widths requested after)
  let candidate ← named (LinkedInput.installTemplates after state.templates)
  -- `checkProbePair state.installed candidate`, with the original side shared.
  let shared ← named (state.originalLink.mapError ("original linker: " ++ ·))
  let pair : CheckedProbePair state.installed candidate :=
    ⟨shared.link, ← named ((checkLinkCached candidate state.bindings.get).mapError ("candidate linker: " ++ ·))⟩
  return ⟨parts, after, requested, candidate, pair, shared.incoming⟩

private def PreparedLayout.checkExports {state : GraphState} (prep : PreparedLayout state)
    (entryExports : SameExports state.installed prep.candidate) :
    Except Refused (PLift (PreservesPublicExports state.before.modules state.installed prep.candidate)) := do
  let candidate := prep.candidate
  let pair := prep.pair
  -- Both ordered and exchanged schedules already proved the entry comparison.
  -- Reuse it only when both installations name this original module as entry.
  let others := state.before.modules.filter fun m =>
    decide (¬ (m.name = state.installed.entry ∧ m.name = candidate.entry))
  let ⟨matched⟩ ← checkPublicExports prep.parts prep.program pair.before.linked pair.after.linked others
  return ⟨by
    intro w display sourceLink candidateLink m hm cells resolved
    have beforeScopes : sourceLink.linked = pair.before.linked :=
      linkedScopes_eq sourceLink (pair.before.forWorld w display)
    have afterScopes : candidateLink.linked = pair.after.linked :=
      linkedScopes_eq candidateLink (pair.after.forWorld w display)
    rw [beforeScopes] at resolved
    rw [afterScopes]
    by_cases entry : m.name = state.installed.entry ∧ m.name = candidate.entry
    · obtain ⟨a, b, ha, hb, same⟩ := entryExports World.probe
      rw [entry.1, resolvedEntry pair.before ha] at resolved
      cases resolved
      exact ⟨b, by rw [entry.2]; exact resolvedEntry pair.after hb, same⟩
    have other : m ∈ others := List.mem_filter.mpr ⟨hm, by simpa only [decide_eq_true_eq] using entry⟩
    obtain ⟨a, b, ha, hb, same⟩ := matched m other
    rw [ha] at resolved
    cases resolved
    exact ⟨b, hb, same⟩⟩

private def PreparedLayout.finish {state : GraphState} (prep : PreparedLayout state) :
    Except Refused (CheckedLayout state.promises state.installed state.before.modules) := do
  let pair := prep.pair
  -- The schedule check may refuse first while public names also differ.
  let edges : Unit → List BackEdge := fun _ => state.before.modules.flatMap fun original =>
    let resolve := (EntryExports.resolve original.name ·)
    match resolve pair.before.linked, resolve pair.after.linked with
    | .ok a, .ok b => backEdges prep.parts original prep.program a b
    | _, _ => []
  let checked ← (checkMoveNaming state.promises pair (allowInitializerSwap := true)
      (incoming := prep.incoming)).mapError
    fun (refused : MoveRefusal) =>
      ({ reason := refused.reason, units := refused.units.map GraphUnitId.ofNat, backEdges := edges (),
         scheduleFailure := refused.scheduleFailure.map (·.withSources state.nodes) } : Refused)
  let ⟨publicExports⟩ ← prep.checkExports checked.exports
  return {
    installed := prep.candidate
    link := .ok pair.after
    moves := prep.moves
    proof := checked.proof
    allOutcomesFailure := checked.allOutcomesFailure.map fun detail =>
      Thunk.mk fun _ => detail.get.withSources state.nodes
    publicExports }

/-- Check the layout `parts` against the original graph: the linked schedules
and every original module's public live cells. A refusal names graph-wide units. -/
private def GraphState.check (state : GraphState) (parts : Array GraphPart) (moves : List MoveOperation) :
    Except Refused (CheckedLayout state.promises state.installed state.before.modules) := do
  let prep ← state.beforeMotion parts moves
  prep.finish

private theorem of_mapError_ok {x : Except ε α} {f : ε → δ} {v : α}
    (h : x.mapError f = .ok v) : x = .ok v := by
  cases x <;> cases h <;> rfl

private theorem collectRows {α β γ : Type} {files : Array α} {initial final : β}
    {step : α → β → Except String (ForInStep β)} (rows : β → List γ) (row : α → γ)
    (one : ∀ x s, ∃ t, step x s = .ok (.yield t) ∧ rows t = rows s ++ [row x])
    (done : forIn files initial step = .ok final) :
    rows final = rows initial ++ files.toList.map row := by
  rw [← Array.forIn_toList] at done
  generalize files.toList = xs at *
  induction xs generalizing initial with
  | nil => cases done; simp
  | cons x xs ih =>
    obtain ⟨t, yieldStep, added⟩ := one x initial
    simp only [List.forIn_cons, yieldStep, bind, Except.bind] at done
    rw [ih done, added]
    simp

/-- Every file, including a selectively lowered helper, gets the flag
computed from its discovery name. Keep the exact original module too. -/
theorem GraphState.init_sources {ps entry input state}
    (initialized : GraphState.init ps entry input = .ok state) :
    state.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) =
      input.files.toList.map (fun x => (x.1.name, x.2.1, input.standIns.contains x.1.name)) := by
  simp only [GraphState.init, bind, Except.bind, pure, Except.pure] at initialized
  repeat' first | contradiction | split at initialized
  cases initialized
  rename_i loop _ _ _ _ _ _ _ _ _
  exact collectRows (done := loop)
    (fun s => s.2.1.toList.map (fun p => (p.file.name, p.original, p.standIn)))
    (fun x => (x.1.name, x.2.1, input.standIns.contains x.1.name))
    (fun x s => ⟨_, rfl, by simp⟩)

/-- Full decoding appends a file and keeps the set of summarized providers. -/
theorem GraphInput.push_sources {input next : GraphInput} {file}
    (pushed : input.push file = .ok next) :
    next.standIns = input.standIns ∧ ∃ original sites,
      next.files = input.files.push (file, original, sites) := by
  simp only [GraphInput.push, bind, Except.bind, pure, Except.pure] at pushed
  repeat' first | contradiction | split at pushed
  cases pushed
  exact ⟨rfl, _, _, rfl⟩

/-- The selective and whole-module paths both record the requested name. -/
theorem GraphInput.pushStandIn_sources {input next : GraphInput} {name summary deps}
    (pushed : input.pushStandIn name summary = .ok (next, deps)) :
    next.standIns = input.standIns ++ [name] ∧ ∃ file original,
      next.files = input.files.push (file, original, []) ∧ file.name = name := by
  unfold GraphInput.pushStandIn at pushed
  have result := of_mapError_ok pushed
  simp only [bind, Except.bind, pure, Except.pure] at result
  repeat' first | contradiction | split at result
  cases result
  refine ⟨rfl, _, _, rfl, ?_⟩
  simp only [Option.getD]
  split
  · rename_i found
    simp only [Option.bind_eq_some_iff, Option.some.injEq] at found
    obtain ⟨_, _, _, _, _, fromAST, _, _, rfl⟩ := found
    simp only [Except.toOption] at fromAST
    split at fromAST <;> try contradiction
    cases fromAST
    rename_i decoded
    simp only [GraphModule.fromAST, bind, Except.bind, pure, Except.pure] at decoded
    repeat' first | contradiction | split at decoded
    cases decoded
    rfl
  · rfl

private theorem GraphInput.pushMany_keeps {input next : GraphInput} {files : List GraphModule}
    (rest : files.foldlM GraphInput.push input = .ok next) :
    next.standIns = input.standIns ∧ ∀ row ∈ input.files, row ∈ next.files := by
  induction files generalizing input with
  | nil => cases rest; simp
  | cons file files ih =>
    rw [List.foldlM_cons] at rest
    cases step : input.push file with
    | error why => rw [step] at rest; contradiction
    | ok mid =>
      rw [step] at rest
      obtain ⟨flags, _, _, added⟩ := push_sources step
      obtain ⟨same, kept⟩ := ih (input := mid) rest
      refine ⟨same.trans flags, fun row mem => kept row ?_⟩
      rw [added]
      exact Array.mem_push.mpr (.inl mem)

private theorem GraphState.init_provider {input discovered : GraphInput} {ps entry state}
    {files : List GraphModule} {file original sites}
    (present : (file, original, sites) ∈ input.files)
    (rest : files.foldlM GraphInput.push input = .ok discovered)
    (initialized : GraphState.init ps entry discovered = .ok state) :
    (file.name, original, input.standIns.contains file.name) ∈
      state.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) := by
  obtain ⟨same, kept⟩ := GraphInput.pushMany_keeps rest
  rw [init_sources initialized, same]
  exact List.mem_map.mpr ⟨(file, original, sites), by simpa using kept _ present, rfl⟩

/-- A summarized provider stays marked after later full decodes, even
when every selected declaration is concrete. -/
theorem GraphState.init_standIn {input preview discovered : GraphInput} {name summary deps}
    {files : List GraphModule} {ps entry state}
    (added : input.pushStandIn name summary = .ok (preview, deps))
    (rest : files.foldlM GraphInput.push preview = .ok discovered)
    (initialized : GraphState.init ps entry discovered = .ok state) :
    ∃ part ∈ state.parts, part.file.name = name ∧ part.standIn = true := by
  obtain ⟨flags, file, original, appended, named⟩ := GraphInput.pushStandIn_sources added
  have row := init_provider (file := file) (original := original) (sites := [])
    (by simp [appended]) rest initialized
  have marked : preview.standIns.contains file.name = true := by simp [named, flags]
  rw [marked, named] at row
  obtain ⟨part, inside, eq⟩ := List.mem_map.mp row
  exact ⟨part, by simpa using inside, (Prod.mk.inj eq).1, (Prod.mk.inj (Prod.mk.inj eq).2).2⟩

/-- A fully decoded file keeps its original module and unmarked status.
Discovery must not have already summarized the same name. -/
theorem GraphState.init_decoded {input full discovered : GraphInput} {file : GraphModule}
    {files : List GraphModule} {ps entry state}
    (fresh : input.standIns.contains file.name = false)
    (added : input.push file = .ok full)
    (rest : files.foldlM GraphInput.push full = .ok discovered)
    (initialized : GraphState.init ps entry discovered = .ok state) :
    ∃ original sites, full.files = input.files.push (file, original, sites) ∧
      (file.name, original, false) ∈ state.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) := by
  obtain ⟨flags, original, sites, appended⟩ := GraphInput.push_sources added
  refine ⟨original, sites, appended, ?_⟩
  have row := init_provider (file := file) (original := original) (sites := sites)
    (by simp [appended]) rest initialized
  rwa [flags, fresh] at row

private theorem GraphState.beforeMotion_checked {state : GraphState} {parts moves prep}
    (prepared : state.beforeMotion parts moves = .ok prep) :
    LinkedInput.installTemplates (state.together parts) state.templates = .ok prep.candidate ∧
    PlacementIntent.Realizes state.before state.widths prep.moves (state.together parts) ∧
    prep.moves = state.layout.moves ++ moves ∧ prep.parts = parts ∧ prep.program = state.together parts := by
  simp only [GraphState.beforeMotion, named, bind, Except.bind, pure, Except.pure] at prepared
  repeat' first | contradiction | split at prepared
  cases prepared
  refine ⟨?_, ‹PLift (PlacementIntent.Realizes ..)›.down, rfl, rfl, rfl⟩
  apply of_mapError_ok
  assumption

private theorem GraphState.check_installed {state : GraphState} {parts moves layout}
    (accepted : state.check parts moves = .ok layout) :
    ({ state with parts, layout } : GraphState).Installed ∧ layout.moves = state.layout.moves ++ moves := by
  cases h : state.beforeMotion parts moves with
  | error => simp [GraphState.check, h, bind, Except.bind] at accepted
  | ok prep =>
    obtain ⟨installed, placed, requested, _⟩ := beforeMotion_checked h
    simp only [GraphState.check, h, PreparedLayout.finish, bind, Except.bind, pure, Except.pure] at accepted
    repeat' first | contradiction | split at accepted
    cases accepted
    exact ⟨⟨installed, placed⟩, requested⟩

private structure ValidatedMove where
  part : GraphPart
  index : Nat
  current : Program
  units : List GraphUnitId

/-- Name the original file a refusal comes from unless the request names it as its source. -/
private def inFile (part : GraphPart) (request : MoveOperation) (why : String) : String :=
  if part.file.name == request.source then why else s!"{part.file.name}: {why}"

/-- Validate a move against a layout before constructing it. The batch planner
also supplies the targets taken by preceding moves and any local programs
already converted from these same parts. -/
private def GraphState.validateMove (state : GraphState) (parts : Array GraphPart)
    (existing : List String) (taken : String → Bool) (request : MoveOperation)
    (currentAt? : Nat → Option Program := fun _ => none) : Except String ValidatedMove := do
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
  let current ← match currentAt? index with
    | some current => pure current
    | none => part.current.mapError fun why => s!"{part.file.name}: {why}"
  (request.checkSelection current part.location (some part.file.nodes) part.absent part.selectionRows).mapError
    (inFile part request)
  return { part, index, current, units := request.units.map fun unit =>
    GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat unit) }

/-- Apply `request` to `parts` without checking the layout, returning its graph-wide units. -/
private def GraphState.plan (state : GraphState) (parts : Array GraphPart) (existing : List String)
    (request : MoveOperation) (retainRequests : Bool) (checkExact : Bool := true) :
    Except String (Array GraphPart × List GraphUnitId) := do
  let ⟨part, index, current, units⟩ ← state.validateMove parts existing
    (fun name => ((state.together parts).find name).isSome) request
  let moved ← (part.move current request retainRequests checkExact).mapError (inFile part request)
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
    (existing : List String) (moves : List MoveOperation) (order : BatchOrder) :
    Option (Array GraphPart × List (List GraphUnitId)) := do
  let mut taken : Std.HashSet String := Std.HashSet.ofList
    ((state.together parts).modules.map (·.name))
  let mut moved : Std.HashSet (Nat × FileUnitOrdinal) := {}
  -- All selections see the same parts until the construction loop below.
  let mut byPart : Std.HashMap Nat (Program × Array MoveOperation) := {}
  let mut selected := #[]
  for request in moves do
    guard (request.importOrder matches .declared _)
    let ⟨part, index, current, units⟩ ← (state.validateMove parts existing taken.contains request
      (fun i => byPart[i]?.map Prod.fst)).toOption
    guard (request.source == part.file.name)
    guard (part.modules.all fun m => part.declared.contains m.name)
    -- The original layout shows every unit-local condition; a unit an earlier
    -- move of the batch took is no longer in the original module.
    guard (request.units.all fun unit =>
      !moved.contains (index, FileUnitOrdinal.ofNat unit))
    moved := request.units.foldl (fun s unit =>
      s.insert (index, FileUnitOrdinal.ofNat unit)) moved
    taken := taken.insert request.target
    let requests := (byPart.getD index (current, #[])).2
    byPart := byPart.insert index (current, requests.push request)
    selected := selected.push units
  let mut parts := parts
  for (index, current, requests) in byPart.toList do
    let part ← parts[index]?
    parts := parts.set! index (← (part.moveAll current requests.toList order).toOption)
  return (parts, selected.toList)

private abbrev BatchPlan := Array GraphPart × List (List GraphUnitId)

/-- Apply `moves` to `parts` in order without checking any layout. A planning
refusal names the position (from 1) of its move. -/
private def GraphState.planAll (state : GraphState) (parts : Array GraphPart) (existing : List String)
    (moves : List MoveOperation) (retainRequests : Bool) (bulk : Option BatchPlan) :
    Except (Nat × String) BatchPlan := do
  if let some planned := bulk then
    return planned
  let mut parts := parts
  let mut selected := #[]
  for (request, k) in moves.zipIdx do
    let (next, units) ← (state.plan parts existing request retainRequests).mapError fun why => (k + 1, why)
    parts := next
    selected := selected.push units
  return (parts, selected.toList)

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
private def GraphState.inferEdges (state : GraphState) (parts : Array GraphPart) (fromModule : CoreJS.Module)
    (targets : List String) (planned : Array GraphPart) :
    Except Refusal (List (String × List String)) := do
  let before := state.together parts
  let source := fromModule.name
  let original := fromModule.imports.map (·.source)
  let graph := state.together planned
  let units (name : String) := ((graph.find name).map (·.body.map Prod.fst)).getD []
  -- The entry has no importer to route through a continuation. Check its
  -- original order directly so a refusal still identifies the first mismatch.
  let retained := if source == state.entry then [] else units source
  let (leading, continuation) ← match retained with
    | [] => pure (targets, [])
    | first :: rest => do
      let last := rest.getLast?.getD first
      let leading := targets.takeWhile fun target => (units target).all (· < first)
      let continuation := targets.drop leading.length
      if continuation.all (fun target => (units target).all (· > last)) then
        unless continuation.isEmpty do
          unless parts.any (·.file.name == source) do
            throw (Refusal.ofReason "a retained startup interval requires an original source module")
        pure (leading, continuation)
      else pure (targets, [])
  let dependencies := fun (name : String) =>
    ((graph.find name).map fun m => m.imports.map (·.source)).getD []
  let chain := leading ++ [source] ++ continuation
  let mut orders := []
  let mut predecessor : Option String := none
  for name in chain do
    let originalRequests := if name == source then original else []
    let order := (originalRequests ++ predecessor.toList ++ dependencies name).eraseDups
    orders := (name, order) :: orders
    predecessor := some name
  if let some last := continuation.getLast? then
    let mut routed := false
    let loaded := before.evalOrder
    for importer in before.modules do
      let requests := (importer.imports.map (·.source)).eraseDups
      if importer.name != source && requests.contains source then
        -- A previous batch already fixed this request list.
        if parts.any (·.declared.contains importer.name) then
          throw (Refusal.ofReason s!"{importer.name}: startup continuation would change declared imports")
        let order := requests.flatMap fun request =>
          if request == source then [last, source] else [request]
        orders := (importer.name, order) :: orders
        routed := routed || loaded.contains importer.name
    unless routed do
      throw (Refusal.ofReason "startup continuations require a reachable static importer of the source")
  return orders

/-- Keep the compatibility spelling's child positions on planning errors only. -/
private def batchRefusal (order : BatchOrder) (selected : List (List GraphUnitId)) (kind : RefusalKind)
    (refused : Refused) : Refusal :=
  if order = .preserve then refused.toRefusal kind else
  let implicated := (selected.zipIdx.filter fun (units, _) => units.any refused.units.contains).map (·.2 + 1)
  { refused.toRefusal kind with implicated := if implicated.isEmpty then none else some implicated }

/-- Inference owns the import lists. Never replace an explicit declaration. -/
private def GraphState.inferenceSource (state : GraphState) (parts : Array GraphPart)
    (moves : List MoveOperation) (imports : List (String × List String)) (order : BatchOrder) :
    Except Refusal (Option CoreJS.Module) := do
  if order = .checked then return none
  let first :: _ := moves | throw (Refusal.ofReason "expected at least one startup phase")
  unless imports.isEmpty && moves.all (fun m => m.source == first.source && decide (m.importOrder = .exact [])) do
    throw (Refusal.ofReason "inference needs one source and no declared import lists")
  let some source := (state.together parts).find first.source |
    throw (Refusal.ofReason s!"the phase source `{first.source}` does not name a current module")
  return some source

/-- Plan all selections before deriving edges. A provisional declaration defers
the target's import check until `settle`, when all its providers are known. -/
private def GraphState.prepareBatch (state : GraphState) (parts : Array GraphPart) (existing : List String)
    (moves : List MoveOperation) (imports : List (String × List String)) (order : BatchOrder) :
    Except Refusal (Bool → Except Refusal BatchPlan) := do
  let fromModule ← state.inferenceSource parts moves imports order
  let declared ← (declare parts imports).mapError Refusal.ofReason
  let requests := if fromModule.isSome then moves.map fun m => { m with importOrder := .declared [] } else moves
  -- The fully declared path never retains requests. Both attempts start from
  -- these exact parts and move selections; only serial planning needs the flag.
  let bulk := state.planDeclared? declared existing requests order
  return fun retainRequests => do
    let (planned, selected) ← (state.planAll declared existing requests retainRequests bulk).mapError fun (k, why) =>
      let kind := if order = .preserve then "phase" else "move"
      { reason := s!"{kind} {k}: {why}", implicated := some [k], planned := true : Refusal }
    let orders ← match fromModule with
      | none => pure []
      | some source => state.inferEdges parts source (moves.map (·.target)) planned
    let ready ← (declare planned orders).mapError Refusal.ofReason
    let parts ← (state.settle ready).mapError (batchRefusal order selected .importList)
    return (parts, selected)

private def GraphState.planBatch (state : GraphState) (parts : Array GraphPart) (existing : List String)
    (moves : List MoveOperation) (imports : List (String × List String)) (order : BatchOrder)
    (retainRequests : Bool) : Except Refusal BatchPlan := do
  let plan ← state.prepareBatch parts existing moves imports order
  plan retainRequests

/-- Propose declarations for selector ownership without checking an intermediate
graph per source. The caller still checks the resulting whole declared batch.
The provisional parts are never installed or paired with a layout proof. -/
def GraphState.inferredImports (state : GraphState) (existing : List String)
    (moves : List MoveOperation) : Except Refusal (List (String × List String) × Array GraphPart) := do
  let mut parts := state.parts
  let sources := (moves.map (·.source)).eraseDups
  -- A provider's continuation must reach its importers before their own plans
  -- fix their request lists. Keep any unreached source for normal validation.
  let sources := match sources with
    | _ :: _ :: _ => (((state.together parts).evalOrder.filter sources.contains) ++ sources).eraseDups
    | _ => sources
  for source in sources do
    let selected := moves.filter (·.source == source)
    let sorted := selected.mergeSort fun a b => a.units.headD 0 ≤ b.units.headD 0
    let (planned, _) ← state.planBatch parts existing sorted [] .preserve false
    parts := planned
  return (parts.toList.flatMap (·.declared.toList), parts)

private def GraphState.orderMismatch (state : GraphState) (candidateOrder : List Nat) : Refusal :=
  let originalOrder := state.startupUnits
  let shared := (originalOrder.zip candidateOrder).takeWhile fun (a, b) => a == b
  let describe := fun (order : List Nat) => match order[shared.length]? with
    | none => "end of startup"
    | some id => match state.locateUnit (GraphUnitId.ofNat id) with
      | some (module, ordinal) => s!"{module} unit {ordinal.toNat}"
      | none => s!"linked unit {id}"
  Refusal.ofReason s!"phases change startup order at position {shared.length}: expected {describe originalOrder}, found {describe candidateOrder}"

private def GraphState.checkBatchOrder (state : GraphState) (order : BatchOrder) (parts : Array GraphPart) :
    Except Refusal Unit := do
  if order = .preserve then
    let units := evaluationUnits (state.together parts)
    unless units = state.startupUnits do throw (state.orderMismatch units)

/-- One checker for declared and inferred edges. Exact order is relative to
the current graph, while the link and placement proofs use the baseline. -/
private def GraphState.checkBatch (state : GraphState) (moves : List MoveOperation) (order : BatchOrder)
    (plan : Array GraphPart × List (List GraphUnitId)) : Except Refusal GraphState := do
  let (parts, selected) := plan
  state.checkBatchOrder order parts
  let layout ← (state.check parts moves).mapError (batchRefusal order selected .other)
  return { state with parts, layout }

/-- A linked, export-checked candidate for inspection before the schedule check.
Only the diagnostic result of that check is available, never a next graph. -/
structure BatchAttempt (state : GraphState) where
  private mk ::
  parts : Array GraphPart
  program : Program
  candidate : Program
  pair : CheckedProbePair state.installed candidate
  entryExports : SameExports state.installed candidate
  publicExports : PreservesPublicExports state.before.modules state.installed candidate
  resume : Thunk (Except Refusal Strength)

private def PreparedLayout.resume {state : GraphState} (prep : PreparedLayout state)
    (order : BatchOrder) (selected : List (List GraphUnitId)) : Except Refusal GraphState := do
  let layout ← prep.finish.mapError (batchRefusal order selected .other)
  return { state with parts := prep.parts, layout }

/-- Check the order and link the supplied plan without invoking the planner again. -/
private def GraphState.preparePlanned (state : GraphState) (moves : List MoveOperation)
    (order : BatchOrder) (plan : BatchPlan) : Except Refusal (PreparedLayout state) := do
  state.checkBatchOrder order plan.1
  (state.beforeMotion plan.1 moves).mapError (batchRefusal order plan.2 .other)

/-- Check the entry and the original modules on the same links as the motion proof. -/
abbrev ExportGate (s : GraphState) (candidate : Program) :=
  Thunk (Except Refusal (PLift (SameExports s.installed candidate ∧
    PreservesPublicExports s.before.modules s.installed candidate)))

private def PreparedLayout.exportGate {state : GraphState} (prep : PreparedLayout state)
    (order : BatchOrder) (selected : List (List GraphUnitId)) : ExportGate state prep.candidate :=
  Thunk.mk fun _ => do
    if matched : exportsMatchFrom prep.pair.before prep.pair.after then
      let entry := prep.pair.sameExports matched
      let ⟨rest⟩ ← (prep.checkExports entry).mapError (batchRefusal order selected .other)
      return ⟨And.intro entry rest⟩
    else throw (Refusal.ofReason "entry exports differ")

/-- Both inspection points share planning, the order guard and the installed link. -/
private def GraphState.prepareInspection (state : GraphState) (existing : List String) (moves : List MoveOperation)
    (imports : List (String × List String)) (order : BatchOrder) (retain : Bool) :
    Except Refusal (PreparedLayout state × List (List GraphUnitId)) := do
  let (parts, selected) ← state.planBatch state.parts existing moves imports order retain
  let prep ← state.preparePlanned moves order (parts, selected)
  return (prep, selected)

/-- Inspect exactly one plan. The flag is a planning input, not a claim that
the batch selector would try or choose this plan. Compare exports independently
so a schedule refusal does not hide a change to a public cell. -/
def GraphState.inspectBatch (state : GraphState) (existing : List String) (moves : List MoveOperation)
    (imports : List (String × List String)) (order : BatchOrder) (retainRequests : Bool) :
    Except Refusal (BatchAttempt state) := do
  let (prep, selected) ← state.prepareInspection existing moves imports order retainRequests
  let ⟨entry, others⟩ := (← (prep.exportGate order selected).get).down
  return ⟨prep.parts, prep.program, prep.candidate, prep.pair, entry, others,
    Thunk.mk fun _ => (prep.resume order selected).map (·.layout.strength)⟩

/-- The ordinary check on one fixed plan, before retry selection. -/
def GraphState.batchVerdict (state : GraphState) (existing : List String) (moves : List MoveOperation)
    (imports : List (String × List String)) (order : BatchOrder) (retainRequests : Bool) :
    Except Refusal Strength := do
  let plan ← state.planBatch state.parts existing moves imports order retainRequests
  (state.checkBatch moves order plan).map (·.layout.strength)

private theorem PreparedLayout.resume_eq {state : GraphState} {parts moves order selected prep}
    (ordered : state.checkBatchOrder order parts = .ok ())
    (prepared : state.beforeMotion parts moves = .ok prep) :
    prep.resume order selected = state.checkBatch moves order (parts, selected) := by
  obtain ⟨_, _, _, same, _⟩ := GraphState.beforeMotion_checked prepared
  simp only [PreparedLayout.resume, GraphState.checkBatch, GraphState.check, ordered, prepared,
    bind, Except.bind, same]

/-- Test observation of one settled batch, before either motion or exports
has been checked. The continuation checks this same preparation. -/
structure MotionAttempt (state : GraphState) where
  private mk ::
  parts : Array GraphPart
  program : Program
  candidate : Program
  pair : CheckedProbePair state.installed candidate
  checkExports : ExportGate state candidate
  resume : Thunk (Except Refusal Strength)

/-- Stop immediately after the actual link. The flag specifies one plan, so
there is no retry selection and observing does not run the continuation. -/
def GraphState.observeBeforeMotion (state : GraphState) (existing : List String) (moves : List MoveOperation)
    (imports : List (String × List String)) (order : BatchOrder) (retain : Bool) :
    Except Refusal (MotionAttempt state) := do
  let (prep, selected) ← state.prepareInspection existing moves imports order retain
  return ⟨prep.parts, prep.program, prep.candidate, prep.pair, prep.exportGate order selected,
    Thunk.mk fun _ => (prep.resume order selected).map (·.layout.strength)⟩

/-- These are the settled parts for the supplied request flag. Selection
of a winning attempt is a separate question. -/
def GraphState.FromBatchPlan (state : GraphState) (existing : List String) (moves : List MoveOperation)
    (imports : List (String × List String)) (order : BatchOrder) (retain : Bool) (parts : Array GraphPart) : Prop :=
  ∃ selected, state.planBatch state.parts existing moves imports order retain = .ok (parts, selected)

private theorem GraphState.observeBeforeMotion_spec {s : GraphState} {existing moves imports order retain a}
    (ok : s.observeBeforeMotion existing moves imports order retain = .ok a) :
    (LinkedInput.installTemplates a.program s.templates = .ok a.candidate ∧
      PlacementIntent.Realizes s.before s.widths (s.layout.moves ++ moves) a.program) ∧
    a.program = ⟨s.entry, a.parts.toList.flatMap (·.modules)⟩ ∧
    s.FromBatchPlan existing moves imports order retain a.parts := by
  unfold GraphState.observeBeforeMotion GraphState.prepareInspection GraphState.preparePlanned at ok
  cases plan : s.planBatch s.parts existing moves imports order retain with
  | error => simp [plan, bind, Except.bind] at ok
  | ok p =>
    obtain ⟨parts, selected⟩ := p
    cases ordered : s.checkBatchOrder order parts with
    | error => simp [plan, ordered, bind, Except.bind] at ok
    | ok u =>
      cases u
      cases prepared : s.beforeMotion parts moves with
      | error => simp [plan, ordered, prepared, bind, Except.bind, Except.mapError] at ok
      | ok prep =>
        simp only [plan, ordered, prepared, bind, Except.bind,
          Except.mapError, pure, Except.pure] at ok
        cases ok
        obtain ⟨installed, placed, requested, partEq, program⟩ := beforeMotion_checked prepared
        refine ⟨?_, by simp [program, partEq, GraphState.together], selected, ?_⟩
        · simpa only [program, requested] using And.intro installed (requested ▸ placed)
        · simpa only [partEq] using plan

/-- The proof of schedule equivalence is about this installed candidate, whose
placement has already been checked for the caller's accumulated requests. -/
theorem GraphState.observeBeforeMotion_placement {s : GraphState} {existing moves imports order retain a}
    (ok : s.observeBeforeMotion existing moves imports order retain = .ok a) :
    LinkedInput.installTemplates a.program s.templates = .ok a.candidate ∧
    PlacementIntent.Realizes s.before s.widths (s.layout.moves ++ moves) a.program :=
  (observeBeforeMotion_spec ok).1

/-- The linked candidate came from the settled parts for this exact planning flag. -/
theorem GraphState.observeBeforeMotion_parts {s : GraphState} {existing moves imports order retain a}
    (ok : s.observeBeforeMotion existing moves imports order retain = .ok a) :
    a.program = ⟨s.entry, a.parts.toList.flatMap (·.modules)⟩ ∧
    s.FromBatchPlan existing moves imports order retain a.parts :=
  (observeBeforeMotion_spec ok).2

/-- Discarding the observation preserves the entire verdict, including early
refusals and the priority of motion over exports in a prepared layout. -/
theorem GraphState.observeBeforeMotion_erase (state : GraphState) (existing : List String)
    (moves : List MoveOperation) (imports : List (String × List String)) (order : BatchOrder) (retain : Bool) :
    ((state.observeBeforeMotion existing moves imports order retain).bind fun a => a.resume.get) =
      state.batchVerdict existing moves imports order retain := by
  unfold GraphState.observeBeforeMotion GraphState.prepareInspection GraphState.preparePlanned
  cases plan : state.planBatch state.parts existing moves imports order retain with
  | error => simp [GraphState.batchVerdict, plan, bind, Except.bind]
  | ok p =>
    obtain ⟨parts, selected⟩ := p
    cases ordered : state.checkBatchOrder order parts with
    | error =>
      simp [GraphState.batchVerdict, GraphState.checkBatch,
        plan, ordered, bind, Except.bind, Except.map]
    | ok u =>
      cases u
      cases prepared : state.beforeMotion parts moves with
      | error =>
        simp [GraphState.batchVerdict, GraphState.checkBatch, GraphState.check,
          plan, ordered, prepared, bind, Except.bind, Except.mapError, Except.map]
      | ok prep =>
        simp only [GraphState.batchVerdict, plan, ordered, prepared,
          bind, Except.bind, Except.mapError, pure, Except.pure]
        exact congrArg (fun r : Except Refusal GraphState => r.map (·.layout.strength))
          (prep.resume_eq ordered prepared)

private theorem GraphState.inspectBatch_spec {state : GraphState} {existing moves imports order retain attempt}
    (ok : state.inspectBatch existing moves imports order retain = .ok attempt) :
    (LinkedInput.installTemplates attempt.program state.templates = .ok attempt.candidate ∧
    PlacementIntent.Realizes state.before state.widths (state.layout.moves ++ moves) attempt.program ∧
    attempt.resume.get = state.batchVerdict existing moves imports order retain) ∧
    attempt.program = ⟨state.entry, attempt.parts.toList.flatMap (·.modules)⟩ ∧
    state.FromBatchPlan existing moves imports order retain attempt.parts := by
  unfold GraphState.inspectBatch GraphState.prepareInspection GraphState.preparePlanned at ok
  cases plan : state.planBatch state.parts existing moves imports order retain with
  | error => simp [plan, bind, Except.bind] at ok
  | ok p =>
    obtain ⟨parts, selected⟩ := p
    cases ordered : state.checkBatchOrder order parts with
    | error => simp [plan, ordered, bind, Except.bind] at ok
    | ok u =>
      cases u
      cases prepared : state.beforeMotion parts moves with
      | error => simp [plan, ordered, prepared, bind, Except.bind, Except.mapError] at ok
      | ok prep =>
        obtain ⟨installed, placed, requested, partEq, program⟩ := beforeMotion_checked prepared
        rw [requested] at placed
        simp only [plan, ordered, prepared, bind, Except.bind,
          Except.mapError, pure, Except.pure] at ok
        repeat' first | contradiction | split at ok
        cases ok
        refine ⟨?_, by simp [program, partEq, GraphState.together], selected, ?_⟩
        · simp only [program, installed, placed, GraphState.batchVerdict, plan, bind, Except.bind,
          PreparedLayout.resume_eq ordered prepared, true_and]
          rfl
        · simpa only [partEq] using plan

/-- The observed candidate installs the requested placement. Resuming gives the
ordinary check's strength or exact refusal, even on a plan that would lose a retry. -/
theorem GraphState.inspectBatch_checked {state : GraphState} {existing moves imports order retain attempt}
    (ok : state.inspectBatch existing moves imports order retain = .ok attempt) :
    LinkedInput.installTemplates attempt.program state.templates = .ok attempt.candidate ∧
    PlacementIntent.Realizes state.before state.widths (state.layout.moves ++ moves) attempt.program ∧
    attempt.resume.get = state.batchVerdict existing moves imports order retain :=
  (inspectBatch_spec ok).1

/-- The inspected program uses this exact plan's owners, declarations and display names. -/
theorem GraphState.inspectBatch_parts {state : GraphState} {existing moves imports order retain attempt}
    (ok : state.inspectBatch existing moves imports order retain = .ok attempt) :
    attempt.program = ⟨state.entry, attempt.parts.toList.flatMap (·.modules)⟩ ∧
    state.FromBatchPlan existing moves imports order retain attempt.parts :=
  (inspectBatch_spec ok).2

/-- A plain layout is tried first. For ordinary batches, retry with earlier
requests retained only when that changes module order. Inferred lists already
specify every predecessor and cannot be repaired by a retry. -/
private def GraphState.batch (state : GraphState) (existing : List String) (moves : List MoveOperation)
    (imports : List (String × List String)) (order : BatchOrder) : Except Refusal GraphState := do
  let plan ← state.prepareBatch state.parts existing moves imports order
  let plain ← plan false
  preferRequests (·.layout.strength) Refusal.bothFailed (state.checkBatch moves order plain) fun _ =>
    if order = .preserve then none else
    match plan true with
    | .error refusal => some (.error refusal)
    | .ok kept =>
      if (state.together kept.1).evalOrder == (state.together plain.1).evalOrder then none
      else some (state.checkBatch moves order kept)

/-- Identify the selected plan, including a retry that retained requests. -/
private theorem GraphState.batch_attempt {state next : GraphState} {existing moves imports order}
    (accepted : state.batch existing moves imports order = .ok next) :
    ∃ retain plan, state.planBatch state.parts existing moves imports order retain = .ok plan ∧
      state.checkBatch moves order plan = .ok next := by
  cases h : state.prepareBatch state.parts existing moves imports order with
  | error => simp [GraphState.batch, h, bind, Except.bind] at accepted
  | ok plan =>
    simp only [GraphState.batch, GraphState.planBatch, h, bind, Except.bind] at accepted ⊢
    split at accepted <;> try contradiction
    rcases preferRequests_checked accepted with plain | retry
    · exact ⟨false, _, by assumption, plain⟩
    · split at retry <;> try contradiction
      split at retry
      · cases retry
      · split at retry <;> try contradiction
        exact ⟨true, _, by assumption, Option.some.inj retry⟩

private theorem GraphState.checkBatch_checked {state next : GraphState} {moves order parts selected}
    (ok : state.checkBatch moves order (parts, selected) = .ok next) :
    ∃ layout, state.check parts moves = .ok layout ∧ next = { state with parts, layout } ∧
      (order = .preserve → next.startupUnits = state.startupUnits) := by
  cases h : state.checkBatchOrder order parts with
  | error => simp [GraphState.checkBatch, h, bind, Except.bind] at ok
  | ok _ =>
    simp only [GraphState.checkBatch, h, bind, Except.bind, pure, Except.pure] at ok
    repeat' first | contradiction | split at ok
    cases ok
    refine ⟨_, of_mapError_ok (by assumption), rfl, ?_⟩
    intro preserved
    subst order
    simp only [GraphState.checkBatchOrder, pure, Except.pure] at h
    repeat' first | contradiction | split at h
    assumption

private theorem GraphState.batch_checked {state next : GraphState} {existing moves imports order}
    (accepted : state.batch existing moves imports order = .ok next) :
    ∃ parts layout, state.check parts moves = .ok layout ∧ next = { state with parts, layout } ∧
      (order = .preserve → next.startupUnits = state.startupUnits) := by
  obtain ⟨_, ⟨parts, selected⟩, _, ok⟩ := batch_attempt accepted
  exact ⟨parts, checkBatch_checked ok⟩

/-- An exact import order holds for the target the move created. -/
private def checkExactOrder (request : MoveOperation) (planned : Program) : Except String Unit :=
  match request.importOrder, planned.find request.target with
  | .exact _, some target => request.checkImportOrder target
  | _, _ => pure ()

/-- A refused layout with an import cycle names the cycle first: the cycle makes
an original module export a moved unit's capture or run a module before its
dependency, which the layout checks report only as effects. -/
private def cycleNamed (planned : Program) (refused : Refused) : Refused :=
  let order := planned.evalOrder
  let edge := planned.modules.findSome? fun m =>
    (m.imports.find? fun req => order.idxOf m.name ≤ order.idxOf req.source).map (m.name, ·.source)
  match edge with
  | some (importer, dep) =>
    { refused with reason := s!"move would create an import cycle between {importer} and {dep}; {refused.reason}" }
  | none => refused

/-- Plan, settle and check one move, retrying with the earlier requests kept. -/
private def GraphState.applyMove (state : GraphState) (request : MoveOperation) (existing : List String) :
    Except Refusal GraphState :=
  -- A layout refusal says more than an import-order mismatch, so the exact
  -- order is checked last.
  let plan (retain : Bool) := state.plan state.parts existing request retain (checkExact := false)
  let attempt (result : Except String (Array GraphPart × List GraphUnitId)) : Except Refusal GraphState := do
    let (next, _) ← result.mapError Refusal.ofReason
    let next ← (state.settle next).mapError (·.toRefusal .importList)
    let planned := state.together next
    let layout ← (state.check next [request]).mapError fun refused =>
      (cycleNamed planned refused).toRefusal .other
    return { state with parts := next, layout }
  let plain := plan false
  preferRequests (·.layout.strength) Refusal.bothFailed (attempt plain) fun _ =>
    -- Compare the original request orders, even if settling changed the first layout.
    let kept := plan true
    let order (result : Except String (Array GraphPart × List GraphUnitId)) :=
      result.toOption.map fun planned => (state.together planned.1).evalOrder
    if order plain == order kept then none else some (attempt kept)

/-- Check one operation against `state`. `existing` lists the requested
targets that already exist next to the input. A graph that uses `import()` or
`import.meta` may request them at run time, so it refuses those targets and
the targets of its literal requests. -/
def GraphState.apply (state : GraphState) (operation : Operation) (existing : List String) :
    Except Refusal GraphState := do
  match operation with
  | .rename op => (state.rename (RenameFacts.ofNodes ·.nodes) op).mapError (Refusal.ofReason ·.reason)
  | .batch moves imports order => state.batch existing moves imports order
  | .move request => do
    let next ← state.applyMove request existing
    (checkExactOrder request (state.together next.parts)).mapError Refusal.ofReason
    return next

/-- Arguments to the ordinary selector after the plain plan settles. No
attempt is offered on a planning failure before that point. -/
def GraphState.BatchOffers (s : GraphState) (existing : List String) (moves : List MoveOperation)
    (rows : List (String × List String)) (order : BatchOrder) (first : Except Refusal GraphState)
    (retry : Unit → Option (Except Refusal GraphState)) (combine : Refusal → Refusal → Refusal) : Prop :=
  combine = Refusal.bothFailed ∧
  match s.planBatch s.parts existing moves rows order false with
  | .error why => first = .error why ∧ retry = fun _ => none
  | .ok plain =>
    first = s.checkBatch moves order plain ∧ retry = fun _ =>
      if order = .preserve then none else
      match s.planBatch s.parts existing moves rows order true with
      | .error why => some (.error why)
      | .ok kept =>
        if (s.together kept.1).evalOrder == (s.together plain.1).evalOrder then none
        else some (s.checkBatch moves order kept)

theorem GraphState.batchOffers (s : GraphState) (existing moves rows order) :
    ∃ first retry combine, s.BatchOffers existing moves rows order first retry combine := by
  unfold BatchOffers
  cases s.planBatch s.parts existing moves rows order false <;> exact ⟨_, _, _, rfl, rfl, rfl⟩

theorem GraphState.BatchOffers.apply_eq {s : GraphState} {existing moves rows order first retry combine}
    (h : s.BatchOffers existing moves rows order first retry combine) :
    s.apply (.batch moves rows order) existing = preferRequests (·.layout.strength) combine first retry := by
  obtain ⟨rfl, offers⟩ := h
  cases hp : s.prepareBatch s.parts existing moves rows order with
  | error =>
    simp only [GraphState.apply, GraphState.batch, GraphState.planBatch, hp, bind, Except.bind] at offers ⊢
    obtain ⟨rfl, rfl⟩ := offers
    exact (preferRequests_error_none _ _ _).symm
  | ok plan =>
    cases hf : plan false <;>
      simp only [GraphState.apply, GraphState.batch, GraphState.planBatch, hp, hf, bind, Except.bind] at offers ⊢
    all_goals obtain ⟨rfl, rfl⟩ := offers
    · exact (preferRequests_error_none _ _ _).symm
    · rfl

theorem GraphState.BatchOffers.plain {s : GraphState} {existing moves rows order first retry combine}
    (h : s.BatchOffers existing moves rows order first retry combine)
    {attempt} (seen : s.inspectBatch existing moves rows order false = .ok attempt)
    {rank} (resumed : attempt.resume.get = .ok rank) :
    ∃ next, first = .ok next ∧ next.parts = attempt.parts ∧ next.layout.strength = rank := by
  obtain ⟨_, ids, plan⟩ := inspectBatch_parts seen
  have verdict := (inspectBatch_checked seen).2.2.symm.trans resumed
  have offers := h.2
  rw [plan] at offers
  simp only [GraphState.batchVerdict, plan, bind, Except.bind] at verdict
  cases checked : s.checkBatch moves order (attempt.parts, ids) with
  | error => simp [checked, Except.map] at verdict
  | ok next =>
    obtain ⟨_, _, same, _⟩ := checkBatch_checked checked
    exact ⟨next, offers.1.trans checked, by rw [same], by simpa [checked, Except.map] using verdict⟩

/-- The output realizes the requested ownership and keeps the preceding
layout's unit order, even after an earlier operation exchanged initializers.
Inferring import lists cannot split an owner or drop a selected unit. -/
theorem GraphState.applyBatch_preservesOrder {state next : GraphState} {moves imports existing}
    (accepted : state.apply (.batch moves imports .preserve) existing = .ok next) :
    next.startupUnits = state.startupUnits ∧
      PlacementIntent.Realizes state.before state.widths (state.layout.moves ++ moves) next.checked.program := by
  simp only [GraphState.apply] at accepted
  obtain ⟨_, _, checked, rfl, same⟩ := batch_checked accepted
  obtain ⟨installed, recorded⟩ := check_installed checked
  refine ⟨same rfl, ?_⟩
  rw [← recorded]
  exact installed.2

/-- A retained batch changes the checked layout while keeping the host
promises and original program under which the graph was initialized. -/
theorem GraphState.apply_batch_frame {state next : GraphState} {moves imports order existing}
    (accepted : state.apply (.batch moves imports order) existing = .ok next) :
    next.promises = state.promises ∧ next.installed = state.installed := by
  simp only [GraphState.apply] at accepted
  obtain ⟨parts, layout, checked, rfl, _⟩ := GraphState.batch_checked accepted
  exact ⟨rfl, rfl⟩

/-- The accepted batch installs its settled parts with the input entry and
templates. This identifies the layout even when only the parts are available. -/
theorem GraphState.apply_batch_installation {state next : GraphState} {moves imports order existing}
    (accepted : state.apply (.batch moves imports order) existing = .ok next) :
    LinkedInput.installTemplates ⟨state.entry, next.parts.toList.flatMap (·.modules)⟩ state.templates =
      .ok next.layout.installed := by
  simp only [GraphState.apply] at accepted
  obtain ⟨_, _, checked, rfl, _⟩ := batch_checked accepted
  exact (check_installed checked).1.1

private theorem GraphState.apply_move {state next : GraphState} {request existing}
    (accepted : state.apply (.move request) existing = .ok next) :
    state.applyMove request existing = .ok next := by
  simp only [GraphState.apply, bind, Except.bind, pure, Except.pure] at accepted
  split at accepted <;> try contradiction
  split at accepted <;> try contradiction
  cases accepted
  assumption

private def sourceRows (parts : Array GraphPart) :=
  parts.toList.map fun p => (p.file.name, p.original, p.standIn)

private theorem sourceRows_set {parts : Array GraphPart} {old part : GraphPart} {i : Nat}
    (atIndex : parts[i]? = some old)
    (same : (part.file.name, part.original, part.standIn) = (old.file.name, old.original, old.standIn)) :
    sourceRows (parts.set! i part) = sourceRows parts := by
  apply List.ext_getElem?
  intro j
  by_cases h : i = j
  · subst j
    obtain ⟨bound, rfl⟩ := Array.getElem?_eq_some_iff.mp atIndex
    simp [sourceRows, Array.set!, bound, same]
  · simp [sourceRows, Array.set!, h]

private theorem GraphState.validateMove_part {state : GraphState} {parts existing taken request row}
    (valid : state.validateMove parts existing taken request = .ok row) :
    parts[row.index]? = some row.part := by
  simp only [GraphState.validateMove, bind, Except.bind, pure, Except.pure] at valid
  repeat' first | contradiction | split at valid
  cases valid
  simp only [Option.bind_eq_some_iff, Option.map_eq_some_iff, Prod.mk.injEq] at *
  grind

private theorem GraphState.plan_sources {state : GraphState} {parts existing request retain exact planned}
    (done : state.plan parts existing request retain exact = .ok planned) :
    sourceRows planned.1 = sourceRows parts := by
  simp only [GraphState.plan, bind, Except.bind, pure, Except.pure] at done
  repeat' first | contradiction | split at done
  cases done
  rename_i moved
  have result := of_mapError_ok moved
  simp only [GraphPart.move, bind, Except.bind, pure, Except.pure] at result
  split at result <;> try contradiction
  cases result
  exact sourceRows_set (validateMove_part (by assumption)) rfl

private theorem mapM_sources {f : GraphPart → Except Refused GraphPart} {parts output : Array GraphPart}
    (done : parts.mapM f = .ok output)
    (same : ∀ p q, f p = .ok q →
      (q.file.name, q.original, q.standIn) = (p.file.name, p.original, p.standIn)) :
    sourceRows output = sourceRows parts := by
  have result : parts.toList.mapM f = .ok output.toList := by rw [← Array.toList_mapM, done]; rfl
  unfold sourceRows
  generalize parts.toList = xs, output.toList = ys at *
  induction xs generalizing ys with
  | nil => cases result; rfl
  | cons x xs ih =>
    cases h : f x with
    | error => simp [List.mapM_cons, h, bind, Except.bind] at result
    | ok y =>
      cases rest : xs.mapM f <;> simp only [List.mapM_cons, h, rest, bind, Except.bind, pure, Except.pure] at result
      · contradiction
      · cases result
        simp only [List.map_cons, same x y h, ih _ rest]

private theorem GraphState.settle_sources {state : GraphState} {parts output}
    (settled : state.settle parts = .ok output) : sourceRows output = sourceRows parts := by
  unfold GraphState.settle at settled
  refine mapM_sources settled ?_
  intro p q h
  simp only [bind, Except.bind, pure, Except.pure] at h
  repeat' first | contradiction | split at h
  all_goals cases h; rfl

/-- Moving units may add modules and change imports. Both the first plan
and the retained-request retry keep each source name, original module and
stand-in marker in its source slot. -/
theorem GraphState.apply_move_sources {state next : GraphState} {request existing}
    (accepted : state.apply (.move request) existing = .ok next) :
    next.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) =
      state.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) := by
  replace accepted := GraphState.apply_move accepted
  simp only [GraphState.applyMove, bind, Except.bind, pure, Except.pure] at accepted
  rcases preferRequests_checked accepted with accepted | accepted
  all_goals repeat' first | contradiction | split at accepted
  all_goals cases accepted
  all_goals
    rename_i planned _ _ settled _ _ _
    exact (settle_sources (of_mapError_ok settled)).trans (plan_sources (of_mapError_ok planned))

private theorem declare_sources {parts result imports} (done : declare parts imports = .ok result) :
    sourceRows result = sourceRows parts := by
  unfold declare at done
  induction imports generalizing parts with
  | nil => cases done; rfl
  | cons item rest ih =>
    obtain ⟨moduleName, order⟩ := item
    simp only [List.foldlM_cons, bind, Except.bind, pure, Except.pure] at done
    split at done <;> try contradiction
    rename_i result
    split at result <;> try contradiction
    cases result
    rw [ih done]
    rename_i index _
    by_cases bound : index < parts.size
    · have atIndex : parts[index]? = some parts[index] := by simp [bound]
      have same := sourceRows_set (part := { parts[index] with
        declared := parts[index].declared.insert moduleName order }) atIndex rfl
      simpa [Array.modify, Array.modifyM, Array.set!, Array.setIfInBounds, bound] using same
    · simp [Array.modify, Array.modifyM, bound]

private theorem declaredLoop_sources {α : Type} {xs : List α} {parts result : Array GraphPart}
    {step : α → Array GraphPart → Option (ForInStep (Array GraphPart))}
    (done : forIn xs parts step = some result)
    (one : ∀ x ps r, step x ps = some r → ∃ qs, r = .yield qs ∧ sourceRows qs = sourceRows ps) :
    sourceRows result = sourceRows parts := by
  induction xs generalizing parts with
  | nil => cases done; rfl
  | cons x xs ih =>
    simp only [List.forIn_cons, bind, Option.bind_eq_some_iff] at done
    obtain ⟨r, h, rest⟩ := done
    obtain ⟨qs, rfl, kept⟩ := one x parts r h
    exact (ih (parts := qs) rest).trans kept

private theorem GraphState.planDeclared_sources {state : GraphState} {parts existing moves order planned}
    (done : state.planDeclared? parts existing moves order = some planned) :
    sourceRows planned.1 = sourceRows parts := by
  simp only [GraphState.planDeclared?, bind, Option.bind_eq_some_iff, pure, Option.some.injEq] at done
  obtain ⟨_, _, _, loop, rfl⟩ := done
  refine declaredLoop_sources loop ?_
  rintro ⟨index, current, requests⟩ ps r h
  simp only [Option.bind_eq_some_iff, Option.some.injEq] at h
  obtain ⟨p, found, q, moved, rfl⟩ := h
  refine ⟨_, rfl, sourceRows_set found ?_⟩
  simp only [Except.toOption] at moved
  split at moved <;> try contradiction
  cases moved
  rename_i result
  simp only [GraphPart.moveAll, bind, Except.bind, pure, Except.pure] at result
  repeat' first | contradiction | split at result
  cases result
  rfl

private theorem plannedLoop_sources {α β ε : Type} {xs : List α} {initial final : Array GraphPart × β}
    {step : α → Array GraphPart × β → Except ε (ForInStep (Array GraphPart × β))}
    (done : forIn xs initial step = .ok final)
    (one : ∀ x s r, step x s = .ok r → ∃ t, r = .yield t ∧ sourceRows t.1 = sourceRows s.1) :
    sourceRows final.1 = sourceRows initial.1 := by
  induction xs generalizing initial with
  | nil => cases done; rfl
  | cons x xs ih =>
    cases h : step x initial with
    | error => simp [List.forIn_cons, h, bind, Except.bind] at done
    | ok r =>
      obtain ⟨t, rfl, kept⟩ := one x initial r h
      simp only [List.forIn_cons, h, bind, Except.bind] at done
      exact (ih done).trans kept

private theorem GraphState.planAll_sources {state : GraphState} {parts existing moves retain order planned}
    (done : state.planAll parts existing moves retain (state.planDeclared? parts existing moves order) = .ok planned) :
    sourceRows planned.1 = sourceRows parts := by
  simp only [GraphState.planAll, bind, Except.bind, pure, Except.pure] at done
  repeat' first | contradiction | split at done
  · cases done; exact planDeclared_sources (by assumption)
  · cases done
    rename_i loop
    refine plannedLoop_sources loop ?_
    rintro ⟨request, k⟩ s r h
    split at h <;> try contradiction
    cases h
    rename_i planned
    exact ⟨_, rfl, plan_sources (of_mapError_ok planned)⟩

private theorem GraphState.batch_sources {state next : GraphState} {existing moves imports order}
    (done : state.batch existing moves imports order = .ok next) :
    sourceRows next.parts = sourceRows state.parts := by
  obtain ⟨_, ⟨parts, selected⟩, plan, ok⟩ := batch_attempt done
  have same : sourceRows parts = sourceRows state.parts := by
    simp only [GraphState.planBatch, GraphState.prepareBatch, bind, Except.bind, pure, Except.pure] at plan
    split at plan <;> try contradiction
    rename_i prepared
    split at prepared <;> try contradiction
    split at prepared <;> try contradiction
    rename_i declared
    have start := declare_sources (of_mapError_ok declared)
    cases prepared
    dsimp only at plan
    generalize hit : Except.mapError _ (state.planAll _ _ _ _ _) = attempt at plan
    cases attempt with
    | error => contradiction
    | ok result =>
      dsimp only at plan
      have moved := (planAll_sources (of_mapError_ok hit)).trans start
      repeat' first | contradiction | split at plan
      all_goals cases plan
      all_goals
        exact (settle_sources (of_mapError_ok (by assumption))).trans
          ((declare_sources (of_mapError_ok (by assumption))).trans moved)
  obtain ⟨_, _, rfl, _⟩ := checkBatch_checked ok
  exact same

private theorem modules_set {parts : Array GraphPart} {part : GraphPart} {i : Nat} {p : GraphPart × Nat → Bool}
    (found : parts.toList.zipIdx.find? p = some (part, i)) (renames : Renames) :
    (parts.set! i { part with renames }).toList.flatMap (·.modules) = parts.toList.flatMap (·.modules) := by
  have atIndex : parts[i]? = some part := by
    simpa using List.mem_zipIdx_iff_getElem?.mp (List.mem_of_find?_eq_some found)
  simp only [List.flatMap_def]
  congr 1
  apply List.ext_getElem?
  intro j
  by_cases h : i = j
  · subst j
    obtain ⟨bound, rfl⟩ := Array.getElem?_eq_some_iff.mp atIndex
    simp [Array.set!, bound]
  · simp [Array.set!, h]

theorem GraphState.rename_checked {state next : GraphState} {facts : GraphModule → RenameFacts}
    {op : RenameOperation} (accepted : state.rename facts op = .ok next) :
    next.checked.program = state.checked.program := by
  simp only [GraphState.rename, bind, Except.bind] at accepted
  repeat' first | contradiction | split at accepted
  cases accepted
  simp only [checked, together]
  rw [modules_set (by assumption)]

/-- The moves an operation makes. -/
def Operation.moveOps : Operation → List MoveOperation
  | .move m => [m]
  | .batch moves _ _ => moves
  | .rename _ => []

private def GraphState.Advances (state next : GraphState) (moves : List MoveOperation) : Prop :=
  (state.Installed → next.Installed) ∧ next.layout.moves = state.layout.moves ++ moves ∧
    next.widths = state.widths

private theorem GraphState.check_advances {state : GraphState} {parts moves layout}
    (accepted : state.check parts moves = .ok layout) :
    state.Advances { state with parts, layout } moves :=
  ⟨fun _ => (check_installed accepted).1, (check_installed accepted).2, rfl⟩

/-- Each operation keeps the original graph. Layout changes install the
checked parts afresh, while a display change keeps the same modules. -/
private theorem GraphState.apply_installed {state next : GraphState} {op : Operation} {existing : List String}
    (accepted : state.apply op existing = .ok next) :
    next.installed = state.installed ∧ next.before = state.before ∧ state.Advances next op.moveOps := by
  cases op with
  | rename _ =>
    unfold GraphState.apply at accepted
    have result := of_mapError_ok accepted
    simp only [GraphState.rename, bind, Except.bind] at result
    repeat' first | contradiction | split at result
    cases result
    refine ⟨rfl, rfl, ?_, (List.append_nil _).symm, rfl⟩
    simp only [Installed, checked, together]
    rw [modules_set (by assumption)]
    exact id
  | batch moves imports order =>
    obtain ⟨parts, layout, checked, rfl, _⟩ := batch_checked (moves := moves) (imports := imports) (order := order)
      (existing := existing) (state := state) accepted
    exact ⟨rfl, rfl, check_advances checked⟩
  | move =>
    replace accepted := GraphState.apply_move accepted
    simp only [GraphState.applyMove, bind, Except.bind, pure, Except.pure] at accepted
    rcases preferRequests_checked accepted with accepted | accepted
    all_goals repeat' first | contradiction | split at accepted
    all_goals cases accepted
    all_goals exact ⟨rfl, rfl, check_advances (of_mapError_ok (by assumption))⟩

private theorem GraphState.apply_promises {state next : GraphState} {op : Operation} {existing : List String}
    (accepted : state.apply op existing = .ok next) : next.promises = state.promises := by
  cases op with
  | rename _ =>
    unfold GraphState.apply at accepted
    have result := of_mapError_ok accepted
    simp only [GraphState.rename, bind, Except.bind] at result
    repeat' first | contradiction | split at result
    cases result
    rfl
  | batch moves imports order =>
    obtain ⟨parts, layout, checked, rfl, _⟩ := batch_checked (moves := moves) (imports := imports) (order := order)
      (existing := existing) (state := state) accepted
    rfl
  | move =>
    replace accepted := GraphState.apply_move accepted
    simp only [GraphState.applyMove, bind, Except.bind, pure, Except.pure] at accepted
    rcases preferRequests_checked accepted with accepted | accepted
    all_goals repeat' first | contradiction | split at accepted
    all_goals cases accepted
    all_goals rfl

theorem GraphState.orderedLinks (state : GraphState)
    (ordered : (state.layout.proof matches .ordered _) = true) :
    HoistedFunctionLink.OrderedLinks state.installed state.layout.installed := by
  cases h : state.layout.proof with
  | ordered saved => exact saved.links
  | behavioral => simp [h] at ordered

/-- The ordered tag on a successful graph operation certifies the original
installed graph and the actual resulting layout, including template setup.
An exact initializer exchange can also prove equal runs but lacks this tag. -/
theorem GraphState.apply_orderedLinks {state next : GraphState} {op : Operation} {existing : List String}
    (accepted : state.apply op existing = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true) :
    HoistedFunctionLink.OrderedLinks state.installed next.layout.installed := by
  rw [← (GraphState.apply_installed accepted).1]
  exact next.orderedLinks ordered

private theorem sameUnits_of_common {source left right : List LinkedUnit}
    (a : SameUnits source left) (b : SameUnits source right) : SameUnits left right := by
  induction a generalizing right with
  | nil => cases b; exact .nil
  | cons h _ ih =>
    cases b with
    | cons k rest =>
      refine .cons ⟨h.1.symm.trans k.1, h.2.1.symm.trans k.2.1, ?_⟩ (ih rest)
      rw [← h.2.1]
      exact ⟨h.2.2.this.symm.trans k.2.2.this, h.2.2.home.symm.trans k.2.2.home,
        fun x hx => (h.2.2.vars x hx).symm.trans (k.2.2.vars x hx)⟩

open HoistedFunctionLink in
/-- Both checks use the original installation. Determinism of its link
lets us compare the two installed candidates directly. -/
private theorem orderedLinks_of_common {source left right : Program}
    (a : OrderedLinks source left) (b : OrderedLinks source right) : OrderedLinks left right := by
  obtain ⟨p, pReady, root, pEmpty, pSame, pExports⟩ := a
  obtain ⟨q, qReady, _, qEmpty, qSame, qExports⟩ := b
  have eq := p.before.equation.symm.trans q.before.equation
  simp only [Res.ok.injEq] at eq
  rw [← eq.1] at qEmpty qSame
  refine .checked ⟨p.after, q.after⟩ (pReady.symm.trans (eq.2.trans qReady))
    (pReady ▸ root) (pEmpty.symm.trans qEmpty) (sameUnits_of_common pSame qSame) ?_
  intro w
  obtain ⟨original, l, hl, leftExports, sameLeft⟩ := pExports w
  obtain ⟨_, r, hr, rightExports, sameRight⟩ := qExports w
  rw [hl] at hr
  cases hr
  exact ⟨l, r, leftExports, rightExports, sameLeft.symm.trans sameRight⟩

/-- A successful batch checks the installation of its actual output.
When the previous layout and this one both retained executable order,
a client can continue directly from the previous layout's linked schedule.
Earlier refusals leave that layout intact (`applyKeepGoing_append`). -/
theorem GraphState.applyBatch_orderedLayouts {state next : GraphState} {existing moves imports order}
    (accepted : state.apply (.batch moves imports order) existing = .ok next)
    (prior : (state.layout.proof matches .ordered _) = true)
    (ordered : (next.layout.proof matches .ordered _) = true) :
    LinkedInput.installTemplates next.checked.program state.templates = .ok next.layout.installed ∧
      HoistedFunctionLink.OrderedLinks state.layout.installed next.layout.installed := by
  refine ⟨?_, orderedLinks_of_common (state.orderedLinks prior) (apply_orderedLinks accepted ordered)⟩
  obtain ⟨parts, layout, checked, rfl, _⟩ := batch_checked (moves := moves) (imports := imports) (order := order)
    (existing := existing) (state := state) accepted
  exact (check_installed checked).1.1

/-- What the check of an accepted move or batch established against the
original, and its moves. -/
abbrev Level :=
  Strength × List MoveOperation

/-- `step`, also recording each accepted operation's `Level` (`none` for a
rename, which changes no layout). -/
def leveled {σ : Type} (strength : σ → Strength) (step : σ → Operation → Except Refusal σ) :
    σ × Array (Option Level) → Operation → Except Refusal (σ × Array (Option Level)) :=
  fun (state, levels) operation => do
    let next ← step state operation
    return (next, levels.push (if operation matches .rename .. then none else some (strength next, operation.moveOps)))

/-- Numbers (from 1) of the operations among `count` that were not refused. -/
def acceptedNumbers (count : Nat) (refused : List LogRefusal) : List Nat :=
  (List.range count).filterMap fun i => if refused.any (·.operation == i + 1) then none else some (i + 1)

/-- Apply `step` to each operation in order. A refusal names its operation
(from 1) and refuses the whole log. -/
def applyAll {σ α : Type} (step : σ → α → Except Refusal σ) (init : σ) (operations : List α) :
    Except LogRefusal σ :=
  operations.zipIdx.foldlM (init := init) fun state (operation, i) =>
    (step state operation).mapError fun refusal => { operation := i + 1, refusal }

theorem applyAll_nil {σ α : Type} (step : σ → α → Except Refusal σ) (initial : σ) :
    applyAll step initial [] = .ok initial := by
  simp [applyAll, pure, Except.pure]

theorem applyAll_snoc {σ α : Type} {step : σ → α → Except Refusal σ}
    {initial state next : σ} {ops : List α} {op : α}
    (prior : applyAll step initial ops = .ok state) (accepted : step state op = .ok next) :
    applyAll step initial (ops ++ [op]) = .ok next := by
  unfold applyAll at prior ⊢
  rw [List.zipIdx_append, List.foldlM_append, prior]
  simp [List.zipIdx_cons, accepted, Except.mapError, bind, Except.bind, pure, Except.pure]

/-- A single accepted rename after a checked prefix changes only display metadata.
Its promises and both installed programs remain those of the prefix state. -/
theorem GraphState.applyAll_rename_frame {state next : GraphState} {op : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) state [.rename op] = .ok next) :
    next.promises = state.promises ∧ next.installed = state.installed ∧
      next.layout.installed = state.layout.installed := by
  have applied : state.apply (.rename op) existing = .ok next := by
    exact of_mapError_ok (by simpa [applyAll] using accepted)
  unfold GraphState.apply at applied
  have renamed := of_mapError_ok applied
  dsimp only [GraphState.rename, bind, Except.bind] at renamed
  repeat' first | contradiction | split at renamed
  cases renamed
  exact ⟨rfl, rfl, rfl⟩

private theorem GraphState.applyAll_installed {state next : GraphState} {ops : List Operation}
    {existing : List String} (accepted : applyAll (·.apply · existing) state ops = .ok next) :
    next.installed = state.installed ∧ next.before = state.before ∧
      state.Advances next (ops.flatMap Operation.moveOps) := by
  unfold applyAll at accepted
  generalize 0 = offset at accepted
  induction ops generalizing state offset with
  | nil =>
    cases accepted
    exact ⟨rfl, rfl, id, (List.append_nil _).symm, rfl⟩
  | cons op rest ih =>
    rw [List.zipIdx_cons] at accepted
    cases h : state.apply op existing with
    | error => simp [List.foldlM_cons, h, Except.mapError, bind, Except.bind] at accepted
    | ok intermediate =>
      simp only [List.foldlM_cons, h, Except.mapError, bind, Except.bind] at accepted
      obtain ⟨base, original, install⟩ := GraphState.apply_installed h
      obtain ⟨base', original', install'⟩ := ih (offset + 1) accepted
      refine ⟨base'.trans base, original'.trans original, install'.1 ∘ install.1, ?_,
        install'.2.2.trans install.2.2⟩
      rw [install'.2.1, install.2.1, List.flatMap_cons, List.append_assoc]

private theorem GraphState.applyAll_promises {state next : GraphState} {ops : List Operation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) state ops = .ok next) :
    next.promises = state.promises := by
  unfold applyAll at accepted
  generalize 0 = offset at accepted
  induction ops generalizing state offset with
  | nil => cases accepted; rfl
  | cons op rest ih =>
    rw [List.zipIdx_cons] at accepted
    cases h : state.apply op existing with
    | error => simp [List.foldlM_cons, h, Except.mapError, bind, Except.bind] at accepted
    | ok intermediate =>
      simp only [List.foldlM_cons, h, Except.mapError, bind, Except.bind] at accepted
      exact (ih (offset + 1) accepted).trans (GraphState.apply_promises h)

/-- Each check compares with the original installation. Only the last
layout needs ordered evidence, even if an earlier step used an exchange. -/
theorem GraphState.applyAll_orderedLinks {state next : GraphState} {ops : List Operation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) state ops = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true) :
    HoistedFunctionLink.OrderedLinks state.installed next.layout.installed := by
  rw [← (GraphState.applyAll_installed accepted).1]
  exact next.orderedLinks ordered

/-- The ordered installation publishes the same address for each resolved entry binding. -/
theorem GraphState.applyAll_exportCell {state next : GraphState} {ops : List Operation}
    {existing : List String} (accepted : applyAll (·.apply · existing) state ops = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    {linked : CheckedLink state.installed World.probe []} {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve state.installed.entry linked.linked = .ok cells)
    {name : Name} {addr : Addr} (exported : (name, addr) ∈ cells) (w : World) :
    ∃ published, exports w next.layout.installed = some published ∧ (name, addr) ∈ published := by
  obtain ⟨before, published, original, output, same⟩ := (applyAll_orderedLinks accepted ordered).sameExports w
  rw [exports, link_from_probe linked w [], readExports, resolved] at original
  cases original
  exact ⟨published, output, same.mem_iff.mp exported⟩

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

/-- Select exactly the one-based positions reported by the request-file CLI.
Identical requests may be refused and accepted at different positions. -/
@[expose] def acceptedOperations (ops : List α) (refused : List LogRefusal) : List α :=
  (acceptedNumbers ops.length refused).filterMap fun n => ops[n - 1]?

/-- Appending a refusal preserves the entire accumulated state, including
the installed layout, its live cells and the levels recorded so far. -/
theorem applyKeepGoing_append (step : σ → α → Except Refusal σ) (init : σ) (ops : List α) (op : α) :
    applyKeepGoing step init (ops ++ [op]) =
      let (state, refused) := applyKeepGoing step init ops
      match step state op with
      | .ok next => (next, refused)
      | .error why => (state, refused ++ [⟨ops.length + 1, why⟩]) := by
  unfold applyKeepGoing
  rw [List.zipIdx_append, List.foldl_append]
  generalize List.foldl _ _ ops.zipIdx = acc
  obtain ⟨state, refused⟩ := acc
  cases h : step state op <;> simp [List.zipIdx_cons, h]

private theorem filterMap_eq_on {xs : List α} {f g : α → Option β}
    (same : ∀ x ∈ xs, f x = g x) : xs.filterMap f = xs.filterMap g := by
  induction xs with
  | nil => rfl
  | cons x xs ih =>
    rw [List.filterMap_cons, List.filterMap_cons, same x (by simp), ih (fun y hy => same y (by simp [hy]))]

private theorem acceptedOperations_append (ops : List α) (op : α) (rs : List LogRefusal) :
    acceptedOperations (ops ++ [op]) rs = acceptedOperations ops rs ++
      (if rs.any (·.operation == ops.length + 1) then [] else [op]) := by
  simp only [acceptedOperations, acceptedNumbers, List.length_append, List.length_singleton,
    List.range_succ, List.filterMap_append]
  congr 1
  · apply filterMap_eq_on
    intro i hi
    obtain ⟨j, hj, h⟩ := List.mem_filterMap.mp hi
    have lt := List.mem_range.mp hj
    split at h <;> cases h
    exact List.getElem?_append_left lt
  · split <;> simp_all

private theorem acceptedOperations_refusal (ops : List α) (rs : List LogRefusal) (why : Refusal) :
    acceptedOperations ops (rs ++ [⟨ops.length + 1, why⟩]) = acceptedOperations ops rs := by
  unfold acceptedOperations acceptedNumbers
  congr 1
  apply filterMap_eq_on
  intro i hi
  have lt := List.mem_range.mp hi
  simp [List.any_append, Nat.ne_of_gt lt]

/-- Strict replay at the reported positions recovers the whole state.
This also applies when the CLI pairs its graph with the accumulated levels. -/
theorem applyKeepGoing_replay {step : σ → α → Except Refusal σ} {init final : σ}
    {ops : List α} {refused : List LogRefusal}
    (run : applyKeepGoing step init ops = (final, refused)) :
    applyAll step init (acceptedOperations ops refused) = .ok final := by
  suffices (∀ r ∈ refused, r.operation ≤ ops.length) ∧
      applyAll step init (acceptedOperations ops refused) = .ok final from this.2
  rw [← List.reverse_reverse ops] at run ⊢
  generalize ops.reverse = rev at run ⊢
  induction rev generalizing final refused with
  | nil =>
    cases run
    exact ⟨by simp, rfl⟩
  | cons op rev ih =>
    rw [List.reverse_cons] at run ⊢
    rw [applyKeepGoing_append] at run
    generalize prev : applyKeepGoing step init rev.reverse = result at run
    obtain ⟨state, rs⟩ := result
    obtain ⟨bounds, replay⟩ := ih prev
    cases h : step state op with
    | error why =>
      simp only [h, Prod.mk.injEq] at run
      obtain ⟨hf, hr⟩ := run
      subst final refused
      constructor
      · simp only [List.mem_append, List.mem_singleton, List.length_append, List.length_singleton]
        rintro r (hr | rfl)
        · exact Nat.le_succ_of_le (bounds r hr)
        · exact Nat.le_refl _
      · rw [acceptedOperations_append, acceptedOperations_refusal]
        simpa [List.any_append] using replay
    | ok next =>
      simp only [h, Prod.mk.injEq] at run
      obtain ⟨hf, hr⟩ := run
      subst final refused
      rw [List.length_append, List.length_singleton]
      refine ⟨fun r hr => Nat.le_succ_of_le (bounds r hr), ?_⟩
      have fresh : rs.any (·.operation == rev.reverse.length + 1) = false := by
        simp only [List.any_eq_false, beq_iff_eq]
        exact fun r hr => Nat.ne_of_lt (Nat.lt_succ_of_le (bounds r hr))
      simp only [acceptedOperations_append, fresh, Bool.false_eq_true, ↓reduceIte]
      unfold applyAll at replay ⊢
      rw [List.zipIdx_append, List.foldlM_append, replay]
      simp [List.zipIdx_cons, h, Except.mapError, bind, Except.bind, pure, Except.pure]

/-- A successful replay can start numbering its refusals at any offset.
Erasing levels leaves the execution unchanged, and there is one slot per
accepted request, even when a request records no move level. -/
private theorem GraphState.replayLevels {state next : GraphState} {ops : List Operation} {offset : Nat}
    {existing : List String} {initial levels : Array (Option Level)}
    (replay : (ops.zipIdx offset).foldlM (init := (state, initial)) (fun pair (op, i) =>
      (leveled (fun s : GraphState => s.layout.strength) (·.apply · existing) pair op).mapError fun refusal =>
        ({ operation := i + 1, refusal } : LogRefusal)) = .ok (next, levels)) :
    (∀ start, (ops.zipIdx start).foldlM (init := state) (fun graph (op, i) =>
      (graph.apply op existing).mapError fun refusal => ({ operation := i + 1, refusal } : LogRefusal)) = .ok next) ∧
      ∃ added, levels.toList = initial.toList ++ added ∧ added.length = ops.length := by
  induction ops generalizing state initial offset with
  | nil => cases replay; exact ⟨fun _ => rfl, [], by simp⟩
  | cons op rest ih =>
    cases h : state.apply op existing with
    | error => simp [List.zipIdx_cons, List.foldlM_cons, leveled, h, Except.mapError, bind, Except.bind] at replay
    | ok intermediate =>
      simp only [List.zipIdx_cons, List.foldlM_cons, leveled, h, Except.mapError, bind, Except.bind,
        pure, Except.pure] at replay ⊢
      obtain ⟨ran, added, recorded, len⟩ := ih replay
      rw [Array.toList_push, List.append_assoc] at recorded
      exact ⟨fun start => ran (start + 1), _, recorded, by simp [len]⟩

theorem GraphState.applyAll_accepted {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)}
    (run : applyAll (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      .ok (next, levels)) :
    applyAll (·.apply · existing) state ops = .ok next :=
  (replayLevels (ops := ops) (offset := 0) (existing := existing)
    (state := state) (initial := #[]) run).1 0

theorem GraphState.applyKeepGoing_accepted {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused)) :
    applyAll (·.apply · existing) state (acceptedOperations ops refused) = .ok next :=
  applyAll_accepted (applyKeepGoing_replay run)

/-- The accepted subset keeps the original startup program, including across
refusals and display-only operations. -/
theorem GraphState.applyKeepGoing_baseline {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused)) :
    next.installed = state.installed :=
  (applyAll_installed (applyKeepGoing_accepted run)).1

/-- Accepted keep-going operations preserve the original module graph and
promise profile required by exchange readback. -/
theorem GraphState.applyKeepGoing_context {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused)) :
    next.before = state.before ∧ next.promises = state.promises := by
  have accepted := applyKeepGoing_accepted run
  obtain ⟨_, before, _⟩ := applyAll_installed accepted
  exact ⟨before, applyAll_promises accepted⟩

/-- Every accepted selection still compares against the original graph. -/
theorem GraphState.applyAll_context {state next : GraphState} {ops : List Operation}
    {existing : List String} (accepted : applyAll (·.apply · existing) state ops = .ok next) :
    next.installed = state.installed ∧ next.before = state.before ∧ next.promises = state.promises :=
  ⟨(applyAll_installed accepted).1, (applyAll_installed accepted).2.1, applyAll_promises accepted⟩

/-- Accepted operations preserve the public cells of each original module. -/
theorem GraphState.applyAll_preservesPublicExports {state next : GraphState} {ops : List Operation}
    {existing : List String} (accepted : applyAll (·.apply · existing) state ops = .ok next) :
    PreservesPublicExports state.before.modules state.installed next.layout.installed := by
  obtain ⟨baseline, original, _⟩ := applyAll_context accepted
  rw [← baseline, ← original]
  exact next.preservesPublicExports

/-- Installation of the final raw graph follows from the accepted log,
including exchanges, empty logs and a final display-only operation. -/
theorem GraphState.applyAll_installation {ps entry input} {state next : GraphState}
    {ops : List Operation} {existing : List String}
    (initialized : GraphState.init ps entry input = .ok state)
    (accepted : applyAll (·.apply · existing) state ops = .ok next) :
    LinkedInput.installTemplates next.checked.program next.templates = .ok next.layout.installed :=
  ((applyAll_installed accepted).2.2.1 (init_installed initialized).1).1

/-- Strict execution enforces the complete replay on the final graph.
Each successful batch contributes its requests once, even on retry. -/
theorem GraphState.applyAll_placement {ps entry input} {state next : GraphState}
    {ops : List Operation} {existing : List String}
    (initialized : GraphState.init ps entry input = .ok state)
    (accepted : applyAll (·.apply · existing) state ops = .ok next) :
    PlacementIntent.Realizes state.before input.widths (ops.flatMap Operation.moveOps) next.checked.program := by
  obtain ⟨start, empty, widths, _⟩ := init_installed initialized
  obtain ⟨_, original, install, moves, sizes⟩ := applyAll_installed accepted
  have placed := (install start).2
  rwa [moves, empty, List.nil_append, sizes, widths, original] at placed

/-- Only accepted operations contribute ownership changes. No schedule
strength or hypothesis about the planner is needed. -/
theorem GraphState.applyKeepGoing_placement {ps entry input} {state next : GraphState}
    {ops : List Operation} {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused)) :
    PlacementIntent.Realizes state.before input.widths
      ((acceptedOperations ops refused).flatMap Operation.moveOps) next.checked.program :=
  applyAll_placement initialized (applyKeepGoing_accepted run)

private theorem GraphState.apply_sources {state next : GraphState} {op existing}
    (accepted : state.apply op existing = .ok next) : sourceRows next.parts = sourceRows state.parts := by
  cases op with
  | move => exact apply_move_sources accepted
  | batch => simp only [GraphState.apply] at accepted; exact batch_sources accepted
  | rename =>
    unfold GraphState.apply at accepted
    have result := of_mapError_ok accepted
    simp only [GraphState.rename, bind, Except.bind] at result
    repeat' first | contradiction | split at result
    cases result
    have index := List.mem_zipIdx_iff_getElem?.mp (List.mem_of_find?_eq_some (by assumption))
    simp at index
    exact sourceRows_set index rfl

/-- The retained log has exactly the initial source names, original modules
and stand-in markers. This includes declared batches, inferred phase imports
and retries, regardless of which requests were refused. -/
theorem GraphState.applyKeepGoing_sources {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused)) :
    next.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) =
      state.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) := by
  have done := applyKeepGoing_accepted run
  clear run
  unfold applyAll at done
  generalize (acceptedOperations ops refused).zipIdx = steps at done
  induction steps generalizing state with
  | nil => cases done; rfl
  | cons step rest ih =>
    obtain ⟨op, i⟩ := step
    cases h : state.apply op existing with
    | error => simp [List.foldlM_cons, h, Except.mapError, bind, Except.bind] at done
    | ok mid =>
      simp only [List.foldlM_cons, h, Except.mapError, bind, Except.bind] at done
      exact (ih done).trans (apply_sources h)

/-- Locate any batch in the final retained log. The level at that slot
comes from its own intermediate installation, even after later operations
change the layout. An ordered tag there relates it to the original graph. -/
theorem GraphState.applyKeepGoing_batchAt {ps entry input} {state next : GraphState}
    {ops pre post : List Operation} {existing moves imports order} {levels : Array (Option Level)}
    {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (kept : acceptedOperations ops refused = pre ++ .batch moves imports order :: post) :
    ∃ prior checked : GraphState, applyAll (·.apply · existing) state pre = .ok prior ∧
      prior.apply (.batch moves imports order) existing = .ok checked ∧
      applyAll (·.apply · existing) checked post = .ok next ∧
      levels.toList[pre.length]? = some (some (checked.layout.strength, moves)) ∧
      LinkedInput.installTemplates checked.checked.program checked.templates = .ok checked.layout.installed ∧
      ((checked.layout.proof matches .ordered _) = true →
        HoistedFunctionLink.OrderedLinks state.installed checked.layout.installed) := by
  have replay := applyKeepGoing_replay run
  rw [kept, applyAll, List.zipIdx_append, List.foldlM_append] at replay
  generalize earlier : applyAll (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) pre = first
  unfold applyAll at earlier
  rw [earlier] at replay
  cases first with
  | error => contradiction
  | ok pair =>
    obtain ⟨prior, priorLevels⟩ := pair
    obtain ⟨accepted, added, recorded, len⟩ := replayLevels earlier
    have size : priorLevels.toList.length = pre.length := by
      rw [recorded]
      simp [len]
    cases h : prior.apply (.batch moves imports order) existing with
    | error => simp [List.zipIdx_cons, List.foldlM_cons, leveled, h, Except.mapError, bind, Except.bind] at replay
    | ok checked =>
      simp only [List.zipIdx_cons, List.foldlM_cons, leveled, h, Except.mapError, bind, Except.bind,
        pure, Except.pure] at replay
      obtain ⟨continued, _, final, _⟩ := replayLevels replay
      obtain ⟨base, _, installed⟩ := applyAll_installed (state := state) (ops := pre) (existing := existing) (accepted 0)
      refine ⟨prior, checked, accepted 0, h, continued 0, ?_,
        ((apply_installed h).2.2.1 (installed.1 (init_installed initialized).1)).1, ?_⟩
      · rw [final, Array.toList_push, List.append_assoc, List.getElem?_append_right (Nat.le_of_eq size)]
        rw [size]
        simp [Operation.moveOps]
      · rw [← base]
        exact apply_orderedLinks h

/-- Replay the CLI's retained steps through the graph checker without
requiring any ordered tag on an intermediate layout. -/
theorem GraphState.applyKeepGoing_orderedLinks {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (ordered : (next.layout.proof matches .ordered _) = true) :
    HoistedFunctionLink.OrderedLinks state.installed next.layout.installed := by
  exact GraphState.applyAll_orderedLinks (GraphState.applyKeepGoing_accepted run) ordered

open HoistedFunctionLink in
/-- Installing the retained graph's actual output reconstructs the checked
layout. Its link has the original ready state and executable schedule,
including captured addresses. Every original module keeps its public cells.
Only the final check needs ordered evidence. No execution is assumed. -/
theorem GraphState.applyKeepGoing_checkedLayout {ps entry input} {state next : GraphState}
    {ops : List Operation} {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (ordered : (next.layout.proof matches .ordered _) = true) (w : World) (display : Display) :
    LinkedInput.installTemplates next.checked.program next.templates = .ok next.layout.installed ∧
    ∃ before : CheckedLink state.installed w display, ∃ after : CheckedLink next.layout.installed w display,
      before.ready = after.ready ∧ executableUnits before = executableUnits after ∧
      ∀ m ∈ state.before.modules, ∀ cells, EntryExports.resolve m.name before.linked = .ok cells →
        ∃ published, EntryExports.resolve m.name after.linked = .ok published ∧ cells.Perm published := by
  have accepted := applyKeepGoing_accepted run
  obtain ⟨pair, ready, _, _, same, _⟩ := applyAll_orderedLinks accepted ordered
  exact ⟨applyAll_installation initialized accepted, pair.before.forWorld w display, pair.after.forWorld w display,
    congrArg (linkState w display) ready, OrderedRegion.sameUnits_capture same,
    applyAll_preservesPublicExports accepted (pair.before.forWorld w display) (pair.after.forWorld w display)⟩

/-- Initialization records exactly the promise profile used to decode and
check the graph. -/
theorem GraphState.init_promises {ps entry input state}
    (initialized : GraphState.init ps entry input = .ok state) : state.promises = ps := by
  simp only [GraphState.init, bind, Except.bind] at initialized
  repeat' first | contradiction | split at initialized
  cases initialized
  rfl

end EsmSplit.Approaches.Operations

end
