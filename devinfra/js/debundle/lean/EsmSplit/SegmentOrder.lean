module

public import EsmSplit.LocationOrder

@[expose] public section

namespace EsmSplit.SegmentOrder

variable {α : Type} (rank : α → Nat)
variable {β : Type} (run : List α → β)
variable (consEq : ∀ x {a b}, run a = run b → run (x :: a) = run (x :: b))
variable (blocked : α → α → Prop)
variable (swap : ∀ a b, ¬ blocked a b → ∀ tail, run (a :: b :: tail) = run (b :: a :: tail))

include consEq swap

private theorem pull (x : α) (tail : List α) : ∀ (pre : List α),
    (∀ y ∈ pre, ¬ blocked y x) → run (pre ++ x :: tail) = run (x :: (pre ++ tail))
  | [], _ => rfl
  | y :: ys, ok =>
    (consEq y (pull x tail ys fun z hz => ok z (List.mem_cons_of_mem _ hz))).trans
      (swap y x (ok _ (List.mem_cons_self ..)) _)

/-- No swaps are stored or replayed. In the proof, the next target row can
pass every preceding source row: a blocked inversion contradicts its rank. -/
theorem reorder (src dst : List α) (perm : src.Perm dst)
    (order : src.Pairwise (fun a b => blocked a b → rank a < rank b))
    (target : dst.Pairwise (fun a b => rank a < rank b)) : run src = run dst := by
  induction dst generalizing src with
  | nil =>
    rw [List.Perm.nil_eq perm.symm]
  | cons x xs ih =>
    obtain ⟨pre, tail, rfl⟩ := List.append_of_mem (perm.symm.subset (List.mem_cons_self ..))
    have more := (List.perm_middle.symm.trans perm).cons_inv
    have target' := List.pairwise_cons.mp target
    have crossed := (List.pairwise_append.mp order).2.2
    have sub : (pre ++ tail).Sublist (pre ++ x :: tail) :=
      (List.Sublist.refl pre).append ((List.Sublist.refl tail).cons x)
    refine (pull run consEq blocked swap x tail pre ?_).trans (consEq x (ih _ more (order.sublist sub) target'.2))
    intro y hy conflict
    exact Nat.lt_asymm (crossed y hy x (List.mem_cons_self ..) conflict)
      (target'.1 y (more.subset (List.mem_append_left _ hy)))

end EsmSplit.SegmentOrder
end
