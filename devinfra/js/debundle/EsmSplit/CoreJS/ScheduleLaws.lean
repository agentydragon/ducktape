module

public import EsmSplit.CoreJS.Equivalence.UnitAgreement

public section

namespace CoreJS.ScheduleLaws

variable {w : World} (run : List LinkedUnit → M w Unit) (step : LinkedUnit → M w Flow)
    (cons : ∀ u us, run (u :: us) = (step u >>= fun _ => run us))

include cons

/-- A successful step returns to the root. At that root an idle step leaves
the state alone, so filtering idle rows keeps every ending and stop. -/
theorem filterIdle (idle : LinkedUnit → Bool)
    (skip : ∀ u, idle u = true → ∀ s : State w, s.region = 0 → step u s = .ok .normal s)
    (rooted : ∀ u (s : State w) {flow t}, s.region = 0 → step u s = .ok flow t → t.region = 0)
    (units : List LinkedUnit) (s : State w) (root : s.region = 0) :
    run units s = run (units.filter fun u => !idle u) s := by
  induction units generalizing s with
  | nil => rfl
  | cons u us ih =>
    cases h : idle u with
    | true =>
      simp only [List.filter_cons, h, Bool.not_true, Bool.false_eq_true, ↓reduceIte,
        cons, M.bind_apply, skip u h s root]
      exact ih s root
    | false =>
      simp only [List.filter_cons, h, Bool.not_false, ↓reduceIte, cons, M.bind_apply]
      cases ran : step u s with
      | ok flow t => exact ih t (rooted u s root ran)
      | _ => rfl

/-- Only the corresponding rows in these schedules need equal steps. -/
theorem sameRows {us vs : List LinkedUnit} (same : SameUnits us vs)
    (equal : ∀ p ∈ us.zip vs, SameUnit p.1 p.2 → step p.1 = step p.2) :
    run us = run vs := by
  induction same with
  | nil => rfl
  | @cons u v us vs matched _ ih =>
    simp only [List.zip_cons_cons, List.forall_mem_cons] at equal
    rw [cons u us, cons v vs, equal.1 matched, ih equal.2]

end CoreJS.ScheduleLaws

end
