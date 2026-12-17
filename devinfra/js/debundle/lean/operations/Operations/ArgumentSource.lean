module

public import Operations.ImplicitSource

public section

namespace EsmSplit.Approaches.Operations.ArgumentSource

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

/-- Splitting at an argument boundary spends fuel by expressions, not
by values. In particular a spread can contribute zero or many values. -/
theorem split_args (env : Env) (pre rest : List Expr) (n : Nat) :
    evalArgs (W := W) (n + 1 + pre.length) env (pre ++ rest) = (do
      let xs ← evalArgs (n + 1 + pre.length) env pre
      pure (xs ++ (← evalArgs (n + 1) env rest))) := by
  induction pre with
  | nil => simp [evalArgs]
  | cons e es ih =>
    cases spread : e.argument.1 <;>
      simp only [List.cons_append, List.length_cons, Nat.add_succ, evalArgs, ih,
        spread, Bool.false_eq_true, ↓reduceIte, bind_assoc, pure_bind, List.append_assoc]

structure Site where
  callee : Expr
  pre : List Expr
  op : BinOp
  left : Expr
  right : Expr
  rest : List Expr

@[expose] def Site.expr (c : Site) : Expr :=
  .call c.callee (c.pre ++ .binary c.op c.left c.right :: c.rest)

/-- The call and the selected argument-list step each consume a tick.
The binary expression uses the remaining tick before its operands. -/
def Site.invokeWith (c : Site) (next : Call W) (source : Option (View p tree)) (env : Env) (n : Nat) : M W Val :=
  let fuel := n + 2 + c.pre.length
  directExprCall next (evalExpr fuel env c.callee) do
    let xs ← evalArgs fuel env c.pre
    let x ← ImplicitSource.checked source n env c.op c.left c.right
    let ys ← evalArgs (n + 1) env c.rest
    pure (xs ++ x :: ys)

def Site.invoke (c : Site) (source : Option (View p tree)) (env : Env) (n : Nat) : M W Val :=
  c.invokeWith (callFn (n + 2 + c.pre.length)) source env n

theorem invokeWith_stock (c : Site) (next : Call W) (env : Env) (n : Nat) :
    c.invokeWith (p := p) (tree := tree) next none env n =
      callSite next (n + 2 + c.pre.length) env c.expr := by
  unfold Site.invokeWith Site.expr
  rw [callSite, split_args env c.pre _ (n + 1)]
  simp only [ImplicitSource.checked_eq, ImplicitSource.stock, evalArgs, Expr.argument, Bool.false_eq_true, ↓reduceIte,
    pure_bind, List.cons_append, List.nil_append, bind_assoc]

theorem invoke_stock (c : Site) (env : Env) (n : Nat) :
    c.invoke (W := W) (p := p) (tree := tree) none env n =
      evalExpr (n + 2 + c.pre.length + 1) env c.expr := by
  rw [Site.invoke, invokeWith_stock, callSite_stock]

/-- Below the depth needed to reach conversion, keep stock exhaustion
and any earlier effects or abrupt completion. -/
def Site.run (c : Site) (source : Option (View p tree)) (env : Env) (fuel : Nat) : M W Val :=
  if c.pre.length + 3 ≤ fuel then c.invoke source env (fuel - (c.pre.length + 3))
  else evalExpr fuel env c.expr

theorem stock (c : Site) (env : Env) (fuel : Nat) :
    c.run (W := W) (p := p) (tree := tree) none env fuel = evalExpr fuel env c.expr := by
  unfold Site.run
  split
  · rw [invoke_stock, show fuel - (c.pre.length + 3) + 2 + c.pre.length + 1 = fuel by omega]
  · rfl

/-- An abrupt conversion preserves all changes made so far. Neither the
remaining arguments nor the captured callee can see control again. -/
theorem conversion_throwWith (c : Site) (next : Call W) (source : Option (View p tree)) (env : Env) (n : Nat)
    {s t u v : State W} {f error : Val} {xs : List Val}
    (callee : evalExpr (n + 2 + c.pre.length) env c.callee s = .ok f t)
    (earlier : evalArgs (n + 2 + c.pre.length) env c.pre t = .ok xs u)
    (raised : ImplicitSource.binary source n env c.op c.left c.right u = .throw error v) :
    c.invokeWith next source env n s = .throw error v := by
  simp only [Site.invokeWith, ImplicitSource.checked_eq, directExprCall, M.bind_apply, callee, earlier, raised]

theorem conversion_throw (c : Site) (source : Option (View p tree)) (env : Env) (n : Nat)
    {s t u v : State W} {f error : Val} {xs : List Val}
    (callee : evalExpr (n + 2 + c.pre.length) env c.callee s = .ok f t)
    (earlier : evalArgs (n + 2 + c.pre.length) env c.pre t = .ok xs u)
    (raised : ImplicitSource.binary source n env c.op c.left c.right u = .throw error v) :
    c.invoke source env n s = .throw error v :=
  conversion_throwWith c (callFn (n + 2 + c.pre.length)) source env n callee earlier raised

theorem invoke_frame {G r R cells A} (away : Away r R A)
    (fresh : ∀ a : Addr, Runs G r a.region → A (.obj a) ∧ A (.cell a))
    (roots : ∀ i, A (.obj ⟨0, i⟩)) (c : Site) (source : Option (View p tree))
    (env : Env) (safe : Env.Safe A env) (n : Nat) :
    ReachFrame G r R cells A (SafeVal A) (c.invoke (W := W) source env n) := by
  have frames := evaluatorFramesIn W away fresh roots
  have h := frames (n + 2 + c.pre.length)
  unfold Site.invoke Site.invokeWith directExprCall
  simp only [ImplicitSource.checked_eq, bind_assoc, pure_bind]
  apply (h.expr cells env c.callee safe).bind
  intro f hf
  apply (h.args cells env c.pre safe).bind
  intro xs hx
  apply (ImplicitSource.binary_frame away fresh roots source n env safe c.op c.left c.right).bind
  intro x hv
  apply ((frames (n + 1)).args cells env c.rest safe).bind
  intro ys hy
  apply h.call cells f .undef _ hf (fun _ h => by cases h)
  intro v mem
  rcases List.mem_append.mp mem with left | right
  · exact hx v left
  · rcases List.mem_cons.mp right with rfl | rest
    · exact hv
    · exact hy v rest

end EsmSplit.Approaches.Operations.ArgumentSource

end
