import EsmSplit.CoreJS.ReadyInitializer

/-! Statements that cannot throw from any state, so running one ahead of the
units it follows in the source cannot suppress their effects. The operations
CLI checks this shape before it reorders an executable unit. -/

namespace CoreJS

variable {W : World}

/-- An inert statement, or a lexical declaration of a ready initializer that reads no binding. -/
def Stmt.quietAhead : Stmt → Bool
  | .decl kind _ e => kind != .var && e.ready && e.allocOnly && e.readsNow.isEmpty
  | st => st.inert

theorem quietAhead_noThrow {st : Stmt} (h : st.quietAhead = true) (n : Nat) (env : Env)
    (s : State W) : (execStmt n env st s).NoThrow := by
  cases n with
  | zero => unfold execStmt; trivial
  | succ n =>
    cases st <;> simp only [Stmt.quietAhead, Stmt.inert, Bool.false_eq_true] at h
    case decl kind x e =>
      simp only [Bool.and_eq_true, bne_iff_ne, ne_eq, List.isEmpty_iff] at h
      exact decl_noThrow h.1.1.1 h.1.1.2 h.1.2 (n + 1) env s (by simp [Initialized, h.2])
    case varDecl | funDecl => unfold execStmt; trivial
    case «opaque» code decls funs free action =>
      split at h <;> simp_all
      unfold execStmt
      exact noThrow_bind (by unfold initClosures; trivial) fun _ _ _ => noThrow_pure _ _

end CoreJS
