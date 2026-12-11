import EsmSplit.CoreJS.SyntaxMatch
import Operations.Graph

open CoreJS EsmSplit.Approaches.Operations

namespace EditorInit

/-- The candidate reconstructed from the graph to be published, with the
placement guarantee for that candidate and the deployment's host promises. -/
structure StartupCertificate (state : GraphState) (world : World) where
  candidate : Program
  holds : state.layout.strength.Holds (HostPromise.Worlds state.promises) state.installed candidate
  admitted : HostPromise.Worlds state.promises world

def startupCertificate (state : GraphState) (expected : List HostPromise)
    (admitted : HostPromise.Worlds expected world) : Except String (StartupCertificate state world) := do
  if state.parts.any (·.standIn) then
    throw "certificate startup requires a fully lowered graph"
  let candidate ← LinkedInput.installTemplates state.checked.program state.templates
  let some ⟨equal⟩ := SyntaxMatch.programEq candidate state.layout.installed |
    throw "published layout differs from the checked installed program"
  if same : state.promises = expected then
    return { candidate, holds := equal.symm ▸ state.layout.holds, admitted := same.symm ▸ admitted }
  else throw "certificate startup requires the exact page host promises"

end EditorInit
