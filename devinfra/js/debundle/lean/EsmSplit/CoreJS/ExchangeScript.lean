module

public import EsmSplit.CoreJS.ProgramLink

@[expose] public section

/-! Positions in a linked schedule. Planning inspects only unit identities.
The checker that consumes a script still proves each exchange and compares
the final schedule, including captured bindings, with its requested target. -/

namespace CoreJS.ExchangeScript

/-- Each nonempty insertion stores its lowest index and the distance to
its highest. Supplied indices can be replayed directly, in any order. -/
inductive Plan where
  | ofList (indices : List Nat)
  | run (start extra : Nat) (tail : Plan)

namespace Plan

def prepend (start : Nat) : Nat → Plan → Plan
  | 0, tail => tail
  | extra + 1, tail => .run start extra tail

/-- Expose just the next exchange, sharing the remaining insertions. -/
def uncons : Plan → Option (Nat × Plan)
  | .ofList [] => none
  | .ofList (i :: is) => some (i, .ofList is)
  | .run start extra tail => some (start + extra, prepend start extra tail)

def take : Nat → Plan → List Nat
  | 0, _ => []
  | n + 1, p => match p.uncons with
    | none => []
    | some (i, rest) => i :: rest.take n

def drop : Nat → Plan → Plan
  | 0, p => p
  | n + 1, p => match p.uncons with
    | none => p
    | some (_, rest) => rest.drop n

/-- Count exchanges without visiting individual generated positions. -/
def length : Plan → Nat
  | .ofList indices => indices.length
  | .run _ extra tail => extra + 1 + tail.length

def toList : Plan → List Nat
  | .ofList indices => indices
  | .run start extra tail => ((List.range (extra + 1)).reverse.map (start + ·)) ++ tail.toList

theorem toList_prepend (start width : Nat) (tail : Plan) :
    (prepend start width tail).toList = (List.range width).reverse.map (start + ·) ++ tail.toList := by
  cases width <;> simp [prepend, toList]

theorem toList_uncons (p : Plan) :
    p.toList = match p.uncons with
      | none => []
      | some (i, rest) => i :: rest.toList := by
  cases p with
  | ofList indices => cases indices <;> rfl
  | run start extra tail => simp [uncons, toList, List.range_succ, toList_prepend]

theorem length_toList (p : Plan) : p.toList.length = p.length := by
  induction p <;> simp_all [toList, length]

theorem uncons_length {p rest : Plan} {i : Nat} (h : p.uncons = some (i, rest)) :
    rest.length + 1 = p.length := by
  rw [← length_toList p, toList_uncons p, h]
  simp [length_toList]

theorem toList_take (n : Nat) (p : Plan) : p.take n = p.toList.take n := by
  induction n generalizing p with
  | zero => simp [take]
  | succ n ih =>
    rw [take, toList_uncons p]
    cases p.uncons <;> simp [ih]

theorem toList_drop (n : Nat) (p : Plan) : (p.drop n).toList = p.toList.drop n := by
  induction n generalizing p with
  | zero => simp [drop]
  | succ n ih =>
    rw [drop, toList_uncons p]
    cases h : p.uncons with
    | none => simpa [h] using toList_uncons p
    | some pair => simp [ih]

theorem length_drop (n : Nat) (p : Plan) : (p.drop n).length = p.length - n := by
  rw [← length_toList, toList_drop, List.length_drop, length_toList]

end Plan

/-- Validate all ID occurrences before replay. The first remaining match
gives the width of one descending run, with no run for an unmoved unit. -/
def insertions (remaining : List Nat) (start : Nat) : List Nat → Option Plan
  | [] => if remaining.isEmpty then some (.ofList []) else none
  | id :: ids => do
    let width ← remaining.findIdx? (· == id)
    let more ← insertions (remaining.erase id) (start + 1) ids
    return Plan.prepend start width more

def exchanges (remaining : List Nat) (start : Nat) (ids : List Nat) : Option (List Nat) :=
  (insertions remaining start ids).map Plan.toList

theorem exchanges_nil (remaining : List Nat) (start : Nat) :
    exchanges remaining start [] = if remaining.isEmpty then some [] else none := by
  cases remaining <;> rfl

/-- Expanding an insertion gives the original adjacent exchanges in order. -/
theorem exchanges_cons (remaining : List Nat) (start id : Nat) (ids : List Nat) :
    exchanges remaining start (id :: ids) = (do
      let width ← remaining.findIdx? (· == id)
      let more ← exchanges (remaining.erase id) (start + 1) ids
      return ((List.range width).reverse.map (start + ·)) ++ more) := by
  unfold exchanges
  rw [insertions]
  cases remaining.findIdx? (· == id) <;>
    cases insertions (remaining.erase id) (start + 1) ids <;> simp [Plan.toList_prepend]

/-- Each consumer proves its own swaps and checks the resulting target. -/
def planFor (before after : List LinkedUnit) : Option Plan :=
  insertions (before.map (·.id)) 0 (after.map (·.id))

def scriptFor (before after : List LinkedUnit) : Option (List Nat) :=
  exchanges (before.map (·.id)) 0 (after.map (·.id))

theorem planFor_toList (us vs : List LinkedUnit) :
    (planFor us vs).map Plan.toList = scriptFor us vs := rfl

private theorem perm_of_insertions {xs ys : List Nat} {steps : Plan} {start : Nat}
    (hit : insertions xs start ys = some steps) : xs.Perm ys := by
  induction ys generalizing xs start steps with
  | nil => cases xs <;> simp_all [insertions]
  | cons y ys ih =>
    rw [insertions] at hit
    obtain ⟨width, found, hit⟩ := Option.bind_eq_some_iff.mp hit
    obtain ⟨more, next, _⟩ := Option.bind_eq_some_iff.mp hit
    obtain ⟨lt, eq, _⟩ := List.findIdx?_eq_some_iff_getElem.mp found
    have mem : y ∈ xs := beq_iff_eq.mp eq ▸ List.getElem_mem lt
    exact (List.perm_cons_erase mem).trans (.cons y (ih next))

private theorem unchanged (xs : List Nat) (start : Nat) : insertions xs start xs = some (.ofList []) := by
  induction xs generalizing start with
  | nil => rfl
  | cons x xs ih => simp [insertions, List.findIdx?_cons, ih, Plan.prepend]

/-- A shared tail contributes no positions. A successful insertion must
find every requested occurrence in the prefix, even with repeated IDs,
because the two prefixes have the same multiplicities. -/
theorem insertions_append (xs ys tail : List Nat) (start : Nat) :
    insertions (xs ++ tail) start (ys ++ tail) = insertions xs start ys := by
  by_cases perm : xs.Perm ys
  · induction ys generalizing xs start with
    | nil =>
      have empty : xs = [] := List.eq_nil_of_length_eq_zero perm.length_eq
      subst xs
      simpa [insertions] using unchanged tail start
    | cons y ys ih =>
      have mem : y ∈ xs := perm.mem_iff.mpr (by simp)
      have rest := ((List.perm_cons_erase mem).symm.trans perm).cons_inv
      have idx : (xs ++ tail).findIdx? (· == y) = xs.findIdx? (· == y) := by
        rw [List.findIdx?_append]
        cases found : xs.findIdx? (· == y) with
        | some => rfl
        | none => simpa using List.findIdx?_eq_none_iff.mp found y mem
      rw [List.cons_append, insertions, insertions, idx, List.erase_append_left tail mem, ih _ _ rest]
  · cases left : insertions (xs ++ tail) start (ys ++ tail) with
    | some => exact (perm ((List.perm_append_right_iff tail).mp (perm_of_insertions left))).elim
    | none =>
      cases right : insertions xs start ys with
      | some => exact (perm (perm_of_insertions right)).elim
      | none => rfl

theorem exchanges_append (xs ys tail : List Nat) (start : Nat) :
    exchanges (xs ++ tail) start (ys ++ tail) = exchanges xs start ys := by
  simp only [exchanges, insertions_append]

theorem planFor_take {us vs : List LinkedUnit} (cut : Nat)
    (same : (us.drop cut).map LinkedUnit.id = (vs.drop cut).map LinkedUnit.id) :
    planFor (us.take cut) (vs.take cut) = planFor us vs := by
  unfold planFor
  rw [← insertions_append _ _ ((us.drop cut).map LinkedUnit.id), ← List.map_append,
    List.take_append_drop, same, ← List.map_append, List.take_append_drop]

theorem scriptFor_take {us vs : List LinkedUnit} (cut : Nat)
    (same : (us.drop cut).map LinkedUnit.id = (vs.drop cut).map LinkedUnit.id) :
    scriptFor (us.take cut) (vs.take cut) = scriptFor us vs := by
  rw [← planFor_toList, ← planFor_toList, planFor_take cut same]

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
