module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.GuardedPropertyWrite

@[expose] public section

namespace CoreJS

/-- The conditional body of esbuild's normal-property helper. Re-reading the
three parameters is effect-free in this frame. A live negative lookup selects
the assignment, independent of the code in the other branch. -/
theorem eval_guardedPropertyWrite {s : State W} {env : Env} {receiver : Addr} {o : Obj}
    {key : String} {v : Val} {baseName keyName valueName : Name}
    (base : readVar env baseName s = .ok (.obj receiver) s)
    (name : readVar env keyName s = .ok (.str key) s)
    (value : readVar env valueName s = .ok v s)
    (present : s.objAt receiver = some o) (ordinary : o.array = false) (noView : o.integerView = none) (extensible : o.extensible = true)
    (unsealed : W.sealedBy receiver = none)
    (allows : s.rootAllowsOwnData receiver key v)
    (absent : hasProp (.str key) (.obj receiver) s = .ok (.bool false) s)
    (ordinaryMiss : missingIntegerIndexOwner s receiver (.str key) = none)
    (otherBranch : Expr) (n : Nat) :
    evalExpr (n + 4) env (.cond (.hasProp (.var keyName) (.var baseName)) otherBranch
      (.assign (.member (.var baseName) (.var keyName)) (.var valueName))) s =
      .ok v (s.withOwnData receiver key v) := by
  have guardResult : evalExpr (n + 3) env (.hasProp (.var keyName) (.var baseName)) s =
      .ok (.bool false) s := by
    simp only [evalExpr, M.bind_apply, name, base, absent]
  rw [evalExpr_cond, guardResult]
  change evalExpr (n + 3) env (.assign (.member (.var baseName) (.var keyName)) (.var valueName)) s = _
  have target : evalTarget (n + 2) env (.member (.var baseName) (.var keyName)) s =
      .ok (.prop (.obj receiver) (.str key)) s := by
    rw [evalTarget]
    simp only [M.bind_apply, evalExpr, base, name]
    rfl
  have rhs : evalExpr (n + 2) env (.var valueName) s = .ok v s := value
  rw [evalExpr]
  simp only [M.bind_apply, target, rhs, putRef,
    setProp_after_absent present ordinary noView extensible unsealed absent ordinaryMiss _ _ allows]
  rfl

end CoreJS

end
