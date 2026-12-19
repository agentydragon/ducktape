module

public import Operations.Graph

public section

namespace EsmSplit.Approaches.Operations.BatchSelection

variable {s : GraphState} {existing : List String} {moves : List MoveOperation}
  {rows : List (String × List String)} {order : BatchOrder}

/-- The graph application underlying the outer selector's tagged receipt. -/
def Picked (s : GraphState) (existing : List String) (moves : List MoveOperation)
    (rows : List (String × List String)) (order : BatchOrder) (result : Except Refusal (Bool × GraphState)) : Prop :=
  (s.apply (.batch moves rows order) existing).map (false, ·) = result

theorem erase {result} (picked : Picked s existing moves rows order result) :
    result.map Prod.snd = s.apply (.batch moves rows order) existing := by
  unfold Picked at picked
  rw [← picked]
  cases s.apply (.batch moves rows order) existing <;> rfl

theorem plain_full {attempt}
    (seen : s.inspectBatch existing moves rows order false = .ok attempt)
    (full : attempt.resume.get = .ok .allOutcomes) :
    ∃ next, Picked s existing moves rows order (.ok (false, next)) ∧
      s.apply (.batch moves rows order) existing = .ok next ∧
      next.parts = attempt.parts ∧ next.layout.strength = .allOutcomes := by
  obtain ⟨next, applied, parts, level⟩ := GraphState.applyBatch_inspected seen full
  exact ⟨next, by simp [Picked, applied, Except.map], applied, parts, level⟩

end EsmSplit.Approaches.Operations.BatchSelection

end
