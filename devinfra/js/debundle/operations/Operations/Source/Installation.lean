module

public import Operations.LiveClosureSource
public import EsmSplit.CoreJS.Modules.OrderedLinks
public import EsmSplit.CoreJS.Equivalence.StateMatch

public section

namespace EsmSplit.Approaches.Operations.SourceReplayWorld

open CoreJS ModuleFiles LiveClosureSource

/-- A structural certificate. The checked view binds the complete input
projection to the physical files; the links constrain the active schedule. -/
structure Certified (p : CallableReceiver.Plan) (tree : Readback) where
  view : View p tree
  candidate : Program
  decoded : reinstall (GraphRealization.decode p.input p.final tree) p.final.templates = .ok candidate
  links : HoistedFunctionLink.OrderedLinks p.initial.installed candidate

def check (p : CallableReceiver.Plan) (tree : Readback) : Except String (Certified p tree) := do
  let view ← LiveClosureSource.check p tree
  if tag : (p.final.layout.proof matches .ordered _) = true then
    let ⟨candidate, decoded, installed⟩ ← view.gate.physical.output
    return ⟨view, candidate, decoded, by
      rw [installed]
      exact GraphState.applyAll_orderedLinks p.moved (by
        cases h : p.final.layout.proof <;> simp [h] at tag ⊢)⟩
  else throw "source replay requires ordered links"

end EsmSplit.Approaches.Operations.SourceReplayWorld

namespace EsmSplit.Approaches.Operations.SourceEvidenceReplay

open CoreJS

/-- Fail closed even for identical model stops. Compare the entire probe
state, including private rows, captures, handed handles and presentation. -/
def agree (original staged : Res World.probe Unit) :
    Except String { s // original = .ok () s ∧ staged = .ok () s } := do
  match ho : original, hs : staged with
  | .ok () a, .ok () b =>
    let some ⟨same⟩ := StateMatch.probe a b | throw "startup states differ"
    return ⟨a, ho, by rw [hs, same]⟩
  | _, _ => throw "startup did not finish normally"

end EsmSplit.Approaches.Operations.SourceEvidenceReplay

end
