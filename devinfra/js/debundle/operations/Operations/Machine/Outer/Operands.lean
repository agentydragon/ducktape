module

public import Operations.Machine.Outer.Ordered

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.Machine

variable {w : World}

/-- Pending sites may save different scopes. The call itself has identical
inputs, state and remaining budget, and its two continuations agree. -/
inductive SameBoundary (w : World) : Split w → Split w → Prop where
  | over (r) : SameBoundary w (.over r) (.over r)
  | call {a b : Use} (ret : OrderedGlobalRead.Returns w [a.frame] [b.frame])
      (f : Val) (vs : List Val) (n : Nat) (s : State w) :
      SameBoundary w (.atCall ⟨a, f, vs⟩ n s) (.atCall ⟨b, f, vs⟩ n s)

theorem SameBoundary.run {u v : Split w} (h : SameBoundary w u v) (dispatch : Nat → Call w) :
    u.run dispatch = v.run dispatch := by
  cases h with
  | over => rfl
  | @call a b ret f vs n s =>
    have resume := OrderedGlobalRead.resumeRead (dispatch n f .undef vs)
      [a.frame] [b.frame] n (ret.value n) (ret.raised n)
    exact congrFun (M.bind_congr resume (fun _ => rfl : ∀ r, (Ret.flow? r : M w Flow) = Ret.flow? r)) s

/-- Each empty argTail consumes one tick without changing the arguments. -/
private theorem padded (vs : List Val) (s : State w) (n k : Nat) :
    Machine.run (n+1) (.ret (.vals vs), List.replicate k (.argTail [])) s =
      if k ≤ n then .ok (.vals vs) s else .fuel := by
  induction k generalizing n with
  | zero => rfl
  | succ k ih =>
    rw [List.replicate_succ]
    cases n with
    | zero => match vs with | [] | [_] | _ :: _ :: _ => rfl
    | succ n =>
      simp only [Nat.succ_le_succ_iff]
      match vs with | [] | [_] | _ :: _ :: _ => exact ih n

private def Signature (f : Val) (use : Use) (probe : Nat → Res w Ret) : Split w → Prop
  | .over _ => ∀ vs t, probe 0 ≠ .ok (.vals vs) t
  | .atCall site n s => site = ⟨use, f, site.args⟩ ∧
      ∀ k, probe k = if k ≤ n then .ok (.vals site.args) s else .fuel

private theorem signature (f : Val) (use : Use) (n : Nat) (c : Config) (s : State w) :
    Signature f use (fun k => Machine.run n (c.under (List.replicate k (.argTail []))) s)
      (seek n (c.under [.callArgs f .undef, use.frame]) s) := by
  induction n generalizing c s with
  | zero => exact fun _ _ eq => by cases eq
  | succ n ih =>
    cases hc : c.finished? (W := w) with
    | some done =>
      rcases Config.finished_cases hc with ⟨v, rfl⟩ | ⟨r, rfl⟩
      · cases use <;> match n with
        | 0 | 1 | _+2 => exact fun _ _ eq => by cases eq
      · cases r with
        | vals vs =>
          match vs with
          | [] | [_] | _ :: _ :: _ => cases use <;> exact ⟨rfl, padded _ s n⟩
        | _ => cases use <;> exact fun _ _ eq => by cases eq
    | none =>
      cases hp : c.pause? (W := w) with
      | some p =>
        obtain ⟨read, frames⟩ := p
        simp only [seek, Machine.run, Config.stop?, Config.finished?_under hc, MachineScope.pause_under hc,
          hp, Option.map, map_eq_pure_bind, M.bind_apply]
        intro vs t eq
        cases h : read s <;> simp [h, Pure.pure] at eq
      | none =>
        have stop (k : List Frame) : (c.under k).stop? (W := w) = none := by
          simp [Config.stop?, Config.finished?_under hc, MachineScope.pause_under hc, hp]
        have miss : boundary (c.under [.callArgs f .undef, use.frame]) = none := by
          cases hit : boundary (c.under [.callArgs f .undef, use.frame]) with
          | none => rfl
          | some site =>
            have eq := site.property
            have len := congrArg (fun d : Config => d.2.length) eq
            simp [Config.under, CallSite.config] at len
            obtain ⟨ctrl, stack⟩ := c
            cases stack <;> simp_all [Config.under, CallSite.config, Prod.mk.injEq, Config.finished?]
        simp only [seek, Machine.run, stop, miss, step_under _ _ _ hc, map_eq_pure_bind, M.bind_apply]
        simp only [hooks]
        cases h : step (hooks w n) c s <;> simp only [hooks] at h <;> simp only [h]
        case ok next t => exact ih next t
        all_goals exact fun _ _ eq => by cases eq


private theorem Signature.same {f : Val} {a b : Use} {probe : Nat → Res w Ret} {l r : Split w}
    (left : Signature f a probe l) (right : Signature f b probe r)
    (ret : OrderedGlobalRead.Returns w [a.frame] [b.frame])
    (stock : l.run Machine.call = r.run Machine.call) : SameBoundary w l r := by
  cases l with
  | over u =>
    cases r with
    | over v => change u = v at stock; subst v; exact .over _
    | atCall site n s =>
      exact False.elim (left site.args s (by simpa using right.2 0))
  | atCall site n s =>
    cases r with
    | over v => exact False.elim (right site.args s (by simpa using left.2 0))
    | atCall site' m t =>
      have zero := (left.2 0).symm.trans (right.2 0)
      simp only [Nat.zero_le, ↓reduceIte, Res.ok.injEq, Ret.vals.injEq] at zero
      have enough (k : Nat) : k ≤ n ↔ k ≤ m := by
        have eq := (left.2 k).symm.trans (right.2 k)
        by_cases hn : k ≤ n <;> by_cases hm : k ≤ m <;> simp_all <;> omega
      obtain rfl := Nat.le_antisymm ((enough n).mp (Nat.le_refl _)) ((enough m).mpr (Nat.le_refl _))
      obtain ⟨vals, rfl⟩ := zero
      rw [left.1, right.1, vals]
      exact .call ret f _ _ _

/-- SameArgs compares ordinary runs above any agreeing continuations.
Measuring the returned list above identical padding also recovers the
budget available to an arbitrary outer handler. -/
theorem argsBoundary {e e' : Env} {args : List Expr} {a b : Use}
    (same : MachineScope.SameArgs w e e' args)
    (ret : OrderedGlobalRead.Returns w [a.frame] [b.frame]) (fn : Val) (n : Nat) (s : State w) :
    SameBoundary w (seek n (.args e args, [.callArgs fn .undef, a.frame]) s)
      (seek n (.args e' args, [.callArgs fn .undef, b.frame]) s) := by
  have left := signature fn a n (.args e args, []) s
  have right := signature fn b n (.args e' args, []) s
  have probes (k : Nat) := congrFun (same (k := List.replicate k (.argTail []))
    (l := List.replicate k (.argTail [])) ⟨fun _ _ => rfl, fun _ _ => rfl⟩ n) s
  simp only [Config.under, List.nil_append] at left right
  rw [funext probes] at left
  apply Signature.same left right ret
  rw [seek_machine, seek_machine, same (MachineScope.ReturnsArgs.call ret fn .undef) n]

private abbrev At (w : World) (i j : Config) :=
  ∀ (n : Nat) (s : State w), SameBoundary w (seek n i s) (seek n j s)

private structure Tail (w : World) (k l : List Frame) : Prop where
  value : ∀ v, At w (.ret (.val v), k) (.ret (.val v), l)
  raised : ∀ v, At w (.raise v, k) (.raise v, l)

private def Operand (e e' : Env) (arg : Expr) : Prop :=
  ∀ {k l : List Frame}, Tail w k l → At w (.expr e arg, k) (.expr e' arg, l)

private theorem variableOperand {e e' : Env} {x : Name} (h : e.vars.lookup x = e'.vars.lookup x) :
    Operand (w := w) e e' (.var x) := by
  intro k l tail n s
  cases n with
  | zero => exact .over _
  | succ n =>
    simp only [seek, Config.stop?, Config.finished?, Config.pause?, boundary, step, enter,
      readVar_agree h, map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases readVar (W := w) e' x s with
    | ok v t => exact tail.value v n t
    | throw v t => exact tail.raised v n t
    | _ => exact .over _

/-- Compare the boundary itself before choosing an outer handler. Covers
zero fuel, failed callee/operand reads and exceptions during coercion. -/
theorem computedBoundary {e e' : Env} {f : Name} {args : List Expr} {a b : Use}
    (ret : OrderedGlobalRead.Returns w [a.frame] [b.frame])
    (callee : e.vars.lookup f = e'.vars.lookup f) (same : MachineScope.SameArgs w e e' args) (n : Nat) (s : State w) :
    SameBoundary w (seek n (.expr e (.var f), [.callCallee e args, a.frame]) s)
      (seek n (.expr e' (.var f), [.callCallee e' args, b.frame]) s) := by
  apply variableOperand callee _ n s
  constructor
  · intro fn m t
    cases m with
    | zero => exact .over _
    | succ m =>
      exact argsBoundary same ret fn m t
  · intro v j u
    cases a <;> cases b <;> match j with
      | 0 | 1 | 2 | _+3 => exact .over _

end EsmSplit.Approaches.Operations.MachineOuter

end
