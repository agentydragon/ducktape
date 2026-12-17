module

public import Operations.ConstantCallPlacement
public import Operations.LexicalExchange
public import EsmSplit.CoreJS.ConstantCallSwap

public section

namespace EsmSplit.Approaches.Operations.ConstantCallPlacement

open CoreJS CoreJS.LinkedBehavior

/-- Once the evaluator has reached the literal RHS, PutValue writes the
same live cell as the machine assignment. -/
private theorem assignEval {s : State w} {env : Env} {x : Name} {dest : Addr} {old v : Val} {rhs : Expr}
    (bound : env.vars.lookup x = some dest) (live : s.cellAt dest = some ⟨some old, true⟩)
    (lit : rhs.literalValue? = some v) (k : Nat) :
    execStmt (k+3) env (.expr (.assign (.var x) rhs)) s = .ok .normal (s.assign dest v) := by
  cases rhs <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
    subst lit <;> simp only [execStmt, evalExpr, evalTarget, pure_bind, putRef, M.bind_apply,
      SharedPrefix.writeLive bound live] <;> rfl

private theorem Write.step {s u next} (write : Write s u next) :
    ∃ cost : Nat, ∀ w d n, unitStep n u (linkState w d s) =
      if n < cost then .fuel else .ok .normal (linkState w d next) := by
  cases write with
  | lexical lex r value => exact ⟨2, LexicalExchange.postWrite r lex value⟩
  | @assign id env x rhs dest old v bound live lit =>
    refine ⟨3, ?_⟩
    intro w d n
    match n with
    | 0 | 1 | 2 => rfl
    | k+3 =>
      rw [ite_eq_right (show ¬k+3 < 3 by omega)]
      change inRegion id (execStmt (k+3) env (.expr (.assign (.var x) rhs))) _ = _
      rw [inRegion_result, assignEval (s := {linkState w d s with region := id+1}) bound live lit] <;> rfl

/-- Interpret the saved resolved call, writes and orientation at the evaluator's own fuel. -/
theorem Exchange.runs {s us vs} (exchange : Exchange s us vs) : ∀ w d n,
    runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  induction exchange with
  | call source target peer sep cell found plain code =>
    intro w d n
    exact (ConstantCallSwap.independent source target peer plain code sep n).swap [] _ ⟨cell, found⟩
  | reverse step ih => exact fun w d n => (ih w d n).symm
  | @prepend s u next us vs write rest ih =>
    obtain ⟨cost, step⟩ := write.step
    intro w d n
    rw [runUnits_cons_apply n u us, runUnits_cons_apply n u vs, step]
    by_cases low : n < cost <;> simp only [low, ↓reduceIte] <;> first | rfl | exact ih w d n
  | ordered step rows ih =>
    exact fun w d n => (ih w d n).trans (congrFun (runUnits_same n rows.same) _)

end EsmSplit.Approaches.Operations.ConstantCallPlacement

end
