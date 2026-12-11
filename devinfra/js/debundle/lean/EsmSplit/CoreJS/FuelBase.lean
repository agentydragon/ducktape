module

public import EsmSplit.CoreJS.Runtime.Object.Properties

@[expose] public section

/-! Shared relations for proofs that a finished computation is preserved by more fuel. -/

namespace CoreJS

variable {W : World}

/-- `r'` is `r`, unless `r` is out of fuel. -/
def Res.le {α : Type} (r r' : Res W α) : Prop :=
  r = .fuel ∨ r = r'

/-- `m'` does what `m` does, in every state where `m` finishes. -/
def M.le {α : Type} (m m' : M W α) : Prop :=
  ∀ s, (m s).le (m' s)

@[inherit_doc] scoped infix:50 " ⊑ " => M.le

theorem M.le_refl {α : Type} (m : M W α) : m ⊑ m := fun _ => .inr rfl

theorem M.le_outOfFuel {α : Type} (m : M W α) : outOfFuel ⊑ m := fun _ => .inl rfl

theorem M.le_bind {α β : Type} {m m' : M W α} {f f' : α → M W β} (hm : m ⊑ m')
    (hf : ∀ a, f a ⊑ f' a) : (m >>= f) ⊑ (m' >>= f') := by
  intro s
  show
    Res.le
      (match m s with
      | .ok a s' => f a s'
      | .throw v s' => .throw v s'
      | .unknown why s' => .unknown why s'
      | .fuel => .fuel
      | .violated promise => .violated promise)
      (match m' s with
      | .ok a s' => f' a s'
      | .throw v s' => .throw v s'
      | .unknown why s' => .unknown why s'
      | .fuel => .fuel
      | .violated promise => .violated promise)
  rcases hm s with h | h
  · rw [h]; exact .inl rfl
  · rw [← h]
    cases m s with
    | ok a s' => exact hf a s'
    | throw v s' => exact .inr rfl
    | unknown why s' => exact .inr rfl
    | fuel => exact .inl rfl
    | violated _ => exact .inr rfl

theorem M.le_map {α β : Type} {m m' : M W α} (f : α → β) (hm : m ⊑ m') :
    (f <$> m) ⊑ (f <$> m') :=
  M.le_bind hm fun _ => M.le_refl _

theorem M.le_discard {α : Type} {m m' : M W α} (hm : m ⊑ m') : discard m ⊑ discard m' :=
  M.le_bind hm fun _ => M.le_refl _

/-- What a call does, compared for every callee, `this` and arguments. -/
def Call.le (call call' : Call W) : Prop :=
  ∀ f this args, call f this args ⊑ call' f this args

/-- One step of a comparison: the same computation on both sides, a sequence, or a case split. -/
syntax "mono_step" : tactic

macro_rules
  | `(tactic| mono_step) =>
    `(tactic|
      first
      | with_reducible exact M.le_refl _
      | with_reducible refine M.le_bind ?_ (fun _ => ?_)
      | with_reducible refine M.le_map _ ?_
      | with_reducible refine M.le_discard ?_
      | split)

end CoreJS

end
