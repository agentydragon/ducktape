module

public import EsmSplit.CoreJS.MachineUnwindFrame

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

end CoreJS.Machine

end
