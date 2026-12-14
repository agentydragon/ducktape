module

public import EsmSplit.CoreJS.ClassParents
public import EsmSplit.CoreJS.ObjectIdentity

public section

namespace CoreJS.PropertyIdentity

variable {W : World} {s t u : State W} {env : Env} {root convert : Expr}
    {key : String} {a b : Addr} {o : Obj} {w e c : Bool}

/-- A resolved global object and a same-spelled lexical binding have
independent lookup paths. Only an own data descriptor licenses this shortcut.
The global object can also have been saved in a local alias. -/
theorem shadow (n : Nat) {cell : Addr} {localValue : Val} {mutable : Bool}
    (base : evalExpr (n + 1) env root s = .ok (.obj a) s)
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data (.obj b) w e c))
    (binding : env.vars.lookup key = some cell)
    (value : s.cellAt cell = some ⟨some localValue, mutable⟩) :
    evalExpr (n + 2) env (.get root (.str key)) s = .ok (.obj b) s ∧
    evalExpr (n + 2) env (.var key) s = .ok localValue s := by
  constructor
  · rw [evalExpr]
    simp only [readProperty, M.bind_apply, base]
    exact getProp_ownData (callFn (n + 1)) found plain field
  · change readVar env key s = _
    simp only [readVar, binding, M.bind_apply, getState, value]
    rfl

/-- Evaluate the property once, including any inherited getter, then run
the entire remaining argument list. A replacement of either the converter
or the property during that list cannot redirect this call. -/
theorem arguments (n : Nat) (rest : List Expr)
    (callee : evalExpr (n + 3) env convert s = .ok (.host IntrinsicName.object) t)
    (read : evalExpr (n + 2) env (.get root (.str key)) t = .ok (.obj b) u) :
    evalExpr (n + 4) env (.call convert (.get root (.str key) :: rest)) s =
      (do
        let tail ← evalArgs (n + 2) env rest
        callFn (n + 3) (.host IntrinsicName.object) .undef (.obj b :: tail)) u := by
  rw [evalExpr]
  simp only [directExprCall, evalArgs, Expr.argument, Bool.false_eq_true, ↓reduceIte,
    pure_bind, bind_assoc, M.bind_apply, callee, read, List.cons_append, List.nil_append]

/-- Liveness is required in the state after all argument effects. No
classification of the object as a particular constructor is needed. -/
theorem converted (n : Nat) (rest : List Expr) {final : State W} {tail : List Val}
    (callee : evalExpr (n + 3) env convert s = .ok (.host IntrinsicName.object) t)
    (read : evalExpr (n + 2) env (.get root (.str key)) t = .ok (.obj b) u)
    (effects : evalArgs (n + 2) env rest u = .ok tail final)
    (live : final.objAt b = some o) :
    evalExpr (n + 4) env (.call convert (.get root (.str key) :: rest)) s =
      .ok (.obj b) final := by
  rw [arguments n rest callee read, M.bind_apply, effects]
  simp only [callFn_object, List.headD, objectIdentityEligible, live, Option.isSome_some, ↓reduceIte]

end CoreJS.PropertyIdentity

end
