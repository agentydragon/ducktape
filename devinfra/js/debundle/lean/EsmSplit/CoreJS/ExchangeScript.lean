module

public import EsmSplit.CoreJS.ProgramLink

@[expose] public section

/-! Positions in a linked schedule. Planning inspects only unit identities.
The checker that consumes a script still proves each exchange and compares
the final schedule, including captured bindings, with its requested target. -/

namespace CoreJS.ExchangeScript

/-- Insertion into the requested order. Each inversion contributes exactly
one adjacent exchange. Positions refer to the schedule after prior exchanges. -/
def exchanges (remaining : List Nat) (start : Nat) : List Nat → Option (List Nat)
  | [] => if remaining.isEmpty then some [] else none
  | id :: ids => do
    let width ← remaining.findIdx? (· == id)
    let more ← exchanges (remaining.erase id) (start + 1) ids
    return ((List.range width).reverse.map (start + ·)) ++ more

/-- Plan once on the active units. The indices are only a proposal:
each consumer proves its own swaps and checks the resulting target. -/
def scriptFor (before after : List LinkedUnit) : Option (List Nat) :=
  exchanges (before.map (·.id)) 0 (after.map (·.id))

private theorem perm_of_exchanges {xs ys steps : List Nat} {start : Nat}
    (hit : exchanges xs start ys = some steps) : xs.Perm ys := by
  induction ys generalizing xs start steps with
  | nil => cases xs <;> simp_all [exchanges]
  | cons y ys ih =>
    rw [exchanges] at hit
    obtain ⟨width, found, hit⟩ := Option.bind_eq_some_iff.mp hit
    obtain ⟨more, next, _⟩ := Option.bind_eq_some_iff.mp hit
    obtain ⟨lt, eq, _⟩ := List.findIdx?_eq_some_iff_getElem.mp found
    have mem : y ∈ xs := beq_iff_eq.mp eq ▸ List.getElem_mem lt
    exact (List.perm_cons_erase mem).trans (.cons y (ih next))

private theorem unchanged (xs : List Nat) (start : Nat) : exchanges xs start xs = some [] := by
  induction xs generalizing start with
  | nil => rfl
  | cons x xs ih => simp [exchanges, List.findIdx?_cons, ih]

/-- A shared tail contributes no positions. A successful insertion must
find every requested occurrence in the prefix, even with repeated IDs,
because the two prefixes have the same multiplicities. -/
theorem exchanges_append (xs ys tail : List Nat) (start : Nat) :
    exchanges (xs ++ tail) start (ys ++ tail) = exchanges xs start ys := by
  by_cases perm : xs.Perm ys
  · induction ys generalizing xs start with
    | nil =>
      have empty : xs = [] := List.eq_nil_of_length_eq_zero perm.length_eq
      subst xs
      simpa [exchanges] using unchanged tail start
    | cons y ys ih =>
      have mem : y ∈ xs := perm.mem_iff.mpr (by simp)
      have rest := ((List.perm_cons_erase mem).symm.trans perm).cons_inv
      have idx : (xs ++ tail).findIdx? (· == y) = xs.findIdx? (· == y) := by
        rw [List.findIdx?_append]
        cases found : xs.findIdx? (· == y) with
        | some => rfl
        | none => simpa using List.findIdx?_eq_none_iff.mp found y mem
      rw [List.cons_append, exchanges, exchanges, idx, List.erase_append_left tail mem, ih _ _ rest]
  · cases left : exchanges (xs ++ tail) start (ys ++ tail) with
    | some => exact (perm ((List.perm_append_right_iff tail).mp (perm_of_exchanges left))).elim
    | none =>
      cases right : exchanges xs start ys with
      | some => exact (perm (perm_of_exchanges right)).elim
      | none => rfl

theorem scriptFor_take {us vs : List LinkedUnit} (cut : Nat)
    (same : (us.drop cut).map LinkedUnit.id = (vs.drop cut).map LinkedUnit.id) :
    scriptFor (us.take cut) (vs.take cut) = scriptFor us vs := by
  unfold scriptFor
  rw [← exchanges_append _ _ ((us.drop cut).map LinkedUnit.id), ← List.map_append,
    List.take_append_drop, same, ← List.map_append, List.take_append_drop]

/-- The adjacent pair at a position in the current schedule. -/
structure Position (units : List LinkedUnit) where
  pre : List LinkedUnit
  left : LinkedUnit
  right : LinkedUnit
  tail : List LinkedUnit
  split : units = pre ++ left :: right :: tail

def position? (units : List LinkedUnit) (index : Nat) : Option (Position units) :=
  match rest : units.drop index with
  | a :: b :: tail => some ⟨units.take index, a, b, tail, by
      rw [← rest, List.take_append_drop]⟩
  | _ => none

/-- Replay every proposed exchange against its current prefix, recording
refused pairs in order. Even a refused pair swaps for the next diagnostic.
An invalid position discards the inventory. This supplies no schedule proof. -/
def diagnoseWith (accepts : List LinkedUnit → LinkedUnit → LinkedUnit → Bool)
    (before : List LinkedUnit) (script : List Nat) : Option (Nat × Array (Nat × Nat)) := do
  let mut current := before.toArray
  let mut failures := #[]
  for index in script do
    let a ← current[index]?
    let b ← current[index + 1]?
    let pre := (current.extract 0 index).toList
    if !accepts pre a b then
      failures := failures.push (a.id, b.id)
    current := (current.set! index b).set! (index + 1) a
  return (script.length, failures)

end CoreJS.ExchangeScript

end
