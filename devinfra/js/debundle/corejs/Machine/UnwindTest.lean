module

import CoreJS.Machine.Basic

/-! What the machine does with a pending exception or return at a guard, for every state. -/

namespace CoreJS.Machine

variable {W : World} (n : Nat) (reason value : Val) (s : State W)
  (env : Env) (kind : DeclKind) (remaining : List (Option BindingPattern))

-- An exhausted binding iterator has no return method to invoke. The
-- remaining bindings must not run after a failing element.
example :
    run (n + 2) (.raise reason, [.bindElemGuard env kind remaining none none]) s =
      .throw reason s := rfl

-- The guard drops only itself. A surrounding catch can still recover.
example (handler : Stmt) :
    run (n + 2) (.raise reason,
      [.bindElemGuard env kind remaining none none, .catch env none handler]) s =
      run n (.stmt env handler, []) s := rfl

-- A completed finalizer restores the exception saved by the body.
example :
    run (n + 2) (.ret (.flow .normal), [.afterFinally (.error reason)]) s =
      .throw reason s := rfl

-- Returning from that same finalizer replaces the saved exception.
example :
    run (n + 2) (.ret (.flow (.ret value)), [.afterFinally (.error reason)]) s =
      .ok (.flow (.ret value)) s := rfl

end CoreJS.Machine
