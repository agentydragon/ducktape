module

public import EsmSplit.CoreJS.Eval

@[expose] public section

namespace CoreJS

/-- The value of a primitive literal. Evaluating one reads and writes nothing. -/
def Expr.literalValue? : Expr → Option Val
  | .undef => some .undef
  | .null => some .null
  | .bool b => some (.bool b)
  | .num x => some (.num x)
  | .str s => some (.str s)
  | _ => none

theorem evalExpr_literalValue {W : World} {e : Expr} {x : Val} (h : e.literalValue? = some x)
    (n : Nat) (env : Env) : (evalExpr (n + 1) env e : M W Val) = pure x := by
  cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at h <;> subst h <;>
    rfl

/-- `.seq .undef e` is the fuel-matched stand-in for a two-step read such as `o.k`. -/
theorem evalExpr_paddedLiteral {W : World} {e : Expr} {x : Val} (h : e.literalValue? = some x)
    (n : Nat) (env : Env) : (evalExpr (n + 1 + 1) env (.seq .undef e) : M W Val) = pure x := by
  cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at h <;> subst h <;>
    rfl

/-- Add one sequence for each proven own lookup to reproduce its evaluator depth. -/
def paddedValue : Nat → Expr → Expr
  | 0, e => e
  | n + 1, e => .seq .undef (paddedValue n e)

theorem evalExpr_paddedValue (literal : e.literalValue? = some v) (hops fuel : Nat) (env : Env) (s : State w) :
    evalExpr fuel env (paddedValue hops e) s = if hops + 1 ≤ fuel then .ok v s else .fuel := by
  induction hops generalizing fuel with
  | zero =>
    cases fuel with
    | zero => rfl
    | succ n => exact congrFun (evalExpr_literalValue literal n env) s
  | succ hops ih =>
    match fuel with
    | 0 => rfl
    | 1 => simp only [show ¬ hops + 1 + 1 ≤ 1 by omega, ite_false]; rfl
    | n + 2 =>
      change evalExpr (n + 1) env (paddedValue hops e) s = _
      simpa only [Nat.succ_le_succ_iff] using ih (n + 1)

end CoreJS

end
