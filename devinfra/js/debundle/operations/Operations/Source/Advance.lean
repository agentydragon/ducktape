module

public import Operations.Arithmetic.Advance
public import Operations.Arithmetic.Frame

public section

namespace EsmSplit.Approaches.Operations.ArithmeticAdvance

open CoreJS CoreJS.LinkedBehavior ArithmeticPlacement ScheduleFrontier SemanticCut ArithmeticCuts

@[expose] def traceOf (before : Nat → Probe) (row : Nat → LinkedUnit) : Trace :=
  ⟨before, row⟩

/-- Check budgets along the source once. Their next states supply the reference
trace; applying this theorem does not evaluate a row at the reordered cut. -/
theorem sourceAdvance {before : Nat → Probe} {row : Nat → LinkedUnit} {n x : Nat}
    (budgets : ∀ i, i < n → Budget (before i) [row i])
    (next : ∀ i (hi : i < n), (budgets i hi).next = before (i+1)) (hx : x < n)
    (cov : Covers (traceOf before row) f) (en : Enabled (edge r f) E x) :
    ArithmeticPrefix.Step (Invariant (traceOf before row) r f) E x (row x) := by
  apply advance cov en
  · apply source
    intro i hi c outside
    let b := budgets i (Nat.lt_trans hi hx)
    obtain ⟨p⟩ := ArithmeticFrame.replay b (before i) (fun _ _ => rfl)
    change (before (i+1)).cellAt c = (before i).cellAt c
    rw [← next i (Nat.lt_trans hi hx)]
    change b.next.cellAt c = _
    rw [p.reference.trans p.result.symm]
    exact p.unchanged c outside
  · intro s agreement
    let b := budgets x hx
    obtain ⟨p⟩ := ArithmeticFrame.replay b s agreement
    refine ⟨p.budget, ?_, p.unchanged⟩
    intro c hc
    change p.budget.next.cellAt c = (before (x+1)).cellAt c
    rw [← next x hx]
    exact p.written c hc

end EsmSplit.Approaches.Operations.ArithmeticAdvance
end
