module

public import EsmSplit.CoreJS.Machine.Machine

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine

variable {w : World} {k l : List Frame} {α : Type}

/-- Finish the current machine step and run its successor. The bound
already accounts for entry to the current step. -/
def advance (k : List Frame) (n : Nat) (m : M w Next) : M w Ret :=
  Next.over k <$> guarded m >>= Machine.run n

/-- An operation within a step can return a value or throw into the
remaining frames. Both paths start in the state left by the operation.
The bind of `attempt` propagates a model refusal, exhausted fuel or a
contract violation without entering either continuation. -/
theorem advance_bind (k : List Frame) (n : Nat) (m : M w α) (next : α → M w Next) :
    (Next.over k <$> guarded (m >>= next) >>= Machine.run n) =
      (attempt m >>= fun
        | .ok x => advance k n (next x)
        | .error v => Machine.run n (.raise v, k)) := by
  funext s
  simp only [advance, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s <;> rfl

/-- Entering a scope can produce different environments on each side.
Save the computation they select so that scope agreement can compare it
before execution. A failed entry still unwinds on the original stack. -/
theorem advance_saved (k : List Frame) (n : Nat) (m : M w α) (next : α → Next) :
    (Next.over k <$> guarded (do pure (next (← m))) >>= Machine.run n) =
      (attempt (m >>= fun x => pure (Machine.run n (Next.over k (next x)) : M w Ret)) >>= fun
        | .ok run => run
        | .error v => Machine.run n (.raise v, k)) := by
  rw [advance_bind]
  funext s
  rw [M.attempt_bind_apply, M.attempt_bind_apply, M.bind_apply]
  cases m s <;> rfl

/-- When the caller needs evidence about the returned value, it suffices
to compare continuations for the results this operation can produce.
The equation includes the successor state in which they run. -/
theorem advanceBindOk {a : M w α} {f g : α → M w Next} {n : Nat}
    (raised : ∀ v, (Machine.run n (.raise v, k) : M w Ret) = Machine.run n (.raise v, l))
    (next : ∀ s x t, a s = .ok x t → advance k n (f x) t = advance l n (g x) t) :
    advance k n (a >>= f) = advance l n (a >>= g) := by
  unfold advance
  rw [advance_bind, advance_bind]
  funext s
  rw [M.attempt_bind_apply, M.attempt_bind_apply]
  cases hit : a s with
  | ok x t => exact next s x t hit
  | throw v t => exact congrFun (raised v) t
  | _ => rfl

/-- Two scope proofs can have different stacks. Relate them separately
on the value and throw paths of their common effect. -/
theorem advanceBind {a b : M w α} {f g : α → M w Next} {n : Nat}
    (raised : ∀ v, (Machine.run n (.raise v, k) : M w Ret) = Machine.run n (.raise v, l))
    (same : a = b) (next : ∀ x, advance k n (f x) = advance l n (g x)) :
    advance k n (a >>= f) = advance l n (b >>= g) := by
  subst b
  exact advanceBindOk raised fun _ x t _ => congrFun (next x) t

end EsmSplit.Approaches.Operations.MachineScope

end
