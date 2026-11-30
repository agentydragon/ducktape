import EsmSplit.Approaches.Operations.Move
import EsmSplit.CoreJS.EntryExports
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.ModuleInput
import EsmSplit.CoreJS.ModuleLocation
import EsmSplit.ESTreeUnits

/-! Extract from one import-free provider inside a supplied static module graph.
The provider constructor uses its original local ordinals. All other modules get
disjoint ordinals and participate in the actual whole-program link and schedule. -/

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
URL rules the linker will use. Reject unsupported paths before opening them. -/
def GraphModule.dependencies (file : GraphModule) : Except String (List String) := do
  let mut deps := #[]
  for node in file.nodes do
    match Lower.typ node with
    | "ImportDeclaration" =>
      let req ← ModuleInput.importDecl file.name node
      validateModulePaths [req.source]
      unless req.source.endsWith ".mjs" do throw s!"expected a local .mjs dependency: {req.source}"
      deps := deps.push req.source
    | "ExportAllDeclaration" => throw "unsupported re-export from another module"
    | "ExportNamedDeclaration" =>
      unless (← node.getObjVal? "source") == .null do throw "unsupported re-export from another module"
    | _ => pure ()
  return deps.toList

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
        throw s!"cyclic static module request: {m.name} imports {req.source}"

structure CheckedGraph where
  program : Program
  provider : Program
  nodes : Array Lean.Json

def checkedGraph (entry : String) (provider : GraphModule) (unchanged : List GraphModule)
    (requests : List MoveOperation) : Except String CheckedGraph := do
  for file in provider :: unchanged do
    for node in file.nodes do
      let uses ← (ModuleLocation.uses file.name node { nativeRecord := true }).mapError
        fun why => s!"{file.name}: {why}"
      unless uses.isEmpty do throw s!"{file.name}: graph extraction does not support dynamic import or import.meta"
  let decoded ← LinkedInput.decodeOperationsSourceNodes provider.nodes provider.name
  let mut state ← initialDecoded decoded
  let mut nodes := provider.nodes
  let mut externalModules := #[]
  for file in unchanged do
    let m ← (LinkedInput.decodeOperationsModule file.name file.nodes nodes.size).mapError
      fun why => s!"{file.name}: {why}"
    externalModules := externalModules.push m
    nodes := nodes ++ file.nodes
  let together (p : Program) : Program := ⟨entry, p.modules ++ externalModules.toList⟩
  let before := together state.program
  checkGraph before
  for (request, i) in requests.zipIdx do
    state ← (do
      unless request.target.endsWith ".mjs" do throw "expected an .mjs graph output module"
      unless !(externalModules.any (·.name == request.target)) do
        throw s!"target {request.target} is an existing input module"
      let next ← applyChecked state request
      let after := together next.program
      checkGraph after
      let pair ← checkProbePair before after
      let _ ← checkLinkedMove pair
      for original in before.modules do
        let a ← EntryExports.resolve original.name pair.before.linked
        let b ← EntryExports.resolve original.name pair.after.linked
        unless decide (a.Perm b) do
          throw s!"{original.name}: {EntryExports.mismatch a b}"
      return next).mapError fun why => s!"operation {i + 1}: {why}"
  return { program := together state.program, provider := state.program, nodes }

end EsmSplit.Approaches.Operations
