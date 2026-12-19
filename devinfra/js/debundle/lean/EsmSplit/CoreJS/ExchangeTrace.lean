module

public import EsmSplit.CoreJS.ExchangeScript
public import EsmSplit.CoreJS.UnitMatch

public section

namespace CoreJS.ExactProjectedSwap

open LinkedBehavior

/-- A grouped step consumes a nonempty part of the script. Its checker
certifies the complete output, including any untouched suffix. -/
structure Batch (Step : List LinkedUnit → List LinkedUnit → Prop)
    (units : List LinkedUnit) (indices : ExchangeScript.Plan) where
  remaining : ExchangeScript.Plan
  out : List LinkedUnit
  shorter : remaining.length < indices.length
  step : Step units out

/-- Evidence for the exact schedule the checker visited. Adjacent rules
only justify their own prefix; the audit handles its untouched tail. -/
inductive ExchangeTrace (Step : List LinkedUnit → List LinkedUnit → Prop) :
    List LinkedUnit → List LinkedUnit → Prop where
  | done {units target} (same : SameUnits units target) : ExchangeTrace Step units target
  | grouped {units next target} (step : Step units next) (more : ExchangeTrace Step next target) :
      ExchangeTrace Step units target
  | adjacent {units target} (pos : ExchangeScript.Position units)
      (step : Step (pos.pre ++ [pos.left, pos.right]) (pos.pre ++ [pos.right, pos.left]))
      (more : ExchangeTrace Step (pos.pre ++ pos.right :: pos.left :: pos.tail) target) :
      ExchangeTrace Step units target

/-- Interpret each witness without changing the checked positions or final comparison. -/
theorem ExchangeTrace.map {A B : List LinkedUnit → List LinkedUnit → Prop}
    (convert : ∀ {us vs}, A us vs → B us vs) {before after}
    (trace : ExchangeTrace A before after) : ExchangeTrace B before after := by
  induction trace with
  | done same => exact .done same
  | grouped step _ ih => exact .grouped (convert step) ih
  | adjacent pos step _ ih => exact .adjacent pos (convert step) ih

/-- Count a grouped exchange once. Positions refer to the schedule reached
by previous exchanges. The final comparison checks captured bindings too. -/
def replay {Step : List LinkedUnit → List LinkedUnit → Prop}
    (group : (us : List LinkedUnit) → (indices : ExchangeScript.Plan) →
      {first : Nat} → {rest : ExchangeScript.Plan} → indices.uncons = some (first, rest) → Option (Batch Step us indices))
    (pair : (pre : List LinkedUnit) → (a b : LinkedUnit) →
      Option (PLift (Step (pre ++ [a, b]) (pre ++ [b, a]))))
    (target units : List LinkedUnit) (indices : ExchangeScript.Plan) :
    Except ExchangeRefusal (Nat × PLift (ExchangeTrace Step units target)) :=
  match hit : indices.uncons with
  | none => do
    let some ⟨same⟩ := sameUnits? units target |
      throw ("move changes executable source order or captures" : ExchangeRefusal)
    return (0, ⟨.done same⟩)
  | some (index, rest) => do
    match group units indices hit with
    | some batch => do
      let (steps, ⟨more⟩) ← replay group pair target batch.out batch.remaining
      return (steps + 1, ⟨.grouped batch.step more⟩)
    | none => do
      let some pos := ExchangeScript.position? units index |
        throw ("exchange index outside linked schedule" : ExchangeRefusal)
      let some ⟨step⟩ := pair pos.pre pos.left pos.right |
        throw { reason := s!"move changes executable source order: cannot exchange units {pos.left.id} and {pos.right.id}"
                units := [pos.left.id, pos.right.id]
                exchange := some ⟨(pos.left.id, pos.right.id), Thunk.mk fun _ =>
                  ExchangeScript.requestedPairs ((pos.pre ++ pos.right :: pos.left :: pos.tail).map (·.id))
                    rest.toList⟩ }
      let next := pos.pre ++ pos.right :: pos.left :: pos.tail
      let (steps, ⟨more⟩) ← replay group pair target next rest
      return (steps + 1, ⟨.adjacent pos step more⟩)
termination_by indices.length
decreasing_by
  · exact batch.shorter
  · have := ExchangeScript.Plan.uncons_length hit
    omega

end CoreJS.ExactProjectedSwap

end
