module

public import Operations.Common.Validator

public section

namespace EsmSplit.Approaches.Operations.LiteralView

open CoreJS CoreJS.LinkedBehavior ScalarSchedule CommonValidator

private inductive Kind where
  | literal | idle | other
deriving BEq

private def kind (u : LinkedUnit) : Kind :=
  if u.stmt.inert then .idle
  else if (ScalarFrames.Write.check? u).isSome then .literal else .other

/-- Target slots are visited in target order. Every nonliteral is a separator:
all earlier slots must be smaller; all later ones must be larger. No cell
keys or frontier verdict enter this choice of proof. -/
def eligible (literal : Nat → Bool) (floor high : Nat) : List Nat → Bool
  | [] => true
  | i :: rest =>
    if i < floor then false
    else if literal i then eligible literal floor (max high (i+1)) rest
    else if i < high then false
    else eligible literal (i+1) (i+1) rest

/-- The preselection never bypasses a literal proof because of a fixed
opaque prefix: in a target list only an inverted pair needs two literals.
Apply also to the list with its inert slots removed. -/
theorem eligible_of_pairwise {lit : Nat → Bool} {xs : List Nat}
    (order : xs.Pairwise (fun i j => i < j ∨ (lit i = true ∧ lit j = true))) :
    eligible lit 0 0 xs = true := by
  suffices go : ∀ (floor high : Nat), (∀ j ∈ xs, floor ≤ j) →
      (∀ j ∈ xs, lit j = false → high ≤ j) → eligible lit floor high xs = true by
    exact go 0 0 (by intros; omega) (by intros; omega)
  induction xs with
  | nil => intros; rfl
  | cons i xs ih =>
    obtain ⟨before,rest⟩ := List.pairwise_cons.mp order
    intro floor high lower upper
    have hi := lower i List.mem_cons_self
    simp only [eligible, ite_eq_right (Nat.not_lt.mpr hi)]
    cases mark : lit i with
    | true =>
      simp only [ite_true]
      apply ih rest _ _ (fun j hj => lower j (List.mem_cons_of_mem _ hj))
      intro j hj nonlit
      have lt := (before j hj).resolve_right (fun h => by simp [nonlit] at h)
      have bound := upper j (List.mem_cons_of_mem _ hj) nonlit
      omega
    | false =>
      have safe := upper i List.mem_cons_self mark
      simp only [Bool.false_eq_true, ite_false, ite_eq_right (Nat.not_lt.mpr safe)]
      have lt (j) (hj : j ∈ xs) := (before j hj).resolve_right (fun h => by simp [mark] at h)
      exact ih rest _ _ (fun j hj => lt j hj) (fun j hj _ => lt j hj)

/-- Classify by source slot, including when the occurrence IDs are sparse.
Build a guarded summary only if both literal views are ineligible. -/
def choose {p q : Program} {pair : CheckedProbePair p q} (prepared : PreparedSlots pair)
    (guarded : Unit → Except String (Summary pair)) : Except String (View pair) := do
  let x := prepared.index
  let kinds := x.sourceKeys.map (kind ∘ prepared.rows.lookup)
  let tag := fun i : Nat => kinds[i]?.getD .other
  let lit := fun i => tag i == .literal
  if eligible lit 0 0 x.target then return .literal .full
  if eligible lit 0 0 (x.target.filter fun i => tag i != .idle) then return .literal .mixed
  return .guarded (← guarded ())

end EsmSplit.Approaches.Operations.LiteralView

end
