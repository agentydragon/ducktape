module

public import EsmSplit.CoreJS.State

@[expose] public section

/-! Commutation of successful state transitions. A swap can require an
invariant on the input states. No equivalence on abrupt results follows. -/

namespace CoreJS

variable {W : World}

/-- The states `A` can end well in, from a state of `X`. -/
def Img {α : Type} (A : M W α) (X : State W → Prop) : State W → Prop := fun s' =>
  ∃ s a, X s ∧ A s = .ok a s'

/-- `B` can run before `A`: whenever `A` then `B` ends well, `B` then `A` ends well in the same state, each with the
same value. -/
def Commute {α β : Type} (A : M W α) (B : M W β) : Prop :=
  ∀ s u s' a b, A s = .ok a u → B u = .ok b s' → ∃ u', B s = .ok b u' ∧ A u' = .ok a s'

/-- The same swap, restricted to inputs satisfying the predicate. -/
def CommuteOn {α β : Type} (P : State W → Prop) (A : M W α) (B : M W β) : Prop :=
  ∀ s, P s → ∀ u s' a b, A s = .ok a u → B u = .ok b s' → ∃ u', B s = .ok b u' ∧ A u' = .ok a s'

/-- A successful swap from a state satisfying `P`. -/
theorem img_comm_on {α β : Type} {P X : State W → Prop} {A : M W α} {B : M W β}
    (hX : ∀ s, X s → P s) (hab : CommuteOn P A B) (hba : CommuteOn P B A) :
    Img B (Img A X) = Img A (Img B X) := by
  funext s'
  apply propext
  constructor
  · rintro ⟨u, b, ⟨s, a, hx, ha⟩, hb⟩
    obtain ⟨u', hb', ha'⟩ := hab s (hX s hx) u s' a b ha hb
    exact ⟨u', a, ⟨s, b, hx, hb'⟩, ha'⟩
  · rintro ⟨u, a, ⟨s, b, hx, hb⟩, ha⟩
    obtain ⟨u', ha', hb'⟩ := hba s (hX s hx) u s' b a hb ha
    exact ⟨u', b, ⟨s, a, hx, ha'⟩, hb'⟩

theorem img_comm {α β : Type} {A : M W α} {B : M W β} (hab : Commute A B) (hba : Commute B A)
    (X : State W → Prop) : Img B (Img A X) = Img A (Img B X) :=
  img_comm_on (P := fun _ => True) (fun _ _ => trivial) (fun s _ => hab s) (fun s _ => hba s)

end CoreJS

end
