module

public import Checker.Graph.Module
public import Checker.Graph.Identity
public import Request.Operation
public import Checker.Move
public import Checker.LiteralWriterRoute
public import Checker.Rename
import Checker.ImportProviders
public import EsmSplit.CoreJS.Modules.ModuleInput
import EsmSplit.CoreJS.Modules.ModuleLocation
import EsmSplit.CoreJS.Footprint.Reachability
public import EsmSplit.ESTreeUnits
import EsmSplit.FilePlan
import EsmSplit.CoreJS.Transformation.Split.SplitProgram

public section

open Debundle.Request

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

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
  /-- The uses of `import.meta` here that a host promise makes the same in every module (`ModuleLocation.sealedMeta`). -/
  shared : List SharedMeta := []
  staticResolve : Bool := false
  literalOrigin : Option LiteralWriterRoute.Origin := none
  selectionRows : Option (SelectionRows (some file.nodes) ⟨file.name, staticResolve⟩ shared) := none

@[expose] def GraphPart.location (part : GraphPart) : ModuleInput.Location :=
  ⟨part.file.name, part.staticResolve⟩

/-- The planner can recognize the checked source row while it is still using
file-local ordinals. The final provider and raw linked capture are checked again
after import order is settled. -/
def GraphPart.literalRequest? (part : GraphPart) (m : CoreJS.Module) : Option LiteralWriterRoute.Request := do
  let origin ← part.literalOrigin
  let h := origin.localWriter.source
  guard (!part.standIn && part.renames.isEmpty && m.name != part.file.name)
  let _ ← SyntaxMatch.programEq origin.localWriter.program ⟨part.file.name, [part.original]⟩
  guard (m.imports == [⟨part.file.name, [(h.x,h.x)]⟩])
  return ⟨origin, m.name, part.file.name⟩

/-- Plan `spec` inside the original lexical scope of `part` and build its
modules. Standalone moves can supply a priority; declared batches defer all
ordering to the final import check in `settle`. -/
private def GraphPart.build (part : GraphPart) (spec : EsmSplit.ModuleAssignment)
    (priority : Option (String → List String)) : Except String (List CoreJS.Module) := do
  let providers := ImportProviders.index part.original.imports
  let rowList ← graphUnitsToFileOrdinals part.base part.file.nodes.size part.original.body
  let rows := Std.HashMap.ofList rowList
  let summaries ← part.summaries.get
  let (bundle, plan) := EsmSplit.planFile summaries part.original.exports spec
  let rowsOf := bundle.toArray
  let lookup (id : Nat) := rows[FileUnitOrdinal.ofNat id]?
  let modules ← plan.mods.mapM fun planned => do
    let m := moduleOfIndexed lookup rowsOf plan planned
    -- A generated module borrows only the original import bindings its body uses,
    -- directly from their providers (including default and aliased imports).
    -- Only generated modules need the names their bodies use: the original module, which
    -- holds most of the chunk, keeps its imports.
    let mut external := part.original.imports
    if m.name != part.file.name && !part.original.imports.isEmpty then
      let used : Std.HashSet Name :=
        m.body.foldl (fun used (_, stmt) => used.insertMany stmt.free) {}
      external := ImportProviders.usedBy providers used
    let named := external ++ m.imports
    let imports := match priority with
      | some order => EsmSplit.orderFileImports (order m.name) (·.source) named []
      | none => named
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
      if part.staticResolve then
        EsmSplit.validateModulePaths [part.file.name, m.name]
        let request := EsmSplit.relativeUrlSpecifier m.name part.file.name
        unless (← ModuleInput.resolve m.name request) == part.file.name do
          throw s!"cannot recover the original module URL from {m.name}"
      for (id, stmt) in m.body do
        let some ordinal := GraphUnitId.localOrdinal (GraphUnitId.ofNat id) part.base part.file.nodes.size
          | throw s!"graph unit {id} is outside module base {part.base.toNat} and its {part.file.nodes.size} source units"
        if let some node := part.file.nodes[ordinal.toNat]?.filter fun node =>
            let n := ESTree.Node.ofModuleItem node.item
            ModuleLocation.dependent part.shared n &&
              !(ModuleLocation.relocatable part.shared part.location n && !stmt matches .opaque ..) then
          throw s!"unit {ordinal.toNat} uses import() or import.meta and must stay in {part.file.name}\
            {pinnedHint part.shared part.location part.file.nodes node}"
  return modules

/-- The part's modules with local unit IDs, as the planner sees them. -/
def GraphPart.current (part : GraphPart) : Except String Program := do
  let modules ← part.modules.mapM fun m => do
    let rows ← graphUnitsToFileOrdinals part.base part.file.nodes.size m.body
    let body := rows.map fun (ordinal, stmt) => (ordinal.toNat, stmt)
    return { m with body }
  return ⟨part.file.name, modules⟩

/-- Construct a standalone move; its target order is checked after linking. -/
def GraphPart.move (part : GraphPart) (current : Program) (request : MoveOperation) :
    Except String GraphPart := do
  let modules ← part.build (placement current request)
    (some fun name => (part.declared[name]?).getD (request.importPriority current name))
  let declared := match request.importOrder with
    | .declared order => part.declared.insert request.target order
    | .exact _ => part.declared
  return { part with modules, declared }

/-- File-local selection state. A later request can move a unit again from
its new owner; no imports or intermediate graph are needed for that lookup. -/
structure DeclaredPart where
  current : Program
  rows : Std.HashMap Nat (String × CoreJS.Stmt)
  requests : Array (Nat × MoveOperation) := #[]

def DeclaredPart.init (p : Program) : DeclaredPart :=
  ⟨p, p.modules.foldl (fun rows m =>
    m.body.foldl (fun rows (id, stmt) => rows.insert id (m.name, stmt)) rows) {}, #[]⟩

def DeclaredPart.select (draft : DeclaredPart) (part : GraphPart) (k : Nat) (r : MoveOperation) :
    Except String DeclaredPart := do
  r.checkUnits (fun id => do
    let some (owner, stmt) := draft.rows[id]? | throw s!"unknown source unit {id}"
    unless owner == r.source do throw s!"source unit {id} belongs to `{owner}`, not `{r.source}`"
    return stmt) part.location (some part.file.nodes) part.shared part.selectionRows
  let rows := r.units.foldl (fun rows id => rows.modify id fun (_, stmt) => (r.target, stmt)) draft.rows
  return { draft with rows, requests := draft.requests.push (k, r) }

/-- Generate each module once from its final ownership, preserving file order
and the authored order of module creation. -/
def GraphPart.finishDeclared (part : GraphPart) (draft : DeclaredPart) :
    Except String GraphPart := do
  let keep (owner : String) (id : Nat) := (draft.rows[id]?.map Prod.fst) == some owner
  let requests := draft.requests.toList.map Prod.snd
  let spec : EsmSplit.ModuleAssignment := {
    entry := draft.current.entry
    modules := (draft.current.modules.map fun m =>
      (m.name, m.body.filterMap fun (id, _) => if keep m.name id then some id else none)) ++
      requests.map fun r => (r.target, r.units.filter (keep r.target)) }
  let declared := requests.foldl (fun d r => d.insert r.target r.importOrder.order) part.declared
  let modules ← part.build spec none
  return { part with modules, declared }

theorem GraphPart.move_source {part next : GraphPart} {current request}
    (result : part.move current request = .ok next) :
    (next.file.name, next.original, next.standIn) = (part.file.name, part.original, part.standIn) := by
  simp only [GraphPart.move, bind, Except.bind, pure, Except.pure] at result
  split at result <;> cases result
  rfl

theorem GraphPart.finishDeclared_source {part next : GraphPart} {draft}
    (result : part.finishDeclared draft = .ok next) :
    (next.file.name, next.original, next.standIn) = (part.file.name, part.original, part.standIn) := by
  simp only [GraphPart.finishDeclared, bind, Except.bind, pure, Except.pure] at result
  split at result <;> cases result
  rfl

end Debundle.Checker

end
