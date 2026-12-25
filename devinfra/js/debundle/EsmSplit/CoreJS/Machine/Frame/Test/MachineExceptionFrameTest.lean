module

public import EsmSplit.CoreJS.Machine.Frame.MachineExceptionFrame

public section

namespace CoreJS.Machine

variable {W : World} (n : Nat) (reason value : Val) (s : State W)

-- A completed finalizer restores the exception saved by the body.
theorem finallyRestoresThrow :
    run (n + 2) (.ret (.flow .normal), [.afterFinally (.error reason)]) s =
      .throw reason s := rfl

-- Returning from that same finalizer replaces the saved exception.
theorem finallyOverridesThrow :
    run (n + 2) (.ret (.flow (.ret value)), [.afterFinally (.error reason)]) s =
      .ok (.flow (.ret value)) s := rfl

end CoreJS.Machine

end
