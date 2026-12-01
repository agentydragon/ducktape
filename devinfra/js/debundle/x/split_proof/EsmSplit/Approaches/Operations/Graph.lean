import EsmSplit.Approaches.Operations.Move
import EsmSplit.CoreJS.EntryExports
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.ModuleInput
import EsmSplit.CoreJS.ModuleLocation
import EsmSplit.ESTreeUnits

/-! Each original module owns a disjoint interval of source IDs. Its output
modules share that interval's AST and the original module's lexical scope. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

structure GraphModule where
  name : String
  ast : Lean.Json
  source : String
  nodes : Array Lean.Json

def GraphModule.fromAST (name : String) (ast : Lean.Json) : Except String GraphModule := do
  let source ← ast.getObjValAs? String "sourceText"
  return { name, ast, source, nodes := ← ESTreeUnits.checkedNodes ast source }

/-- Resolve only ordinary static requests from the parsed source, with the same
URL rules the linker will use. The host must load the source and emitted files
as ES modules. Reject unsupported paths before opening them. -/
def GraphModule.dependencies (file : GraphModule) : Except String (List String) := do
  let mut deps := #[]
  for node in file.nodes do
    match LowerJson.typ node with
    | "ImportDeclaration" =>
      let req ← ModuleInput.importDecl file.name node
      validateModulePaths [req.source]
      unless req.source.endsWith ".mjs" || req.source.endsWith ".js" do
        throw s!"expected a local .mjs or .js dependency: {req.source}"
      deps := deps.push req.source
    | "ExportAllDeclaration" => throw "unsupported re-export from another module"
    | "ExportNamedDeclaration" =>
      unless (← node.getObjVal? "source") == .null do throw "unsupported re-export from another module"
    | _ => pure ()
  return deps.toList

/-- Relative string-literal `import()` targets in one source unit, resolved
with the static import rules. Other requests stay under the deployment premise
in the README's dynamic import section. -/
private partial def literalDynamicTargets (importer : String) (j : Lean.Json) :
    Except String (List String) := do
  let own ← if LowerJson.typ j == "ImportExpression" && LowerJson.typ (LowerJson.fld j "source") == "Literal" then do
      let request ← FromESTree.stringLiteral (LowerJson.fld j "source")
      if request.startsWith "./" || request.startsWith "../" then
        pure [← (ModuleInput.resolve importer request).mapError fun why => s!"dynamic import {request}: {why}"]
      else pure []
    else pure []
  return own ++ (← (LowerJson.children j).toList.flatMapM (literalDynamicTargets importer))

/-- Whether any original unit uses `import()` or `import.meta`, and the targets of
relative string-literal `import()` requests. -/
structure LocationUses where
  dependent : Bool := false
  targets : List String := []

/-- `files` pairs each original module path with its units. -/
def LocationUses.scan (files : List (String × Array Lean.Json)) : Except String LocationUses := do
  let mut uses : LocationUses := {}
  for (name, nodes) in files do
    for node in nodes do
      if ModuleLocation.dependent node then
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

/-- On an acyclic graph the loader's evaluation schedule places every dependency
strictly before its importer. Require all modules to participate in that schedule. -/
private def checkGraph (program : Program) : Except String Unit := do
  let names := program.modules.map (·.name)
  let order := program.evalOrder
  unless names.Nodup && decide (order.Perm names) do
    throw "static graph has missing or unreachable modules"
  for m in program.modules do
    for req in m.imports do
      unless names.contains req.source do throw s!"{m.name}: missing static provider {req.source}"
      unless order.idxOf req.source < order.idxOf m.name do
        -- Name the imported bindings: they locate the reference that closes the cycle.
        throw s!"cyclic static module request: {m.name} imports {req.source} for {(req.names.map Prod.snd).take 20}"

/-- Original syntax, its offset in the authenticated node array, and the current
owners of its executable rows. Each worker has exactly one source file. -/
structure GraphPart where
  file : GraphModule
  base : Nat
  original : CoreJS.Module
  modules : List CoreJS.Module

private def GraphPart.move (part : GraphPart) (request : MoveOperation) : Except String GraphPart := do
  let localRows (m : CoreJS.Module) := m.body.map fun (id, stmt) => (id - part.base, stmt)
  let current : Program := ⟨part.file.name, part.modules.map fun m => { m with body := localRows m }⟩
  request.checkSelection current (some part.file.nodes)

  -- Plan inside the original lexical scope. The extra planner row keeps the
  -- public interface in the original module, even for moved inline exports.
  let localBody := localRows part.original
  let rows := Std.HashMap.ofList localBody
  let mut summaries : Array EsmSplit.Stmt := #[]
  for (node, i) in part.file.nodes.zipIdx do
    let summary ← match rows[i]? with
      | some stmt => pure (summarizeUnit [] node stmt)
      | none => do
        unless LowerJson.typ node == "ImportDeclaration" ||
            (LowerJson.typ node == "ExportNamedDeclaration" && LowerJson.isNull (LowerJson.fld node "declaration")) do
          throw s!"unsupported omitted source node {i}"
        pure default
    summaries := summaries.push summary
  let interface := summaries.size
  let publicRow : EsmSplit.Stmt := {
    src := ""
    lazy := part.original.exports.map Prod.snd
    exports := part.original.exports.map fun (pub, loc) => (pub, some loc) }
  let bundle : EsmSplit.Bundle := summaries.toList ++ [publicRow]
  let spec := placement current request
  let spec := { spec with modules := spec.modules.map fun (owner, units) =>
    (owner, if owner == spec.entry then units ++ [.stmt interface] else units) }
  let plan := EsmSplit.mkPlan bundle spec
  let modules ← plan.mods.mapM fun planned => do
    let m := moduleOfIndexed localBody bundle plan planned
    -- A worker borrows only the original import bindings its body uses,
    -- directly from their providers (including default and aliased imports).
    let used := m.body.flatMap fun (_, stmt) => stmt.free
    let mut external := part.original.imports
    if m.name != part.file.name then
      external := []
      for provider in (part.original.imports.map (·.source)).eraseDups do
        let names := (part.original.imports.filter (·.source == provider)).flatMap (·.names)
        let selected := names.filter fun (_, loc) => used.contains loc
        unless selected.isEmpty do
          external := external ++ [⟨provider, selected⟩]
    let priority := request.importPriority current m.name
    let imports := EsmSplit.sortBy (fun (req : CoreJS.Import) => priority.idxOf req.source)
      (external ++ m.imports)
    if m.name == request.target then request.checkImportOrder { m with imports }
    let imported := imports.flatMap fun req => req.names.map Prod.snd
    for (id, _) in m.body do
      if let some name := (bundle.stmt id).assigns.find? imported.contains then
        throw s!"unit {id} would introduce an assignment to imported binding {name}"
    return { m with imports, body := m.body.map fun (i, stmt) => (part.base + i, stmt) }
  -- Keep every unit that uses `import()` or `import.meta` at its original module path.
  for m in modules do
    if m.name != part.file.name then
      for (id, _) in m.body do
        if part.file.nodes[id - part.base]?.any ModuleLocation.dependent then
          throw s!"unit {id - part.base} uses import() or import.meta and must stay in {part.file.name}"
  return { part with modules }

/-- Graph modules in reading order, each decoded at its offset in the
graph-wide identity space. Decoding a module as soon as it is read lets an
unsupported unit refuse before the rest of the graph is parsed. -/
structure GraphInput where
  files : Array (GraphModule × CoreJS.Module × List LinkedInput.TemplateSite) := #[]
  size : Nat := 0

def GraphInput.push (input : GraphInput) (file : GraphModule) : Except String GraphInput := do
  let (original, sites) ← (LinkedInput.decodeOperationsModule file.name file.nodes input.size).mapError
    fun why => s!"{file.name}: {why}"
  return { files := input.files.push (file, original, sites), size := input.size + file.nodes.size }

structure CheckedGraph where
  program : Program
  parts : List GraphPart
  nodes : Array Lean.Json

/-- `existing` lists the requested targets that already exist next to the
input. A graph that uses `import()` or `import.meta` may request them at run
time, so it refuses those targets and the targets of its literal requests. -/
def checkedGraph (entry : String) (input : GraphInput)
    (requests : List MoveOperation) (existing : List String := []) : Except String CheckedGraph := do
  let mut nodes := #[]
  let mut parts : Array GraphPart := #[]
  let mut templates := #[]
  let uses ← LocationUses.scan (input.files.toList.map fun (file, _, _) => (file.name, file.nodes))
  for (file, original, sites) in input.files do
    templates := templates ++ sites.toArray
    parts := parts.push ({ file, base := nodes.size, original, modules := [original] } : GraphPart)
    nodes := nodes ++ file.nodes
  let together (ps : Array GraphPart) : Program := ⟨entry, ps.toList.flatMap (·.modules)⟩
  -- A site keeps its binding wherever its unit moves, so both layouts read the
  -- one template object the registry allocates for it.
  let install (p : Program) := LinkedInput.installTemplates p templates.toList
  let before := together parts
  checkGraph before
  let installed ← install before
  for (request, i) in requests.zipIdx do
    parts ← (do
      validateModulePaths [request.target]
      unless request.target.endsWith ".mjs" do throw "expected an .mjs graph output module"
      unless ((together parts).find request.target).isNone do
        throw s!"the operation target `{request.target}` must be a new module"
      uses.checkTarget existing request.target
      let some (part, index) := parts.toList.zipIdx.find? (fun (pair : GraphPart × Nat) =>
          pair.1.modules.any (·.name == request.source)) |
        throw s!"the operation source `{request.source}` does not name a current module"
      let next := parts.set! index (← (part.move request).mapError fun why => s!"{part.file.name}: {why}")
      let after := together next
      checkGraph after
      let pair ← checkProbePair installed (← install after)
      let _ ← checkLinkedMove pair (allowInitializerSwap := true)
      for original in before.modules do
        let a ← EntryExports.resolve original.name pair.before.linked
        let b ← EntryExports.resolve original.name pair.after.linked
        unless decide (a.Perm b) do
          throw s!"{original.name}: {EntryExports.mismatch a b}"
      return next).mapError fun why => s!"operation {i + 1}: {why}"
  return { program := together parts, parts := parts.toList, nodes }

end EsmSplit.Approaches.Operations
