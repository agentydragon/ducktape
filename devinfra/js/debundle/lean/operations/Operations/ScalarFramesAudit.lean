module

public import Operations.LexicalExchange
public import Operations.ScalarFrames

public section

namespace EsmSplit.Approaches.Operations.ScalarFrames.Write

open CoreJS CoreJS.LinkedBehavior

variable {w : World} {a b : LinkedUnit}

/-- Recover the old two-level result only for the remaining layout audits. -/
theorem evalStep (x : Write a) (w : World) (n : Nat) (s : State w) :
    runUnits n [a] s = if n < 2 then .fuel else .ok () {s.assign x.cell x.value with region := 0} := by
  obtain ⟨id, stmt, env⟩ := a
  obtain ⟨kind, name, e, shape, lex, bound, lit⟩ := x.resolved
  change stmt = _ at shape
  subst stmt
  match n with
  | 0 | 1 => cases kind <;> first | contradiction | rfl
  | k + 2 =>
    rw [runUnits_cons_apply, LexicalExchange.write ⟨x.cell, bound, .literal x.value lit⟩ lex rfl k]
    rfl

theorem evaluatorFrame (x : Write a) {fuel : Nat} {s t : State w}
    (hit : runUnits fuel [a] s = .ok () t)
    (c : Addr) (other : c ≠ x.cell) : t.cellAt c = s.cellAt c :=
  x.frame ((x.evalStep w fuel s).symm.trans hit) c other

private theorem literalStep {u : LinkedUnit} (row : MachineExchange.Write u) :
    ∃ step : LexicalExchange.Step u, step.dest = row.cell ∧ step.reads = [] := by
  obtain ⟨id, stmt, env⟩ := u
  obtain ⟨kind, x, e, shape, lex, bound, lit⟩ := row.resolved
  change stmt = _ at shape
  subst stmt
  exact ⟨LexicalExchange.ofWrite ⟨row.cell, bound, .literal row.value lit⟩ lex, rfl, rfl⟩

theorem evaluator (x : Write a) (y : Write b) (distinct : x.cell ≠ y.cell)
    (fuel : Nat) (s : State w) : runUnits fuel [a,b] s = runUnits fuel [b,a] s := by
  obtain ⟨l, ld, lr⟩ := literalStep x
  obtain ⟨r, rd, rr⟩ := literalStep y
  apply LexicalExchange.commute l r (by simp [ld, rd, lr, rr, distinct]) fuel s <;>
    simpa only [lr, rr] using LexicalExchange.live_nil s

end EsmSplit.Approaches.Operations.ScalarFrames.Write

end
