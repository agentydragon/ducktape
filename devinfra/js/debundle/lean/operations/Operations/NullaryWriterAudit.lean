module

public import Operations.NullaryWriter
public import EsmSplit.CoreJS.Eval

public section

namespace EsmSplit.Approaches.Operations.NullaryWriter

open CoreJS CoreJS.LinkedBehavior

theorem incrementEval {s : State w} {env : Env} {x : Name} {cell : Addr} {old : Float}
    (bound : env.vars.lookup x = some cell) (live : s.cellAt cell = some ⟨some (.num old), true⟩)
    (delta : Float) (n : Nat) :
    evalExpr n env (.assignOp (.var x) .add (.num delta)) s =
      if n < 2 then .fuel else .ok (.num (old+delta)) (s.assign cell (.num (old+delta))) := by
  match n with
  | 0 | 1 => rfl
  | k+2 =>
    rw [ite_eq_right (by omega)]
    have read : readVar env x s = .ok (.num old) s := by
      simp only [readVar, bound, M.bind_apply, getState, live]; rfl
    change ((readVar env x >>= fun prior => do
      let v ← applyBinary (callFn (k+1)) .add prior (.num delta)
      writeVar env x v
      pure v) s) = _
    rw [M.bind_apply, read]
    change (writeVar env x (.num (old+delta)) >>= fun _ => pure (.num (old+delta) : Val)) s = _
    rw [M.bind_apply, SharedPrefix.writeLive bound live]
    rfl

theorem Checked.eval (c : Checked s f) (w : World) (d : Display) (fuel : Nat) :
    callFn fuel f .undef [] (linkState w d s) =
      if fuel < c.evalCost then .fuel else .ok c.value (linkState w d c.post) := by
  let t := linkState w d s
  let env := {c.closed with this := Val.undef}
  let newVal := Val.num (c.old+c.delta)
  cases fuel with
  | zero => rfl
  | succ n =>
    refine Eq.trans (congrArg (fun a => callFn (n+1) a .undef [] (linkState w d s)) c.receiver) ?_
    rw [callFn_local (show t.objAt c.fn = _ from c.found) c.plain c.code rfl rfl]
    change (enterFunction _ c.closed .undef [] >>= fun inner =>
      execStmts n inner (body c.x c.delta c.result) >>= Flow.functionResult) t = _
    rw [c.entry w, pure_bind]
    match n with
    | 0 | 1 | 2 | 3 => rfl
    | k+4 =>
      rw [ite_eq_right (show ¬ k+4+1 < c.evalCost by unfold Checked.evalCost; omega)]
      have update : execStmt (k+3) env (.expr (.assignOp (.var c.x) .add (.num c.delta))) t =
          .ok .normal (t.assign c.cell newVal) := by
        have step := incrementEval (s := t) (env := env) c.bound c.live c.delta (k+2)
        rw [ite_eq_right (by omega)] at step
        change ((evalExpr (k+2) env (.assignOp (.var c.x) .add (.num c.delta)) >>= fun _ => pure Flow.normal) t) = _
        rw [M.bind_apply, step]; rfl
      change (continueBody (execStmt (k+3) env _) (execStmts (k+3) env [.ret (.num c.result)])
        >>= Flow.functionResult) t = _
      simp only [continueBody, M.bind_apply, update]
      rfl

end EsmSplit.Approaches.Operations.NullaryWriter
