import EsmSplit.Approaches.Operations.Move
import EsmSplit.CoreJS.EntryExports
import EsmSplit.CoreJS.LinkedInput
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

def GraphModule.read (files : Lean.Json) (name : String) : Except String GraphModule := do
  let ast ← files.getObjVal? name
  let source ← ast.getObjValAs? String "sourceText"
  return { name, ast, source, nodes := ← ESTreeUnits.checkedNodes ast source }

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
