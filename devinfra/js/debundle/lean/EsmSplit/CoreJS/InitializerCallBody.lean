import EsmSplit.CoreJS.HiddenRegion
import EsmSplit.CoreJS.LinkedPivotCheck
import EsmSplit.CoreJS.Scope
import EsmSplit.CoreJS.SyntaxMatch

/-! A reached-state rule for invoking an initializer through an already linked
zero-parameter arrow. The returned expression still evaluates in the
initializer's region. The arrow's empty frame leaves all allocation addresses
unchanged, including when the expression reenters the world. -/

namespace CoreJS.InitializerCallBody

open LinkedBehavior

private def returnArrow (display : DisplayName) (body : Expr) : Func :=
  .mk display .arrow false [] [.ret body]

private theorem arrowRun {w : World} (display : DisplayName) (closed : Env) (body : Expr) (n : Nat) :
    runLocalCall (W := w) (execStmts (n + 2)) (returnArrow display body) closed .undef [] =
      evalExpr n closed body := by
  have enter : enterFunction (W := w) (returnArrow display body) closed .undef [] = pure closed := by
    cases closed
    rfl
  simp only [runLocalCall, ordinaryCallBody, enter, M.pure_bind]
  change (execStmts (n + 2) closed [.ret body] >>= Flow.functionResult : M w Val) = _
  have ret : (Flow.ret <$> evalExpr n closed body : M w Flow) =
      (evalExpr n closed body >>= fun v => pure (.ret v)) := rfl
  funext s
  simp only [execStmts, execStmt, continueBody, ret, M.bind_apply, Flow.functionResult]
  cases evalExpr (W := w) n closed body s <;> rfl

private theorem callArrowAt {w : World} {s : State w} {a : Addr} {o : Obj} (atObj : s.objAt a = some o)
    {display : DisplayName} {closed : Env} {body : Expr} {fields}
    (code : o.code = some (.closure (returnArrow display body) closed fields)) (n : Nat) :
    callFn (n + 3) (.obj a) .undef [] s = evalExpr n closed body s := by
  have get : getObj a s = .ok o s := by simp [getObj, atObj]
  simp only [callFn, dispatchCall, dispatchCallWithDeferred, M.bind_apply, get, code, returnArrow]
  exact congrFun (arrowRun display closed body n) s

private theorem agree_of_capture {env closed : Env} {names : List Name}
    (same : env.capture names = closed.capture names) : Agree names env closed := by
  have sameThis := congrArg Env.this same
  have sameHome := congrArg Env.home same
  refine ⟨sameThis, sameHome, fun name mem => ?_⟩
  have vars := congrArg (fun e : Env => e.vars.lookup name) same
  simpa only [Env.capture, lookup_filterMap, List.mem_eraseDups, mem, ite_true] using vars

/-- The live arrow runs precisely the original expression. This compares all
outcomes and the entire state at the stated fuel offset. In particular it does
not evaluate a callee, argument or method receiver before the original site. -/
theorem evalAt {w : World} {s : State w} {env caller closed : Env} {body : Expr}
    {name : Name} {display : DisplayName} {a : Addr} {o : Obj} {fields}
    (bound : readVar caller name s = .ok (.obj a) s)
    (atObj : s.objAt a = some o)
    (code : o.code = some (.closure (returnArrow display body) closed fields))
    (captures : Agree body.free env closed) (n : Nat) :
    evalExpr (n + 4) caller (.call (.var name) []) s = evalExpr n env body s := by
  rw [(same n).expr env closed body captures]
  simp only [evalExpr, evalArgs, directExprCall, M.bind_apply, bound]
  exact callArrowAt atObj code n

/-- Check the actual wrapper call and its live cell, closure body, and captures
at a reached state. This rule does not establish how the wrapper was linked or
what source bytes the candidate executes. -/
def checkExprAt? {w : World} (s : State w) (env : Env) (body : Expr) (caller : Env) :
    (candidate : Expr) → Option (PLift (∀ n,
      evalExpr (n + 4) caller candidate s = evalExpr n env body s))
  | .call (.var name) [] =>
    match binding : caller.vars.lookup name with
    | none => none
    | some cell =>
      match live : s.cellAt cell with
      | some ⟨some (.obj a), false⟩ =>
        match atObj : s.objAt a with
        | some o =>
          match code : o.code with
          | some (.closure (.mk display .arrow false [] [.ret returned]) closed fields) => do
            let ⟨sameBody⟩ ← SyntaxMatch.exprEq body returned
            if captures : env.capture body.free = closed.capture body.free then
              return ⟨fun n => by
                have bound : readVar caller name s = .ok (.obj a) s := by
                  simp only [readVar, binding, M.bind_apply, getState, live]
                  rfl
                have original : o.code = some (.closure (returnArrow display body) closed fields) := by
                  rw [sameBody]; exact code
                exact evalAt bound atObj original (agree_of_capture captures) n⟩
            else none
          | _ => none
        | none => none
      | _ => none
  | _ => none

private theorem declarationAt {w : World} {s : State w} {env caller : Env} {body candidate : Expr}
    {kind : DeclKind} {name : Name} (dest : env.vars.lookup name = caller.vars.lookup name)
    (n : Nat) (result : evalExpr (n + 4) caller candidate s = evalExpr n env body s) :
    execStmt (n + 5) caller (.decl kind name candidate) s =
      execStmt (n + 1) env (.decl kind name body) s := by
  cases kind <;> simp only [execStmt, M.bind_apply, result]
  all_goals
    cases evalExpr n env body s
    <;> first | rfl | simp only [writeVar_agree dest, initVar_agree dest]

/-- Check a declaration at its original unit identity. The declaration still
initializes the original binding, and an abrupt result precedes that write. -/
def checkUnitAt? {w : World} (s : State w) : (source candidate : LinkedUnit) →
    Option (PLift (∀ n, runUnit (n + 5) candidate.env candidate.id candidate.stmt s =
      runUnit (n + 1) source.env source.id source.stmt s))
  | (id, .decl kind name body, env), (id', .decl kind' name' call, caller) => do
    if equal : id = id' ∧ kind = kind' ∧ name = name' then
      if dest : env.vars.lookup name = caller.vars.lookup name' then
        let ⟨evaluate⟩ ← checkExprAt? { s with region := id + 1 } env body caller call
        return ⟨fun n => by
          obtain ⟨rfl, rfl, rfl⟩ := equal
          simp only [LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, runUnit, inRegion, M.bind_apply, modifyState]
          rw [declarationAt dest n (evaluate n)]⟩
      else none
    else none
  | _, _ => none

/-- Include the private wrapper row in the candidate's state. The source step,
including callbacks and host requests, must be isolated from that row. On a
normal result its isolation is preserved for the following source units. -/
def checkPrivateUnitAt? {w : World} (s : State w) (q : Nat) (H : Array Obj) (C : Array Binding)
    (source candidate : LinkedUnit) :
    Option (PLift ((∀ n, runUnit (n + 5) candidate.env candidate.id candidate.stmt (s.put q H C) =
      (runUnit (n + 1) source.env source.id source.stmt s).put q H C) ∧
      ∀ n f t, runUnit n source.env source.id source.stmt s = .ok f t → Access [] (Outside q) t)) := do
  let ⟨⟨disjoint, access, isolated⟩⟩ ← checkIsolated? s q [PreparedUnit.ofUnit source]
  have safe : IsolatedUnit q source := isolated source (by simp [PreparedUnit.ofUnit])
  let ⟨wrapped⟩ ← checkUnitAt? (s.put q H C) source candidate
  return ⟨⟨fun n => (wrapped n).trans (unit_restore disjoint safe access H C).1,
    fun n => (unit_restore (n := n) disjoint safe access H C).2⟩⟩

end CoreJS.InitializerCallBody
