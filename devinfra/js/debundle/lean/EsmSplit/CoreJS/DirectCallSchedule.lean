module

public import EsmSplit.CoreJS.Schedule

@[expose] public section

namespace CoreJS.DirectCallSchedule

variable {W : World}

/-- Open the outer call in `const x = f(...args)` and `f(...args);`. CoreJS
evaluates the callee and arguments, including any nested calls. Only a
declaration binds the return value. -/
def step (dispatch : Nat → Call W) (fuel id : Nat) (stmt : Stmt) (env : Env) : M W Flow :=
  inRegion id <| match fuel, stmt with
  | n + 2, .decl .const x (.call f args) => do
      let v ← directExprCall (dispatch n) (evalExpr n env f) (evalArgs n env args)
      initVar env x v
      pure .normal
  | n + 2, .expr (.call f args) => do
      let _ ← directExprCall (dispatch n) (evalExpr n env f) (evalArgs n env args)
      pure .normal
  | _, _ => execStmt fuel env stmt

/-- Each handled call may change the complete state, reenter CoreJS, return a
value or throw. The remaining linked units execute in the successor state. -/
def run (dispatch : Nat → Call W) (fuel : Nat) (units : List LinkedUnit) : M W Unit :=
  units.foldr (fun u next => step dispatch fuel u.id u.stmt u.env >>= fun _ => next) (pure ())

theorem run_cons (dispatch : Nat → Call W) (fuel : Nat) (u : LinkedUnit) (rest : List LinkedUnit) :
    run dispatch fuel (u :: rest) =
      (step dispatch fuel u.id u.stmt u.env >>= fun _ => run dispatch fuel rest) := rfl

private theorem step_same (dispatch : Nat → Call W) (fuel id : Nat) (stmt : Stmt)
    {env env' : Env} (agree : Agree stmt.free env env') :
    step dispatch fuel id stmt env = step dispatch fuel id stmt env' := by
  unfold step
  split
  next n x f args =>
    simp only [Stmt.free, Expr.free] at agree
    rw [(same n).expr env env' f (agree.mono fun a h => by simp [h]),
      (same n).args env env' args (agree.mono fun a h => by simp [h])]
    exact congrArg (inRegion id) (M.bind_congr rfl fun v => by
      rw [initVar_agree (agree.vars x (by simp)) v])
  next n f args =>
    simp only [Stmt.free, Expr.free] at agree
    rw [(same n).expr env env' f (agree.mono fun a h => by simp [h]),
      (same n).args env env' args (agree.mono fun a h => by simp [h])]
  next => exact runUnit_agree agree _ _

/-- Order, code and the lexical bindings of each unit suffice for the whole
continuation, for every common dispatch and every initial state. -/
theorem run_same (dispatch : Nat → Call W) (fuel : Nat) {before after : List LinkedUnit}
    (units : SameUnits before after) : run dispatch fuel before = run dispatch fuel after := by
  induction units with
  | nil => rfl
  | @cons u v _ _ h _ tail =>
    obtain ⟨id, stmt, env⟩ := u
    obtain ⟨id', stmt', env'⟩ := v
    obtain ⟨ids, stmts, agree⟩ := h
    dsimp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at ids stmts agree
    subst id'
    subst stmt'
    rw [run_cons, run_cons]
    exact M.bind_congr (step_same dispatch fuel id stmt agree) fun _ => tail

private theorem step_callFn (fuel id : Nat) (stmt : Stmt) (env : Env) :
    step (W := W) callFn fuel id stmt env = runUnit fuel env id stmt := by
  unfold step
  split <;> rfl

/-- Specializing dispatch to `callFn` recovers the production evaluator at
every fuel, including bounds exhausted before callee or argument resolution. -/
theorem run_callFn (fuel : Nat) (units : List LinkedUnit) :
    run (W := W) callFn fuel units = runUnits fuel units := by
  induction units with
  | nil => rfl
  | cons u _ ih =>
    obtain ⟨id, stmt, env⟩ := u
    rw [run_cons, step_callFn, ih]; rfl

end CoreJS.DirectCallSchedule

end
