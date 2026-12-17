module

public import EsmSplit.LocationOrder
public import Std.Data.HashMap.Lemmas

@[expose] public section

namespace EsmSplit.SegmentOrder

variable {α κ : Type} [BEq κ] [Hashable κ] [LawfulBEq κ] [LawfulHashable κ]
variable (key : α → κ) (rank : α → Nat)

/-- Keep the next allowable target position for each resolved write location. -/
def inOrder (bounds : Std.HashMap κ Nat) : List α → Bool
  | [] => true
  | a :: tail => decide (bounds[key a]?.getD 0 ≤ rank a) &&
      inOrder (bounds.insert (key a) (rank a + 1)) tail

theorem inOrder_sound {xs : List α} {bounds : Std.HashMap κ Nat}
    (ok : inOrder key rank bounds xs = true) :
    (∀ a ∈ xs, bounds[key a]?.getD 0 ≤ rank a) ∧
    xs.Pairwise (fun a b => key a = key b → rank a < rank b) := by
  induction xs generalizing bounds with
  | nil => simp
  | cons a xs ih =>
    simp only [inOrder, Bool.and_eq_true, decide_eq_true_eq] at ok
    obtain ⟨head, rest⟩ := ok
    obtain ⟨tail, pairs⟩ := ih rest
    have atTail (b) (hb : b ∈ xs) := tail b hb
    simp only [Std.HashMap.getElem?_insert] at atTail
    refine ⟨List.forall_mem_cons.mpr ⟨head, ?_⟩, List.pairwise_cons.mpr ⟨?_, pairs⟩⟩
    · intro b hb
      by_cases eq : key a = key b
      · have h := atTail b hb
        rw [eq] at h head
        simp at h
        omega
      · simpa [eq, beq_false_of_ne eq] using atTail b hb
    · intro b hb eq
      have h := atTail b hb
      simp [eq] at h
      omega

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
