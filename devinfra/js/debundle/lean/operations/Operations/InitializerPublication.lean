import Operations.InitializerOutput
import Operations.InitializerPlan
import EsmSplit.CoreJS.TerminalInitializer
import EsmSplit.ESTree.InitializerModules
import EsmSplit.ModulePath
import NativeJs.Input

namespace EsmSplit.Approaches.Operations.InitializerPublication

/-- Find the physical declaration that produced the selected executable slot. A
split declarator shares its statement span with its siblings. Pass the whole
physical statement to the renderer, which requires exactly one declarator. -/
private def sourceIndex (state : GraphState) (request : InitializerPlan.Request)
    (stock : ESTree.Program) : Except String Nat := do
  let some part := state.parts.find? (·.file.name == request.source) | throw "initializer chunk is absent"
  let some caller := part.modules.find? (·.name == request.source) | throw "initializer caller is absent"
  let id := (GraphUnitId.forOrdinal part.base request.ordinal).toNat
  let some index := caller.body.findIdx? (·.1 == id) | throw "initializer declaration moved out of its source"
  let units ← ESTreeUnits.nodes stock
  let slots := CoreJS.LinkedInput.executableSlots units
  unless slots.size == caller.body.length do throw "initializer caller executable slot count differs"
  let some span := slots[index]?.bind (fun slot => units[slot]?.bind (·.span)) |
    throw "missing staged initializer range"
  let some physical := stock.body.findIdx? (·.span == some span) | throw "missing physical initializer declaration"
  return physical

/-- The published guarantee names the row erased by the composed theorem. -/
private def evidence (state : GraphState) (request : InitializerPlan.Request)
    (out : InitializerOutput.CheckedOutput (InitializerOutput.ReadbackContext.ofGraph state))
    (_ : CoreJS.InitializerCallBody.TerminalGuarantee state.layout.strength
      (CoreJS.HostPromise.Worlds state.promises) state.installed out.next.installed (out.helperId.toNat + 1)) : Lean.Json :=
  Lean.Json.mkObj [("source", .str request.source), ("unit", Lean.toJson request.ordinal.toNat),
    ("target", .str request.target), ("binding", .str request.binding), ("helper", .str request.helper),
    ("privateRow", Lean.toJson (out.helperId.toNat + 1)),
    ("guarantee", .str ("private-row-projected/" ++ state.layout.strength.label))]

/-- Finalize the verified staging tree. Reparse both files after writing them
and check the composition against the layout that produced this tree. -/
def apply (state : GraphState) (stage : System.FilePath) (request : InitializerPlan.Request) : IO Lean.Json := do
  let callerFile := stage / request.source
  let providerFile := stage / request.target
  let callerText ← IO.FS.readFile callerFile
  let providerText ← IO.FS.readFile providerFile
  let caller ← IO.ofExcept (NativeJs.resolveSource callerText)
  let provider ← IO.ofExcept (NativeJs.resolveSource providerText)
  let index ← IO.ofExcept (sourceIndex state request caller.program)
  let specifier := EsmSplit.relativeUrlSpecifier request.source request.target
  let (newCaller, newProvider) ← IO.ofExcept
    (ESTree.InitializerSource.renderModules callerText providerText specifier request.helper caller index)
  IO.FS.writeFile callerFile newCaller
  IO.FS.writeFile providerFile newProvider
  let callerRead ← NativeJs.readModule callerFile
  let providerRead ← NativeJs.readModule providerFile
  IO.ofExcept do
    ESTree.InitializerSource.checkModules callerText newProvider specifier request.helper index
      caller provider callerRead providerRead
    let prior := InitializerOutput.ReadbackContext.ofGraph state
    let out ← InitializerOutput.check prior request.source request.target request.ordinal request.helper callerRead providerRead
    return evidence state request out (out.proof.compose state.layout.holds)

end EsmSplit.Approaches.Operations.InitializerPublication
