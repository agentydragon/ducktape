module

public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.Machine.Machine

@[expose] public section

namespace CoreJS.Machine

/-- After the last ordinary operand has returned, the machine enters the
empty tail, returns its values, and prepends the saved operand. -/
theorem run_lastArg (env : Env) (v : Val) (k : List Frame) (n : Nat) :
    (run (n+3) (.ret (.val v), .argHead env false [] :: k) : M w Ret) =
      run n (.ret (.vals [v]), k) := by rfl

/-- The constructor sees exactly the remaining budget and the values at
the argument frame. A refusal or throw goes through the real guarded step. -/
theorem run_newArgs (ctor : Val) (k : List Frame) (n : Nat) (vs : List Val) :
    (run (n+1) (.ret (.vals vs), .newArgs ctor :: k) : M w Ret) =
      (Next.over k <$> guarded (do give (.val (← construct n ctor ctor vs))) >>= run n) := by
  match vs with
  | [] | [_] | _ :: _ :: _ => rfl

/-- All states returned by this configuration, including a paused return
or an unknown result, preserve the part of the state recorded by Extends. -/
def KeepsConfig (base : State w) (c : Config) : Prop :=
  ∀ n s, Extends base s → (run n c s).Keeps base

def KeepsOperand (base : State w) (env : Env) (a : Expr) : Prop :=
  ∀ k, (∀ v, KeepsConfig base (.ret (.val v), k)) →
    (∀ err, KeepsConfig base (.raise err, k)) → KeepsConfig base (.expr env a, k)

def KeepsArgs (base : State w) (env : Env) (args : List Expr) : Prop :=
  ∀ k, (∀ vs, KeepsConfig base (.ret (.vals vs), k)) →
    (∀ err, KeepsConfig base (.raise err, k)) → KeepsConfig base (.args env args, k)

theorem KeepsArgs.nil : KeepsArgs base env [] := by
  intro k values _ n s ext
  cases n with
  | zero => trivial
  | succ m => exact values [] m s ext

/-- An ordinary operand runs on the saved argHead. A normal return enters
the tail at the reached state; a raise bypasses it. Spread additionally
runs an iterator and therefore cannot use this rule. -/
theorem KeepsArgs.cons {a : Expr} (plain : a.argument.1 = false)
    (head : KeepsOperand base env a.argument.2) (tail : KeepsArgs base env args) :
    KeepsArgs base env (a :: args) := by
  intro k values raised n s ext
  cases n with
  | zero => trivial
  | succ n =>
    refine head (.argHead env a.argument.1 args :: k) ?_ ?_ n s ext
    · intro v m t ht
      cases m with
      | zero => trivial
      | succ m =>
        rw [plain]
        refine tail (.argTail [v] :: k) ?_ ?_ m t ht
        · intro vs j u hu
          cases j with
          | zero => trivial
          | succ j =>
            match vs with
            | [] | [_] | _ :: _ :: _ => exact values ([v] ++ _) j u hu
        · intro err j u hu
          cases j with
          | zero => trivial
          | succ j => exact raised err j u hu
    · intro err m t ht
      cases m with
      | zero => trivial
      | succ m => exact raised err m t ht

theorem KeepsOperand.string (v : JSString) : KeepsOperand base env (.str v) := by
  intro k values _ n s ext
  cases n with
  | zero => trivial
  | succ n => exact values (.str v) n s ext

/-- A guarded value action passes both its normal and exceptional result
to the existing stack, with the state in which the action returned. -/
theorem keeps_resumeValue {base s : State w} {action : M w Val} (n : Nat) (k : List Frame)
    (kept : (action s).Keeps base) (values : ∀ v, KeepsConfig base (.ret (.val v), k))
    (raised : ∀ err, KeepsConfig base (.raise err, k)) :
    (((Next.over k <$> guarded (do give (.val (← action)))) >>= run n) s).Keeps base := by
  cases h : action s <;> rw [h] at kept <;>
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, h] <;>
    first | exact values _ n _ kept | exact raised _ n _ kept | exact kept

theorem KeepsOperand.array (args : KeepsArgs base env es) : KeepsOperand base env (.arr es) := by
  intro k values raised n s ext
  cases n with
  | zero => trivial
  | succ n =>
    refine args (.arrayDone :: k) ?_ ?_ n s ext
    · intro vs m t ht
      cases m with
      | zero => trivial
      | succ m =>
        have kept := keeps_bind (alloc_keeps (arrayObject vs) ht)
          (f := fun a => pure (Val.obj a)) (fun _ _ _ h => h)
        have h := keeps_resumeValue m k kept values raised
        simp only [bind_assoc, pure_bind] at h
        match vs with
        | [] | [_] | _ :: _ :: _ => exact h
    · intro err m t ht
      cases m with
      | zero => trivial
      | succ m => exact raised err m t ht

end CoreJS.Machine
