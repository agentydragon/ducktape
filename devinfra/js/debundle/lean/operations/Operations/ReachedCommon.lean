module

public import Operations.ReachedBatch
public import Operations.PairedComparison

public section

namespace EsmSplit.Approaches.Operations.BatchSelection.Reached

open CoreJS CoreJS.LinkedBehavior

abbrev Alternative := Except Refusal (Bool × Strength)

/-- An alternative receipt labels only a pair actually offered by the original selector. -/
def commonVisit (s : GraphState) : Visit s Alternative := fun flag _ pair exports =>
  (PairedComparison.certify s pair exports).map fun cert =>
    have _all := (cert.motion.exactLayout s.promises).allOutcomes
    have _checkpoint := cert.motion.checkpoint
    (flag, .allOutcomes)

private def offered (read : α → Alternative) : Check α → Alternative
  | .beforeLink e => .error e
  | .linked _ note _ _ => read note

/-- Run the existing preference rule on observed alternative verdicts.
A full original bypassed retry planning; when the alternative needs that
retry there is no evidence from which to select or even infer an offer. -/
def decideWith (read : α → Alternative) : Trace α → Option Alternative
  | .prepareFailed e | .plainPlanFailed e => some (.error e)
  | .checked plain retry => Id.run do
    let first := offered read plain
    let kept := match retry with
      | .checked a => some (offered read a)
      | .planFailed e => some (.error e)
      | _ => none
    if let .full := retry then
      if !(first.toOption.any fun a => a.2 == .allOutcomes) then return none
    return some (preferRequests Prod.snd combined first (fun _ => kept))

def commonDecision : Trace Alternative → Option Alternative := decideWith id

end EsmSplit.Approaches.Operations.BatchSelection.Reached

end
