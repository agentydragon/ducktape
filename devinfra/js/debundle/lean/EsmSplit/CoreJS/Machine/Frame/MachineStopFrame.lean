module

public import EsmSplit.CoreJS.BindingFrame
public import EsmSplit.CoreJS.Machine.Machine

public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- The roots that an await continuation will store alongside its promise. -/
@[expose] def SavedRoots (A : HeapNode → Prop) (stack : List Frame) : Prop :=
  ∀ node ∈ stack.flatMap CoreJS.Frame.nodes, A node

/-- Successful pauses keep the operand and every captured local accessible. -/
def SafePause (A : HeapNode → Prop) (saved : List Frame) (out : Ret) : Prop :=
  ∃ v, SafeVal A v ∧ SavedRoots A saved ∧ out = .paused v saved

/-- A completed activation has no continuation. Fuel must still permit
inspection of the terminal configuration. -/
theorem runReturn_frame {P : Ret → Prop} (n : Nat) (out : Ret) (ok : P out) :
    ReachFrame G r R cells A P (run (n + 1) (.ret out, []) : M W Ret) :=
  reachFrame_pure r R cells A out ok

/-- A terminal raise throws rather than producing a paused value. -/
theorem runRaise_frame (n : Nat) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => False) (run (n + 1) (.raise v, []) : M W Ret) :=
  reachFrame_errorValue v safe

theorem runAwaitValue_frame (n : Nat) (v : Val) (safe : SafeVal A v)
    (stack : List Frame) (roots : SavedRoots A stack) :
    ReachFrame G r R cells A (SafePause A stack)
      (run (n + 1) (.ret (.vals [v]), .primArgs .awaitValue :: stack) : M W Ret) :=
  reachFrame_pure r R cells A (P := SafePause A stack) (Ret.paused v stack) ⟨v, safe, roots, rfl⟩

/-- The target determines the prefix in front of the suspended caller. -/
@[expose] def savedTarget (env : Env) (target : AwaitTarget) (stack : List Frame) : List Frame :=
  (match target with
    | .discard => [.exprStmt]
    | .assign y => [.assignPut env (.name y), .exprStmt]
    | .declare kind y => [.declStmt env kind y] : List Frame) ++ stack

theorem savedTarget_roots (env : Env) (safe : Env.Safe A env)
    (target : AwaitTarget) (stack : List Frame) (roots : SavedRoots A stack) :
    SavedRoots A (savedTarget env target stack) := by
  intro node hn
  cases target <;> simp only [savedTarget, List.cons_append, List.nil_append, List.flatMap_cons,
    CoreJS.Frame.nodes, Ref.nodes, List.append_nil, List.mem_append] at hn
  · exact roots node hn
  · exact hn.elim (safe node) (roots node)
  · exact hn.elim (safe node) (roots node)

/-- The read may throw. Only a successful read yields a paused activation
that retains the exact target prefix and the caller's stack. -/
theorem runAwaitTarget_frame (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A) (n : Nat) (env : Env) (safe : Env.Safe A env)
    (x : Name) (target : AwaitTarget) (stack : List Frame) (roots : SavedRoots A stack) :
    ReachFrame G r R cells A (SafePause A (savedTarget env target stack))
      (run (n + 1) (.stmt env (.expr (.prim (.await target) [.var x])), stack) : M W Ret) := by
  change ReachFrame _ _ _ _ _ _
    ((fun v => Ret.paused v (savedTarget env target stack)) <$> (readVar env x : M W Val))
  simp only [map_eq_pure_bind]
  apply (reachFrame_readVar away errors env x safe).bind
  intro v hv
  exact reachFrame_pure r R cells A _ ⟨v, hv, savedTarget_roots env safe target stack roots, rfl⟩

end CoreJS.Machine

end
