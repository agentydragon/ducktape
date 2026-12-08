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

end CoreJS

end
