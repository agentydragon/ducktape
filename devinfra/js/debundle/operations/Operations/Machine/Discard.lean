module

public import Operations.Machine.Scope.Check

public section

namespace EsmSplit.Approaches.Operations.Discard

open CoreJS

/-- The comma operator discards a primitive literal without changing state
or the saved continuation. The right operand may stop in any way. -/
theorem literal {a : Expr} {v : Val} (hit : a.literalValue? = some v)
    (env : Env) (e : Expr) (ks : List Machine.Frame) (n : Nat) :
    (Machine.run (n + 3) (.expr env (.seq a e), ks) : M w Machine.Ret) =
      Machine.run n (.expr env e, ks) := by
  cases a <;> simp only [Expr.literalValue?, reduceCtorEq] at hit <;> rfl

/-- Lifting a statement law additionally needs ordinary entry: a top-level
await may suspend before running its expression. -/
theorem statement {a e : Expr} {v : Val} (hit : a.literalValue? = some v)
    (enters : MachineScope.enters e = true) (env : Env) (n : Nat) :
    (Machine.execStmt (n+3) env (.expr (.seq a e)) : M w Flow) =
      Machine.execStmt n env (.expr e) := by
  cases n with
  | zero => cases a <;> simp only [Expr.literalValue?, reduceCtorEq] at hit <;> rfl
  | succ n =>
    unfold Machine.execStmt
    rw [MachineScope.enterExpr e enters, MachineScope.enterExpr (.seq a e) rfl, literal hit]

end EsmSplit.Approaches.Operations.Discard
end
