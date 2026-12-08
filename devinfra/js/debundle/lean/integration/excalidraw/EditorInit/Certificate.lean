import EsmSplit.CoreJS.SyntaxMatch
import Operations.Graph

open CoreJS EsmSplit.Approaches.Operations

namespace EditorInit

/-- The candidate reconstructed from the graph to be published, with the
placement guarantee for that candidate and the deployment's host promises. -/
structure StartupCertificate (state : GraphState) (world : World) : Type where
  installed : LinkedInput.installTemplates state.checked.program state.templates = .ok state.layout.installed
  admitted : HostPromise.Worlds state.promises world

def startupCertificate (state : GraphState) (expected : List HostPromise)
    (admitted : HostPromise.Worlds expected world) : Except String (StartupCertificate state world) := do
  if state.parts.any (·.standIn) then
    throw "certificate startup requires a fully lowered graph"
  match installed : LinkedInput.installTemplates state.checked.program state.templates with
  | .error why => throw why
  | .ok candidate =>
    let some ⟨equal⟩ := SyntaxMatch.programEq candidate state.layout.installed |
      throw "published layout differs from the checked installed program"
    if same : state.promises = expected then
      return { installed := installed.trans (congrArg Except.ok equal), admitted := same.symm ▸ admitted }
    else throw "certificate startup requires the exact page host promises"

end EditorInit
