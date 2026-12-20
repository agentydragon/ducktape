module

public import EsmSplit.CoreJS.FunctionEntry
public import EsmSplit.CoreJS.Modules.LinkWorld

public section

namespace CoreJS.FunctionEntry

open LinkedBehavior

/-- Transfer a checked entry in the caller's region. An extra argument creates
no binding; a simple parameter keeps its actual cell in the returned state. -/
theorem enter_from_probe (w : World) (display : Display)
    {label : DisplayName} {self : Bool} {params : List Name} {body : List Stmt}
    {site : Option (Nat × Nat)} {closed : Env} {arg : Val} {s : State World.probe}
    {inner : Env} {post : State World.probe}
    (arity : params = [] ∨ ∃ p, params = [p])
    (noArguments : (freeStmts body).contains "arguments" = false)
    (noTarget : (freeStmts body).contains newTargetName = false)
    (noVars : varNamesOf body = []) (noLexical : lexDecls body = [])
    (noFunctions : funDecls body = [])
    (entered : enterFunction (.mk label .normal self params body site) closed .undef [arg] .undef s =
      .ok inner post) :
    enterFunction (.mk label .normal self params body site) closed .undef [arg] .undef
        (linkState w display s) = .ok inner (linkState w display post) := by
  have transfer : WorldIndependent w display
      (enterFunction (.mk label .normal self params body site) closed .undef [arg] .undef)
      (enterFunction (.mk label .normal self params body site) closed .undef [arg] .undef) := by
    rcases arity with rfl | ⟨param, rfl⟩
    · have noArguments' : "arguments" ∉ freeStmts body := by
        simpa only [List.contains_eq_mem, decide_eq_false_iff_not] using noArguments
      have noTarget' : newTargetName ∉ freeStmts body := by
        simpa only [List.contains_eq_mem, decide_eq_false_iff_not] using noTarget
      simp [enterFunction, strictArgumentsBindings, newTargetBindings,
        parameterBindings, fixedParameterBindings, declare, enterBlock,
        noArguments', noTarget', noVars, noLexical, noFunctions,
        newCells, pure_bind, Func.kind, Func.params, Func.body, FuncKind.isArrow]
      exact wi_pure _ _
    · simp only [simpleParameter label self param body site closed arg noArguments noTarget
        noVars noLexical noFunctions]
      exact (wi_newCell w _).bind fun _ => wi_pure w _
  rw [transfer s, entered]
  rfl

end CoreJS.FunctionEntry

end
