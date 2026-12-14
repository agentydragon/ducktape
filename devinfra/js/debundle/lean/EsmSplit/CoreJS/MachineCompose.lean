module

public import EsmSplit.CoreJS.MachineFuel

@[expose] public section

/-!
# CoreJS: a machine run over more frames

The frames below a configuration wait until the configuration's own frames are done. `run_append` and `run_split`:
running `c` over the extra frames `k` is running `c` alone, then handing its result or throw to `k`. The first
bounds the run over `k` from below, the second from above; together they make the run over `k` the composition
wherever either finishes.
-/

namespace CoreJS.Machine

variable {W : World}

theorem M.le_trans {α : Type} {a b c : M W α} (hab : a ⊑ b) (hbc : b ⊑ c) : a ⊑ c := by
  intro s
  rcases hab s with h | h
  · exact .inl h
  · rcases hbc s with h' | h'
    · exact .inl (h.trans h')
    · exact .inr (h.trans h')

/-- The configuration that hands the outcome `o` of a control to the frames `k`. -/
def Outcome.over : Except Val Ret → List Frame → Config
  | .ok r, k => (.ret r, k)
  | .error v, k => (.raise v, k)

/-- `c` with the frames `k` below its own. -/
def Config.under (k : List Frame) (c : Config) : Config :=
  (c.1, c.2 ++ k)

/-- `m` never throws. -/
def NoThrow {α : Type} (m : M W α) : Prop :=
  ∀ s v s', m s ≠ .throw v s'

theorem attempt_bind_of_noThrow {α β : Type} {m : M W α} (hm : NoThrow m) (f : α → M W β) :
    attempt (m >>= f) = m >>= fun a => attempt (f a) := by
  funext s
  simp only [M.bind_apply, attempt]
  cases h : m s with
  | throw v s' => exact absurd h (hm s v s')
  | _ => rfl

theorem attempt_pure {α : Type} (a : α) : (attempt (pure a : M W α)) = pure (.ok a) := rfl

theorem attempt_throwVal {α : Type} (v : Val) : (attempt (throwVal v : M W α)) = pure (.error v) := rfl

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

theorem run_zero (c : Config) : (run false 0 c : M W Ret) = outOfFuel := by
  unfold run; rfl

theorem run_succ_of_finished {c : Config} {r : M W Ret} (hc : c.finished? = some r) (n : Nat) :
    run false (n + 1) c = r := by
  unfold run; rw [Config.stop?_false, hc]

theorem run_succ_of_none {c : Config} (hc : c.finished? = (none : Option (M W Ret))) (n : Nat) :
    (run false (n + 1) c : M W Ret) = step (hooks n) c >>= run false n := by
  unfold run; rw [Config.stop?_false, hc]; rfl

theorem Config.finished?_under {c : Config} (hc : c.finished? = (none : Option (M W Ret))) (k : List Frame) :
    (c.under k).finished? = (none : Option (M W Ret)) := by
  obtain ⟨control, p⟩ := c
  cases p <;> cases control <;> simp_all [Config.finished?, Config.under]

/-- A finished configuration hands its outcome to the frames below. -/
theorem attempt_run_finished {c : Config} {r : M W Ret} (hc : c.finished? = some r) (n : Nat) (k : List Frame) :
    ∃ o, attempt (run false (n + 1) c) = (pure o : M W _) ∧ c.under k = Outcome.over o k := by
  obtain ⟨control, p⟩ := c
  cases p <;> cases control <;> simp_all [Config.finished?]
  case nil.ret r' =>
    subst hc
    exact ⟨.ok r', by rw [run_succ_of_finished rfl]; rfl, rfl⟩
  case nil.raise v =>
    subst hc
    exact ⟨.error v, by rw [run_succ_of_finished rfl]; rfl, rfl⟩

/-- **Lower bound.** Running `c` alone and then its outcome over `k` does no more than running `c` over `k`. -/
theorem run_append (m₁ m₂ : Nat) (c : Config) (k : List Frame) :
    (attempt (run false m₁ c) >>= fun o => run false m₂ (Outcome.over o k) : M W Ret) ⊑ run false (m₁ + m₂) (c.under k) := by
  induction m₁ generalizing c with
  | zero =>
    intro s
    left
    rw [run_zero, M.bind_apply]
    rfl
  | succ m₁ ih =>
    cases hc : c.finished? with
    | some r =>
      obtain ⟨o, ho, hk⟩ := attempt_run_finished hc m₁ k
      rw [ho, hk]
      exact M.le_trans (M.le_refl _) ((mono m₂ (m₁ + 1 + m₂) (by omega)).run _)
    | none =>
      rw [run_succ_of_none hc, attempt_bind_of_noThrow (step_noThrow _ _),
        show m₁ + 1 + m₂ = (m₁ + m₂) + 1 by omega, run_succ_of_none (Config.finished?_under hc k),
        step_under _ _ _ hc]
      have reassoc :
          ((step (hooks (m₁ + m₂)) c >>= fun c' => pure (c'.under k)) >>= run false (m₁ + m₂) : M W Ret) =
            step (hooks (m₁ + m₂)) c >>= fun c' => run false (m₁ + m₂) (c'.under k) := by
        rw [bind_assoc]; simp
      change _ ⊑ (Config.under k <$> step (hooks (m₁ + m₂)) c) >>= run false (m₁ + m₂)
      rw [map_eq_pure_bind, reassoc, bind_assoc]
      exact M.le_bind (step_le ((mono m₁ (m₁ + m₂) (by omega)).hooks (by omega)) c) fun c' => ih c'

/-- **Upper bound.** Running `c` over `k` does no more than running `c` alone and then its outcome over `k`, each
with the same bound. -/
theorem run_split (m : Nat) (c : Config) (k : List Frame) :
    (run false m (c.under k) : M W Ret) ⊑ (attempt (run false m c) >>= fun o => run false m (Outcome.over o k)) := by
  induction m generalizing c with
  | zero => rw [run_zero]; exact M.le_outOfFuel _
  | succ m ih =>
    cases hc : c.finished? with
    | some r =>
      obtain ⟨o, ho, hk⟩ := attempt_run_finished hc m k
      rw [ho, hk]
      exact M.le_refl _
    | none =>
      rw [run_succ_of_none hc, attempt_bind_of_noThrow (step_noThrow _ _),
        run_succ_of_none (Config.finished?_under hc k), step_under _ _ _ hc, map_eq_pure_bind, bind_assoc,
        bind_assoc]
      refine M.le_bind (M.le_refl _) fun c' => ?_
      simp only [pure_bind]
      exact M.le_trans (ih c') (M.le_bind (M.le_refl _) fun o => (mono m (m + 1) (by omega)).run _)

end CoreJS.Machine

end
