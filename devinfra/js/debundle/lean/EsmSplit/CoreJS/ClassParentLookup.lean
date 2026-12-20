module

public import EsmSplit.CoreJS.OwnDataRead
public import EsmSplit.CoreJS.Runtime.ClassOps

public section

namespace CoreJS

variable {W : World}

/-- An own data `prototype` is found at the first lookup step. Heritage evaluation returns its address without
invoking a getter or changing the state. -/
theorem classParents_ownPrototype {s : State W} {a p : Addr} {o : Obj} {f : Func} {closed : Env}
    {fields : List (PropertyKey × Expr)} {w e c : Bool} (call : Call W) (hObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (hCode : o.code = some (.closure f closed fields)) (hKind : f.kind = .classCtor)
    (hProto : o.props.lookup (PropertyKey.str "prototype") = some (.data (.obj p) w e c)) :
    classParents call (.obj a) s = .ok (a, some p) s := by
  have hConstructor : isConstructor (.obj a) s = .ok true s := by
    simp only [isConstructor, M.bind_apply, getNonProxyObj, hObj, ordinary, Option.isSome_none, Bool.false_eq_true, ↓reduceIte, hCode, hKind] <;> rfl
  have hGet := getProp_ownData call hObj ordinary hProto
  simp only [classParents, classParentsNonNull, M.bind_apply, hConstructor, Bool.not_true,
    Bool.false_eq_true, ↓reduceIte, hGet]
  rfl

end CoreJS
