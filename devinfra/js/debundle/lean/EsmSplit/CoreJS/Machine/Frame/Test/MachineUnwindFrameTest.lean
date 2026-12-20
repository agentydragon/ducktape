module

public import EsmSplit.CoreJS.Machine.Frame.MachineUnwindFrame

public section

namespace CoreJS.Machine

variable {W : World} (n : Nat) (reason : Val) (s : State W)
  (env : Env) (kind : DeclKind) (remaining : List (Option BindingPattern))

-- An exhausted binding iterator has no return method to invoke. The
-- remaining bindings must not run after a failing element.
theorem exhaustedBindingRethrows :
    run (n + 2) (.raise reason, [.bindElemGuard env kind remaining none none]) s =
      .throw reason s := rfl

-- The guard drops only itself. A surrounding catch can still recover.
theorem exhaustedBindingCaught (handler : Stmt) :
    run (n + 2) (.raise reason,
      [.bindElemGuard env kind remaining none none, .catch env none handler]) s =
      run n (.stmt env handler, []) s := rfl

/-- Assignment preserves an arbitrary saved reference (including super) across evaluation of the RHS. -/
theorem assignmentSavesRef {G r R cells A} (h : Hooks W) (out : Ret) (rhs : Expr)
    (he : Env.Safe A env) (ok : ResultSafe A out) :
    ReachFrame G r R cells A (ConfigSafe A) (resume h out (.assignTarget env rhs)) := by
  simp only [resume]
  apply ok.safeRef_frame.bind
  intro ref safe
  machine_next_safe

/-- Resuming an argument tail preserves both the saved prefix and the returned arguments. -/
theorem argTailSavesValues {G r R cells A} (h : Hooks W) (out : Ret) (vs : List Val)
    (saved : ∀ n ∈ CoreJS.Frame.nodes (.argTail vs), A n) (ok : ResultSafe A out) :
    ReachFrame G r R cells A (ConfigSafe A) (resume h out (.argTail vs)) := by
  simp only [resume]
  apply ok.vals_frame.bind
  intro tail safe
  machine_next_safe

end CoreJS.Machine

end
