module

public import Operations.Schedule.Frontier

public section

namespace ScheduleFrontier

/-- The IDs of known writers of a cell, in execution order. -/
def writersOf (effect : Nat → Effect) (cell : Nat) (ids : List Nat) : List Nat :=
  ids.filter fun i => match effect i with
    | some a => decide (cell ∈ a.writes)
    | none => false

/-- Use the public exchange rule across a module boundary. Even when
unrelated actions move, the writes to each cell stay in order. -/
theorem writerOrder {effect : Nat → Effect} {rank : Nat → Nat} {source target : List Nat}
    (ok : validate effect rank source target = true) (cell : Nat) :
    writersOf effect cell target = writersOf effect cell source := by
  apply transfer (P := fun ids => writersOf effect cell ids = writersOf effect cell source) ok _ rfl
  intro pre i j tail _ independent current
  obtain ⟨a, b, hi, hj, _, writes⟩ := independent
  refine Eq.trans ?_ current
  by_cases h : cell ∈ b.writes
  · simp [writersOf, hi, hj, h, (writes cell h).2]
  · by_cases hw : cell ∈ a.writes <;> simp [writersOf, hi, hj, h, hw]

end ScheduleFrontier

end
