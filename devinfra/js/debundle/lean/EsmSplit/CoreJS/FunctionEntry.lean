module

public import EsmSplit.CoreJS.Runtime.FunctionOps

@[expose] public section

namespace CoreJS.FunctionEntry

variable {w : World}

/-- Enter a normal function with one simple parameter and no implicit or
declared bindings beyond that parameter. Constructor factories and machine
writers use the same parameter-cell allocation. -/
theorem simpleParameter (label : DisplayName) (self : Bool) (param : Name)
    (body : List Stmt) (site : Option (Nat × Nat)) (closed : Env) (arg : Val)
    (noArguments : (freeStmts body).contains "arguments" = false)
    (noTarget : (freeStmts body).contains newTargetName = false)
    (noVars : varNamesOf body = []) (noLexical : lexDecls body = [])
    (noFunctions : funDecls body = []) :
    enterFunction (W := w) (.mk label .normal self [param] body site) closed .undef [arg] .undef =
      (newCell (W := w) { value := some arg, mutable := true } >>= fun cell =>
        pure { closed with this := .undef, vars := (param, cell) :: closed.vars }) := by
  have noArguments' : "arguments" ∉ freeStmts body := by
    simpa only [List.contains_eq_mem, decide_eq_false_iff_not] using noArguments
  have noTarget' : newTargetName ∉ freeStmts body := by
    simpa only [List.contains_eq_mem, decide_eq_false_iff_not] using noTarget
  simp [enterFunction, strictArgumentsBindings, newTargetBindings,
    parameterBindings, fixedParameterBindings, declare, enterBlock,
    noArguments', noTarget', noVars, noLexical, noFunctions,
    newCells, pure_bind, Func.kind, Func.params, Func.body, FuncKind.isArrow]

end CoreJS.FunctionEntry

end
