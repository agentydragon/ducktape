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

/-- The successful endpoints of any list runner that sequences its steps are
the left fold of their images. The result does not equate abrupt outcomes. -/
theorem Img.fold {ι α : Type} (run : List ι → M W Unit) (step : ι → M W α)
    (nil : run [] = pure ()) (cons : ∀ u us, run (u :: us) = (step u >>= fun _ => run us)) :
    ∀ (us : List ι) (X : State W → Prop) (t : State W),
      (∃ s, X s ∧ run us s = .ok () t) ↔ us.foldl (fun P u => Img (step u) P) X t
  | [], X, t => by
    rw [nil]
    constructor
    · rintro ⟨s, hX, h⟩
      cases h
      exact hX
    · intro hX
      exact ⟨t, hX, rfl⟩
  | u :: us, X, t => by
    rw [List.foldl_cons, ← Img.fold run step nil cons us, cons]
    constructor
    · rintro ⟨s, hX, h⟩
      obtain ⟨v, mid, ran, rest⟩ := bind_ok h
      exact ⟨mid, ⟨s, v, hX, ran⟩, rest⟩
    · rintro ⟨mid, ⟨s, _, hX, ran⟩, rest⟩
      exact ⟨s, hX, by rw [M.bind_apply, ran]; exact rest⟩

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

/-- Every intermediate successful endpoint stays in the invariant. -/
theorem Img.fold_preserves {ι α : Type} (step : ι → M W α) (us : List ι)
    {X P : State W → Prop} (start : ∀ t, X t → P t)
    (keep : ∀ u ∈ us, ∀ t t' f, P t → step u t = .ok f t' → P t') :
    ∀ t, us.foldl (fun Y u => Img (step u) Y) X t → P t := by
  induction us generalizing X with
  | nil => exact start
  | cons u us ih =>
    apply ih
    · rintro t' ⟨t, f, hX, ran⟩
      exact keep u List.mem_cons_self t t' f (start t hX) ran
    · exact fun v hv => keep v (List.mem_cons_of_mem _ hv)

/-- A pivot can cross a block inside an invariant when each step commutes
with it in both directions. This compares only successful endpoints. -/
theorem Img.cross {ι α : Type} (step : ι → M W α) (pivot : ι) (us : List ι)
    (X P : State W → Prop) (start : ∀ t, X t → P t)
    (keep : ∀ u ∈ us, ∀ t t' f, P t → step u t = .ok f t' → P t')
    (comm : ∀ u ∈ us, CommuteOn P (step pivot) (step u) ∧ CommuteOn P (step u) (step pivot)) :
    us.foldl (fun Y u => Img (step u) Y) (Img (step pivot) X) =
      Img (step pivot) (us.foldl (fun Y u => Img (step u) Y) X) := by
  induction us generalizing X with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨ab, ba⟩ := comm u List.mem_cons_self
    simp only [List.foldl_cons, img_comm_on start ab ba]
    apply ih
    · rintro t' ⟨t, f, hX, ran⟩
      exact keep u List.mem_cons_self t t' f (start t hX) ran
    · exact fun v hv => keep v (List.mem_cons_of_mem _ hv)
    · exact fun v hv => comm v (List.mem_cons_of_mem _ hv)

end CoreJS

end
