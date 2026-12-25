module

public import EsmSplit.CoreJS.Machine.Machine

@[expose] public section

/-! A step over an unfinished configuration preserves the frames below it.
A pause can expose those frames, so the step law alone does not justify
splitting a run at an arbitrary intermediate control. -/

namespace CoreJS.Machine

variable {W : World}

/-- `c` with the frames `k` below its own. -/
def Config.under (k : List Frame) (c : Config) : Config :=
  (c.1, c.2 ++ k)

/-- `m` never throws. -/
def NoThrow {α : Type} (m : M W α) : Prop :=
  ∀ s v s', m s ≠ .throw v s'

theorem guarded_noThrow (m : M W Next) : NoThrow (guarded m) := by
  intro s v s'
  simp only [guarded, M.bind_apply, attempt]
  cases m s <;> simp

theorem step_noThrow (h : Hooks W) (c : Config) : NoThrow (step h c) := by
  intro s v s'
  obtain ⟨control, k⟩ := c
  have map {m : M W Next} (hm : NoThrow m) (f : Next → Config) : NoThrow (f <$> m) := by
    intro s v s'
    change (m >>= fun a => pure (f a)) s ≠ _
    rw [M.bind_apply]
    cases h : m s with
    | throw v s' => exact absurd h (hm s v s')
    | _ => simp
  cases k <;> cases control <;> exact map (guarded_noThrow _) _ s v s'

theorem step_under (h : Hooks W) (c : Config) (k : List Frame) (hc : c.finished? = (none : Option (M W Ret))) :
    step h (c.under k) = Config.under k <$> step h c := by
  obtain ⟨control, p⟩ := c
  cases p <;> cases control <;> simp_all [Config.finished?] <;>
    (simp only [Config.under, step, List.nil_append, List.cons_append]
     rw [Functor.map_map]
     congr 1
     funext a
     simp [Next.over, Config.under, List.append_assoc])

theorem Config.finished?_under {c : Config} (hc : c.finished? = (none : Option (M W Ret))) (k : List Frame) :
    (c.under k).finished? = (none : Option (M W Ret)) := by
  obtain ⟨control, p⟩ := c
  cases p <;> cases control <;> simp_all [Config.finished?, Config.under]

/-- Only a return or throw with no remaining frames can finish an activation. -/
theorem Config.finished_cases {c : Config} {r : M W Ret} (hc : c.finished? = some r) :
    (∃ v, c = (.raise v, [])) ∨ ∃ value, c = (.ret value, []) := by
  obtain ⟨control, frames⟩ := c
  cases frames <;> cases control <;> simp_all [Config.finished?]

end CoreJS.Machine

end
