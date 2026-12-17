module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.Fragment

public section

namespace CoreJS

variable {W : World}

/-- An inert statement leaves the entire current state intact when it runs. -/
theorem execStmt_inert {env : Env} {st : Stmt} (hst : st.inert = true)
    (n : Nat) (s : State W) : execStmt (n + 1) env st s = .ok .normal s := by
  apply Stmt.inertCases (P := fun row => execStmt (n + 1) env row s = .ok .normal s)
    hst <;> intros <;> rfl

/-- At a fixed budget an inert evaluator action either exhausts fuel in
every state or completes normally in every state. -/
theorem execStmt_inert_action {env : Env} {st : Stmt} (idle : st.inert = true) (n : Nat) :
    (execStmt n env st : M W Flow) = outOfFuel ∨ (execStmt n env st : M W Flow) = pure .normal := by
  cases n with
  | zero => exact .inl rfl
  | succ n => exact .inr (funext (execStmt_inert idle n))

end CoreJS

end
