module

public import Operations.Graph

public section

namespace EsmSplit.Approaches.Operations.BatchSelection

/-- Label the two inputs before selection. The retry remains a function. -/
def tagged (first : Except Refusal GraphState) (retry : Unit → Option (Except Refusal GraphState))
    (combine : Refusal → Refusal → Refusal) : Except Refusal (Bool × GraphState) :=
  preferRequests (fun p => p.2.layout.strength) combine (first.map (false, ·))
    fun u => (retry u).map (·.map (true, ·))

variable {s : GraphState} {existing : List String} {moves : List MoveOperation}
  {rows : List (String × List String)} {order : BatchOrder}

/-- A proof-only view of the actual offers; no second invocation of the planner. -/
def Picked (s : GraphState) (existing : List String) (moves : List MoveOperation)
    (rows : List (String × List String)) (order : BatchOrder) (result : Except Refusal (Bool × GraphState)) : Prop :=
  ∃ first retry combine, s.BatchOffers existing moves rows order first retry combine ∧
    tagged first retry combine = result

theorem erase {result} (picked : Picked s existing moves rows order result) :
    result.map Prod.snd = s.apply (.batch moves rows order) existing := by
  obtain ⟨first, retry, combine, offers, rfl⟩ := picked
  rw [offers.apply_eq]
  exact preferRequests_erase (fun x : GraphState => x.layout.strength) combine first retry

theorem refused_iff {why} :
    Picked s existing moves rows order (.error why) ↔ s.apply (.batch moves rows order) existing = .error why := by
  constructor
  · intro picked
    exact (erase picked).symm
  · intro refused
    obtain ⟨first, retry, combine, offers⟩ := s.batchOffers existing moves rows order
    have picked : Picked s existing moves rows order (tagged first retry combine) :=
      ⟨_, _, _, offers, rfl⟩
    have eq := (erase picked).trans refused
    refine ⟨_, _, _, offers, ?_⟩
    cases h : tagged first retry combine with
    | error e => simpa [h, Except.map] using eq
    | ok => simp [h, Except.map] at eq

/-- An inspected plain all-outcomes success identifies the winner, even
if a hypothetical retained candidate would have been indistinguishable. -/
theorem plain_full {attempt}
    (seen : s.inspectBatch existing moves rows order false = .ok attempt)
    (full : attempt.resume.get = .ok .allOutcomes) :
    ∃ next, Picked s existing moves rows order (.ok (false, next)) ∧
      s.apply (.batch moves rows order) existing = .ok next ∧
      next.parts = attempt.parts ∧ next.layout.strength = .allOutcomes := by
  obtain ⟨first, retry, combine, offers⟩ := s.batchOffers existing moves rows order
  obtain ⟨next, rfl, parts, strength⟩ := offers.plain seen full
  have picked : Picked s existing moves rows order (.ok (false, next)) := by
    refine ⟨_, _, _, offers, ?_⟩
    unfold tagged
    exact preferRequests_full (rank := fun p : Bool × GraphState => p.2.layout.strength)
      (x := (false, next)) strength
  exact ⟨next, picked, (erase picked).symm, parts, strength⟩

end EsmSplit.Approaches.Operations.BatchSelection

end
