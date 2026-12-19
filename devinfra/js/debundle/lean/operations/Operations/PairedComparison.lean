module

public import Operations.Graph
public import Operations.CommonEntry

public section

namespace EsmSplit.Approaches.Operations.PairedComparison

open CoreJS CoreJS.LinkedBehavior

/-- A schedule certificate alone does not settle the public interface. -/
structure Certified (s : GraphState) (q : Program) where
  motion : CommonValidator.Result s.installed q
  entry : SameExports s.installed q
  publicExports : PreservesPublicExports s.before.modules s.installed q

def certify (s : GraphState) {q} (pair : CheckedProbePair s.installed q) (exports : ExportGate s q) :
    Except Refusal (Certified s q) := do
  let motion ← (CommonValidator.check pair).mapError Refusal.ofReason
  let ⟨entry, others⟩ := (← exports.get).down
  return ⟨motion, entry, others⟩

/-- Reuse the successful check on the supplied pair in downstream proofs. -/
theorem certify_motion {s : GraphState} {q} {pair : CheckedProbePair s.installed q}
    {exports : ExportGate s q} {c : Certified s q} (h : certify s pair exports = .ok c) :
    CommonValidator.check pair = .ok c.motion := by
  cases hm : CommonValidator.check pair <;> cases he : exports.get <;>
    simp [certify, hm, he, bind, Except.bind, Except.mapError, pure, Except.pure] at h
  cases h
  rfl

end EsmSplit.Approaches.Operations.PairedComparison

end
