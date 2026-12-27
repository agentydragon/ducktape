module

public import Checker.Graph.Module
public import Checker.Graph.Identity
public import Checker.Graph.Layout
public import Checker.Graph.Move
public import Checker.Graph.Rename
import Checker.Ownership.ImportProviders
public import CoreJS.Modules.ModuleInput
import CoreJS.Modules.ModuleLocation
public import ESTree.Units
import SplitPlan.FilePlan
import CoreJS.Split.Program

public section

open Debundle.Request

namespace Debundle.Checker

open CoreJS

/-- Every source node has a summary, but only executable nodes have a statement.
Both tables use ordinals in the original file, independent of current ownership. -/
structure SourceRows where
  statements : Std.HashMap FileUnitOrdinal CoreJS.Stmt
  summaries : Array SplitPlan.UnitSummary

def SourceRows.prepare (file : GraphModule) (base : GraphUnitId) (original : CoreJS.Module) :
    Except String SourceRows := do
  let rowList ← graphUnitsToFileOrdinals base file.nodes.size original.body
  let rows := Std.HashMap.ofList rowList
  let mut summaries : Array SplitPlan.UnitSummary := #[]
  for (node, i) in file.nodes.zipIdx do
    let summary ← match rows[FileUnitOrdinal.ofNat i]? with
      | some stmt => pure (summarizeUnit [] node stmt)
      | none => do
        unless node.item matches .import_ _ | .exportNamed { declaration := none, .. } do
          throw s!"unsupported omitted source node {i}"
        pure default
    summaries := summaries.push summary
  return ⟨rows, summaries⟩

/-- Original syntax, its offset in the authenticated node array, and the current
owners of its executable rows. Each generated module has exactly one source file. -/
structure GraphPart where
  file : GraphModule
  base : GraphUnitId
  original : CoreJS.Module
  modules : List CoreJS.Module
  /-- Build the original ordinal index and summaries together on the first move. -/
  sourceRows : Thunk (Except String SourceRows) :=
    Thunk.mk fun _ => SourceRows.prepare file base original
  /-- The module uses a stand-in: it cannot be a move's source, and its output is its input bytes. -/
  standIn : Bool := false
  /-- Display names of the original module's bindings, shared by every module split from it. -/
  renames : Renames := []
  /-- Declared import lists of this part's modules: each module's static imports, in order.
  An entry the module does not read is a bare import. Planning keeps them, and
  `GraphState.settle` refuses a layout whose dependencies a list does not cover. -/
  declared : Std.HashMap String (List String) := {}
  /-- The uses of `import.meta` here that a host promise makes the same in every module (`ModuleLocation.ofModule`). -/
  shared : List SharedMeta := []
  staticResolve : Bool := false
  selectionRows : Option (SelectionRows (some file.nodes) ⟨file.name, staticResolve⟩ shared) := none

@[expose] def GraphPart.location (part : GraphPart) : ModuleInput.Location :=
  ⟨part.file.name, part.staticResolve⟩

/-- Plan `spec` inside the original lexical scope of `part` and build its
modules. Import order is settled only once the whole layout is known. -/
private def GraphPart.build (part : GraphPart) (spec : SplitPlan.ModuleAssignment) :
    Except String (List CoreJS.Module) := do
  let providers := ImportProviders.index part.original.imports
  let rows ← part.sourceRows.get
  let rowsOf := rows.summaries
  let plan := SplitPlan.planFile rowsOf part.original.exports spec
  let lookup (id : Nat) := rows.statements[FileUnitOrdinal.ofNat id]?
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
    let imports := external ++ m.imports
    let imported := imports.flatMap fun req => req.names.map (·.localName)
    for (id, _) in m.body do
      if let some name := (rowsOf.getD id default).assigns.find? imported.contains then
        throw s!"unit {id} would introduce an assignment to imported binding {name}"
    return { m with imports, body := m.body.map fun (i, stmt) =>
      ((GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat i)).toNat, stmt) }
  -- Keep every other unit that uses `import()` or `import.meta` at its original module path.
  for m in modules do
    if m.name != part.file.name then
      if part.staticResolve then
        SplitPlan.validateModulePaths [part.file.name, m.name]
        let request := SplitPlan.relativeUrlSpecifier m.name part.file.name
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

/-- Accumulate disjoint claims on original units before building any owner. -/
structure DeclaredPart where
  claimed : Std.HashMap Nat String := {}
  requests : Array (Nat × MoveOperation) := #[]

def DeclaredPart.select (draft : DeclaredPart) (part : GraphPart) (k : Nat) (r : MoveOperation) :
    Except String DeclaredPart := do
  let rows ← part.sourceRows.get
  r.checkUnits (fun id => do
    if let some owner := draft.claimed[id]? then
      throw s!"source unit {id} belongs to `{owner}`, not `{r.source}`"
    let some stmt := rows.statements[FileUnitOrdinal.ofNat id]? | throw s!"unknown source unit {id}"
    return stmt) part.location (some part.file.nodes) part.shared part.selectionRows
  let claimed := r.units.foldl (fun owners id => owners.insert id.toNat r.target) draft.claimed
  return ⟨claimed, draft.requests.push (k, r)⟩

/-- Generate each module once from its final ownership, preserving file order
and the authored order of module creation. -/
def GraphPart.finishDeclared (part : GraphPart) (draft : DeclaredPart) :
    Except String GraphPart := do
  let rows ← part.sourceRows.get
  let kept := (List.range part.file.nodes.size).filter fun id =>
    rows.statements.contains (FileUnitOrdinal.ofNat id) && !draft.claimed.contains id
  let requests := draft.requests.toList.map Prod.snd
  let spec : SplitPlan.ModuleAssignment := {
    entry := part.file.name
    modules := (part.file.name, kept) :: requests.map fun r => (r.target, r.units.map (·.toNat)) }
  let declared := requests.foldl (fun d r => d.insert r.target r.importOrder) part.declared
  let modules ← part.build spec
  return { part with modules, declared }

theorem GraphPart.finishDeclared_source {part next : GraphPart} {draft}
    (result : part.finishDeclared draft = .ok next) :
    (next.file.name, next.original, next.standIn) = (part.file.name, part.original, part.standIn) := by
  simp only [GraphPart.finishDeclared, bind, Except.bind, pure, Except.pure] at result
  repeat' first | contradiction | split at result
  cases result
  rfl

end Debundle.Checker

end
