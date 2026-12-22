module

public import EsmSplit.CoreJS.ArgumentRead
public import EsmSplit.CoreJS.Machine.Machine

public section

namespace CoreJS.Machine

/-- ArgumentListEvaluation saves GetValue before it starts the next argument.
The tail keeps its original scope and frames: it can overwrite the binding,
call a callback, suspend, or throw. None of those outcomes repeats the read. -/
theorem captureArgument {s t : State W} {env : Env} {x : Name} {v : Val}
    (read : readVar env x s = .ok v t) (tail : List Expr) (k : List Frame) (n : Nat) :
    run (n+3) (.args env (.var x :: tail), k) s =
      run n (.args env tail, .argTail [v] :: k) t := by
  change ((Next.over (.argHead env false tail :: k) <$> guarded (do give (.val (← readVar env x)))) >>=
    run (n+1)) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, read]
  rfl

/-- Discharge the head read on both heaps. Only the remaining arguments and
continuation need to frame the pivot; their effects are not assumed safe. -/
theorem captureArgument_frame {s : State W} {r : Nat} {R : Addr → Prop} {env : Env} {x : Name} {v : Val}
    (read : ArgumentRead r s env x v) (tail : List Expr) (k : List Frame) (n : Nat)
    (rest : FramesAt r R (run n (.args env tail, .argTail [v] :: k)) s) :
    FramesAt r R (run (n+3) (.args env (.var x :: tail), k)) s := by
  constructor
  · intro H C
    rw [captureArgument (read.put H C), captureArgument read.live]
    exact rest.replace H C
  · rw [captureArgument read.live]
    exact rest.preserves

end CoreJS.Machine

end
