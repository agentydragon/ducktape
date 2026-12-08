module

public import EsmSplit.CoreJS.Scope

@[expose] public section

/-!
# CoreJS: generic laws for executing linked schedules

A schedule is a list of linked units. This module describes each unit's
successful step and the laws that depend only on that schedule, not on the
locality or commutation proof used to justify a reorder.
-/

namespace CoreJS

variable {W : World}

/-- The same statement under the same identity, in two scopes that agree on the names it mentions. -/
def SameUnit (u u' : LinkedUnit) : Prop :=
  u.id = u'.id ∧ u.stmt = u'.stmt ∧ Agree u.stmt.free u.env u'.env

/-- Two lists of statements with their scopes that are the same place by place. -/
inductive SameUnits : List LinkedUnit → List LinkedUnit → Prop
  | nil : SameUnits [] []
  |
  cons {u u' : LinkedUnit} {us us' : List LinkedUnit} :
    SameUnit u u' → SameUnits us us' → SameUnits (u :: us) (u' :: us')

/-- The units of a list execute in order, propagating any abrupt result from the prefix. -/
theorem runUnits_append (fuel : Nat) (pre suffix : List LinkedUnit) :
    (runUnits fuel (pre ++ suffix) : M W Unit) =
      (runUnits fuel pre >>= fun _ => runUnits fuel suffix) := by
  induction pre with
  | nil => rfl
  | cons unit rest ih =>
    obtain ⟨id, stmt, env⟩ := unit
    simp only [List.cons_append, runUnits, ih, bind_assoc]

theorem runUnits_same (n : Nat) {us us' : List LinkedUnit} (h : SameUnits us us') :
    (runUnits n us : M W Unit) = runUnits n us' := by
  induction h with
  | nil => rfl
  | @cons u u' us us' hu _ ih =>
    obtain ⟨id, s, env⟩ := u
    obtain ⟨id', s', env'⟩ := u'
    obtain ⟨hid, hs, hagree⟩ := hu
    dsimp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at hid hs hagree
    subst hid
    subst hs
    unfold runUnits
    rw [runUnit_agree hagree, ih]

theorem sameUnit_ids {us us' : List LinkedUnit} (h : SameUnits us us') :
    us.map (·.1) = us'.map (·.1) := by
  induction h with
  | nil => rfl
  | cons hu _ ih => simp [hu.1, ih]

/-- Run one linked unit using its original identity and scope. -/
def unitStep (n : Nat) (u : LinkedUnit) : M W Flow :=
  runUnit n u.env u.id u.stmt

theorem runUnits_cons_apply (n : Nat) (u : LinkedUnit) (us : List LinkedUnit) (s : State W) :
    runUnits n (u :: us) s =
      match unitStep n u s with
      | .ok _ t => runUnits n us t
      | .throw v t => .throw v t
      | .unknown why t => .unknown why t
      | .fuel => .fuel
      | .violated promise => .violated promise := by
  unfold unitStep
  rw [show runUnits n (u :: us) s = (runUnit n u.env u.id u.stmt >>= fun _ => runUnits n us) s
    from rfl, M.bind_apply]
  cases runUnit n u.env u.id u.stmt s <;> rfl

/-- A successful schedule preserves any state invariant preserved by each of
its units. -/
theorem runUnits_preserve {P : State W → Prop} (n : Nat) (units : List LinkedUnit)
    (keep : ∀ u ∈ units, ∀ s t f, P s → unitStep n u s = .ok f t → P t)
    {s t : State W} (hs : P s) (run : runUnits n units s = .ok () t) : P t := by
  induction units generalizing s with
  | nil =>
    cases run
    exact hs
  | cons head tail ih =>
    obtain ⟨f, u, hr, rest⟩ := bind_ok run
    exact ih (fun z hz => keep z (List.mem_cons_of_mem _ hz))
      (keep head List.mem_cons_self _ _ _ hs hr) rest

/-- The states `A` can end well in, from a state of `X`. -/
def Img {α : Type} (A : M W α) (X : State W → Prop) : State W → Prop := fun s' =>
  ∃ s a, X s ∧ A s = .ok a s'

theorem runUnits_img (n : Nat) :
    ∀ (us : List LinkedUnit) (X : State W → Prop) (s' : State W),
      (∃ s, X s ∧ runUnits n us s = .ok () s') ↔ us.foldl (fun X u => Img (unitStep n u) X) X s'
  | [], X, s' => by
    simp only [List.foldl]
    constructor
    · rintro ⟨s, hX, h⟩; cases h; exact hX
    · intro hX; exact ⟨s', hX, rfl⟩
  | u :: us, X, s' => by
    rw [List.foldl_cons, ← runUnits_img n us]
    obtain ⟨id, st, env⟩ := u
    simp only [unitStep]
    constructor
    · rintro ⟨s, hX, h⟩
      unfold runUnits at h
      obtain ⟨f, t, ht, h⟩ := bind_ok h
      exact ⟨t, ⟨s, f, hX, ht⟩, h⟩
    · rintro ⟨t, ⟨s, f, hX, ht⟩, h⟩
      refine ⟨s, hX, ?_⟩
      unfold runUnits
      rw [M.bind_apply, ht]
      exact h

end CoreJS

end
