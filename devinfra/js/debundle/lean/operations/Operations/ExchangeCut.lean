module

public import Operations.GraphTrace
public import EsmSplit.CoreJS.AppendExchangeReplay
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.OrderedLinks
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.ExchangeCut

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

/-- A checked exchange followed by one shared captured schedule. The
unchanged part may run arbitrary effects before the call of interest. -/
structure Checked (p q : Program) where
  pair : CheckedProbePair p q
  ready : pair.before.ready = pair.after.ready
  left : List LinkedUnit
  right : List LinkedUnit
  tail : List LinkedUnit
  source : executableUnits pair.before = left ++ tail
  target : executableUnits pair.after = right ++ tail
  runs : ExactProjectedSwap.EqualRuns pair.before.ready left right

/-- Check against actual executable units. Only the first count units
are permuted. The rest must agree on syntax, IDs and lexical captures. -/
def check {p q : Program} (pair : CheckedProbePair p q) (count : Nat) : Except String (Checked p q) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "different link states"
  let us := (unitsOf pair.before.linked).filter fun u => !u.stmt.inert
  let vs := (unitsOf pair.after.linked).filter fun u => !u.stmt.inert
  let some ⟨same⟩ := sameUnits? (us.drop count) (vs.drop count)
    | throw "changed tail"
  let (steps, ⟨runs⟩) ← (ExactProjectedSwap.checkScheduleSteps pair.before.ready
    (captureUnits (us.take count)) (captureUnits (vs.take count))).mapError (·.reason)
  unless steps > 0 do throw "expected an exchange"
  have split (xs : List LinkedUnit) :
      captureUnits xs = captureUnits (xs.take count) ++ captureUnits (xs.drop count) := by
    rw [captureUnits, captureUnits, captureUnits, ← List.map_append, List.take_append_drop]
  return ⟨pair, ready, captureUnits (us.take count), captureUnits (vs.take count), captureUnits (us.drop count),
    by unfold executableUnits; exact split us,
    by unfold executableUnits; rw [OrderedRegion.sameUnits_capture same]; exact split vs, runs⟩

end EsmSplit.Approaches.Operations.ExchangeCut

end
