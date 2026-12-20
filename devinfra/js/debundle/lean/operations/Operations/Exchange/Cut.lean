module

public import Operations.Graph.Trace
public import Operations.LinkedExchange
public import EsmSplit.CoreJS.Modules.OrderedLinks
public import EsmSplit.CoreJS.Equivalence.StateMatch
public import EsmSplit.CoreJS.Equivalence.UnitMatch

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
  beforeScope : OrderedMachine.compatible (executableUnits pair.before) (OrderedMachine.active pair.before) = true
  afterScope : OrderedMachine.compatible (executableUnits pair.after) (OrderedMachine.active pair.after) = true
  runs : ∀ w d n, Machine.runUnits (n+2) left (linkState w d pair.before.ready) =
    Machine.runUnits (n+2) right (linkState w d pair.before.ready)

/-- Check against actual executable units. Only the first count units
are permuted. The rest must agree on syntax, IDs and lexical captures. -/
def check {p q : Program} (pair : CheckedProbePair p q) (count : Nat) : Except String (Checked p q) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "different link states"
  let us := (unitsOf pair.before.linked).filter fun u => !u.stmt.inert
  let vs := (unitsOf pair.after.linked).filter fun u => !u.stmt.inert
  let some ⟨same⟩ := sameUnits? (us.drop count) (vs.drop count)
    | throw "changed tail"
  let left := captureUnits (us.take count)
  let right := captureUnits (vs.take count)
  let plan := ExchangeScript.scriptFor left right
  let ⟨runs⟩ ← (MachineExchange.checkStepsFor (LinkedExchange.step? pair.before.ready)
    left right plan).mapError (·.reason)
  unless plan.any (!·.isEmpty) do throw "expected an exchange"
  let .isTrue h := (inferInstance : Decidable (OrderedMachine.compatible
      (executableUnits pair.before) (OrderedMachine.active pair.before) = true))
    | throw "unsupported source capture"
  let .isTrue k := (inferInstance : Decidable (OrderedMachine.compatible
      (executableUnits pair.after) (OrderedMachine.active pair.after) = true))
    | throw "unsupported target capture"
  have split (xs : List LinkedUnit) :
      captureUnits xs = captureUnits (xs.take count) ++ captureUnits (xs.drop count) := by
    rw [captureUnits, captureUnits, captureUnits, ← List.map_append, List.take_append_drop]
  return ⟨pair, ready, captureUnits (us.take count), captureUnits (vs.take count), captureUnits (us.drop count),
    by unfold executableUnits; exact split us,
    by unfold executableUnits; rw [OrderedRegion.sameUnits_capture same]; exact split vs, h, k,
    fun w d n => runs w n _ ⟨d,rfl⟩⟩

end EsmSplit.Approaches.Operations.ExchangeCut

end
