module

public import Operations.Schedule.Index

public section

namespace EsmSplit.Approaches.Operations.EarlierMove

open ScheduleFrontier

/-- Target slot of source slot `i` when `moved` jumps left to `lo`. -/
def destination (lo moved i : Nat) :=
  if i = moved then lo else if lo ≤ i ∧ i < moved then i+1 else i

structure Shape (rank : Nat → Nat) (size : Nat) where
  lo : Nat
  moved : Nat
  nonempty : lo < moved
  bound : moved < size
  atRank : ∀ i, i < size → rank i = destination lo moved i + 1

theorem Shape.inversion (h : Shape rank size) {i j} (lt : i < j) (hj : j < size) :
    rank j < rank i ↔ j = h.moved ∧ h.lo ≤ i := by
  rw [h.atRank i (Nat.lt_trans lt hj), h.atRank j hj]
  have := h.nonempty
  unfold destination
  repeat' split
  all_goals omega

theorem Shape.predecessor (h : Shape rank size) {edge : Nat → Nat → Prop}
    (ordered : ∀ i j, i < j → rank i ≤ rank j → edge i j)
    {i j} (lt : i < j) (hj : j < size) (kept : ¬(j = h.moved ∧ h.lo ≤ i)) : edge i j :=
  ordered i j lt (Nat.le_of_not_gt (fun inv => kept ((h.inversion lt hj).mp inv)))

/-- On the checked occurrence tables, the moved row really lands at `lo`.
This identifies the original occurrence even when keys are sparse. -/
theorem Shape.movedKey {x : ScheduleIndex} {f} (h : Shape x.rank x.sourceKeys.size)
    (ok : x.validate f = true) :
    ScheduleIndex.slot x.targetKeys h.lo = ScheduleIndex.slot x.sourceKeys h.moved := by
  have atMove := h.atRank h.moved h.bound
  simp [ScheduleIndex.rank, destination] at atMove
  simpa only [atMove] using ((ScheduleIndex.checked ok).1.forward _ h.bound).2.2

/-- Find the first mismatch in the forward table. The inverse table identifies
the source slot that arrived there. Inspect only the remaining ranks. -/
private def seek (x : ScheduleIndex) (i : Nat) (remaining : Nat)
    (total : i + remaining = x.sourceKeys.size)
    (fixed : ∀ j, j < i → x.rank j = j+1) : Option (Shape x.rank x.sourceKeys.size) :=
  match remaining with
  | 0 => none
  | k+1 =>
    if same : x.rank i = i+1 then
      seek x (i+1) k (by omega) (by
        intro j hj
        by_cases eq : j = i
        · exact eq ▸ same
        · exact fixed _ (by omega))
    else
      let moved := ScheduleIndex.slot x.inverse i
      if bounds : i < moved ∧ moved < x.sourceKeys.size then
        if tail : (List.range (k+1)).all (fun d =>
            decide (x.rank (i+d) = destination i moved (i+d) + 1)) then
          some ⟨i, moved, bounds.1, bounds.2, by
            intro j hj
            by_cases pre : j < i
            · rw [fixed j pre]
              simp [destination, show j ≠ moved by omega, Nat.not_le_of_gt pre]
            · have off : j-i ∈ List.range (k+1) := List.mem_range.mpr (by omega)
              have atSlot := of_decide_eq_true (List.all_eq_true.mp tail (j-i) off)
              simpa only [show i+(j-i) = j by omega] using atSlot⟩
        else none
      else none

/-- Consume the caller's successful validation. No key classification, effect
lookup, or frontier scan is rerun. The identity permutation has no move. -/
def check? (x : ScheduleIndex) {effect} (_ : x.validate effect = true) :
    Option (Shape x.rank x.sourceKeys.size) :=
  seek x 0 x.sourceKeys.size (by omega) (by intro j hj; omega)

end EsmSplit.Approaches.Operations.EarlierMove
end
