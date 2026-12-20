module

public import EsmSplit.CoreJS.Syntax

@[expose] public section

/-! The same captured binding and declaration for direct and nested callbacks. -/

namespace CoreJS.RetainedCallback

def reader : Func :=
  .mk (.binding ⟨1, "read"⟩) .normal false [] [.ret (.var "value")]

end CoreJS.RetainedCallback

namespace CoreJS.CallbackInitialization

def message := "cannot access 'value' before initialization"

def declaration := Stmt.decl .let_ "value" (.bool false)

end CoreJS.CallbackInitialization

end
