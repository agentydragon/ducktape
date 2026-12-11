module

public import EsmSplit.CoreJS.OpaqueFrame

@[expose] public section

/-!
# Exchanging a closed initializer with steps of any semantics

The crossed steps are arbitrary state transformers, so nothing here depends on how far the
evaluator gets on them. `V` holds of the states in which the pivot sees what it saw at the start:
its own region and the cells it reads. The premises about a crossed step are that it keeps `V`
and obeys the frame law for the pivot's region: replacing that region before the step equals
replacing it after. A step that holds no reference into the region and writes none of the cells
the pivot reads satisfies both, whatever else it does.
-/

namespace CoreJS.OpenExchange

variable {W : World}

/-- Run steps in order. Each is any computation, including one the evaluator cannot finish. -/
def run (steps : List (M W Flow)) : M W Unit :=
  steps.foldr (fun step next => step >>= fun _ => next) (pure ())

/-- A step outside region `r`: it keeps the pivot's view `V`, and replacing `r` commutes with it
in every outcome. -/
structure Outside (V : State W → Prop) (r : Nat) (H : Array Obj) (C : Array Binding)
    (step : M W Flow) : Prop where
  frame : ∀ s, V s → step (s.put r H C) = (step s).put r H C
  keeps : ∀ s f t, V s → step s = .ok f t → V t

theorem run_keeps {V : State W → Prop} {r : Nat} {H : Array Obj} {C : Array Binding}
    {steps : List (M W Flow)} (outside : ∀ step ∈ steps, Outside V r H C step) {s t : State W}
    (hs : V s) (done : run steps s = .ok () t) : V t := by
  induction steps generalizing s with
  | nil =>
    simp only [run, List.foldr_nil] at done
    cases done
    exact hs
  | cons step rest ih =>
    simp only [run, List.foldr_cons, M.bind_apply] at done
    cases h : step s with
    | ok f u =>
      rw [h] at done
      exact ih (fun m hm => outside m (List.mem_cons_of_mem _ hm))
        ((outside step List.mem_cons_self).keeps s f u hs h) done
    | throw | unknown | fuel | violated => rw [h] at done; cases done

theorem run_put {V : State W → Prop} {r : Nat} {H : Array Obj} {C : Array Binding}
    {steps : List (M W Flow)} (outside : ∀ step ∈ steps, Outside V r H C step) (s : State W)
    (hs : V s) : run steps (s.put r H C) = (run steps s).put r H C := by
  induction steps generalizing s with
  | nil => rfl
  | cons step rest ih =>
    have here := outside step List.mem_cons_self
    simp only [run, List.foldr_cons, M.bind_apply, here.frame s hs]
    cases h : step s with
    | ok f u =>
      exact ih (fun m hm => outside m (List.mem_cons_of_mem _ hm)) u (here.keeps s f u hs h)
    | throw | unknown | fuel | violated => rfl

/-- Move a pivot that completes by replacing region `r` ahead of steps outside `r`. For every
semantics of those steps, the two orders agree once `r` is replaced: exactly when the steps
complete, and outside `r` when one of them ends abruptly. -/
theorem pivot_ahead {V : State W → Prop} {r : Nat} {H : Array Obj} {C : Array Binding}
    {steps : List (M W Flow)} {pivot : M W Flow} {f : Flow}
    (completes : ∀ s, V s → pivot s = .ok f (s.put r H C))
    (outside : ∀ step ∈ steps, Outside V r H C step) (s : State W) (hs : V s) :
    (pivot >>= fun _ => run steps) s = ((run steps >>= fun _ => pivot >>= fun _ => pure ()) s).put r H C := by
  simp only [M.bind_apply, completes s hs, run_put outside s hs]
  cases h : run steps s with
  | ok u t =>
    simp only [completes t (run_keeps outside hs h)]
    change Res.ok u (t.put r H C) = Res.ok () ((t.put r H C).put r H C)
    rw [State.put_put]
  | throw | unknown | fuel | violated => rfl

/-- When the crossed steps complete, both orders give the same result and state. -/
theorem pivot_ahead_normal {V : State W → Prop} {r : Nat} {H : Array Obj} {C : Array Binding}
    {steps : List (M W Flow)} {pivot : M W Flow} {f : Flow}
    (completes : ∀ s, V s → pivot s = .ok f (s.put r H C))
    (outside : ∀ step ∈ steps, Outside V r H C step) (s : State W) (hs : V s) (t : State W) :
    (pivot >>= fun _ => run steps) s = .ok () t ↔
      (run steps >>= fun _ => pivot >>= fun _ => pure ()) s = .ok () t := by
  rw [pivot_ahead completes outside s hs]
  simp only [M.bind_apply]
  cases h : run steps s with
  | ok u v =>
    simp only [completes v (run_keeps outside hs h)]
    change Res.ok () ((v.put r H C).put r H C) = Res.ok () t ↔ Res.ok () (v.put r H C) = Res.ok () t
    rw [State.put_put]
  | throw | unknown | fuel | violated => simp [Res.put]

/-- A crossed step that throws ends both orders with the same thrown value, and the same state
outside `r`. -/
theorem pivot_ahead_throw {V : State W → Prop} {r : Nat} {H : Array Obj} {C : Array Binding}
    {steps : List (M W Flow)} {pivot : M W Flow} {f : Flow}
    (completes : ∀ s, V s → pivot s = .ok f (s.put r H C))
    (outside : ∀ step ∈ steps, Outside V r H C step) (s : State W) (hs : V s) (v : Val) (t : State W)
    (thrown : (run steps >>= fun _ => pivot >>= fun _ => pure ()) s = .throw v t) :
    (pivot >>= fun _ => run steps) s = .throw v (t.put r H C) := by
  rw [pivot_ahead completes outside s hs, thrown]
  rfl

end CoreJS.OpenExchange

end
