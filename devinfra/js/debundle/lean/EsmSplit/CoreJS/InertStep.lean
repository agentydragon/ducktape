module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.Fragment

public section

namespace CoreJS

variable {W : World}

/-- An inert statement leaves the entire current state intact when it runs. -/
theorem execStmt_inert {env : Env} {st : Stmt} (hst : st.inert = true)
    (n : Nat) (s : State W) : execStmt (n + 1) env st s = .ok .normal s := by
  cases st with
  | «opaque» code decls funs free run =>
    cases decls with
    | cons => simp [Stmt.inert] at hst
    | nil =>
      cases run with
      | world => simp [Stmt.inert] at hst
      | closures fns =>
        cases fns with
        | cons => simp [Stmt.inert] at hst
        | nil =>
          unfold execStmt; rfl
  | _ =>
    first
    | (unfold execStmt; rfl)
    | simp [Stmt.inert] at hst

end CoreJS

end
