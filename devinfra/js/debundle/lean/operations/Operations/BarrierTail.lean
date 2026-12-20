module

public import Operations.Projected.Schedule

public section

namespace EsmSplit.Approaches.Operations.BarrierTail

open CoreJS ProjectedSchedule ScheduleFrontier SemanticCut

/-- Stop transporting facts once every potentially moving row has run.
A barrier after that prefix need not have a normal execution or a budget. -/
def cuts {p : Plan} {row : Nat → LinkedUnit} {run : List LinkedUnit → M w Unit} {s : State w}
    (n : Nat) (tail : ∀ i, n ≤ i → p.effect i = none)
    (conflict : ∀ i j, i < j → ¬Independent (p.effect i) (p.effect j) → p.edge i j)
    (P : (Nat → Prop) → State w → Prop) (start : P (fun _ => False) s)
    (step : ∀ x, x < n → ∀ E t u, Enabled p.edge E x → P E t →
      run [row x] t = .ok () u → P (add E x) u)
    (swap : ∀ i j, i < n → j < n → p.rank j < p.rank i → Independent (p.effect i) (p.effect j) →
      ∀ E t, Enabled p.edge E i → Enabled p.edge E j → P E t →
        run [row i,row j] t = run [row j,row i] t) : Cuts p row run s where
  I := fun E t => (∀ i, i < n → E i) ∨ P E t
  initial := .inr start
  step := by
    intro x _ E t u en live hit
    rcases live with done | active
    · exact .inl (fun i hi => .inl (done i hi))
    · by_cases hx : x < n
      · exact .inr (step x hx E t u en active hit)
      · refine .inl fun i hi => .inl (en.2 i (conflict i x (by omega) ?_))
        rintro ⟨_,_,_,hb,_⟩
        rw [tail x (by omega)] at hb
        contradiction
  pair := by
    intro i _ j _ inv ind E t ei ej live
    obtain ⟨a,b,ha,hb,_⟩ := id ind
    have hi : i < n := by
      apply Nat.lt_of_not_ge
      intro hn
      rw [tail i hn] at ha
      contradiction
    have hj : j < n := by
      apply Nat.lt_of_not_ge
      intro hn
      rw [tail j hn] at hb
      contradiction
    exact live.elim (fun done => (ei.1 (done i hi)).elim)
      (fun active => swap i j hi hj inv ind E t ei ej active)

end EsmSplit.Approaches.Operations.BarrierTail

end
