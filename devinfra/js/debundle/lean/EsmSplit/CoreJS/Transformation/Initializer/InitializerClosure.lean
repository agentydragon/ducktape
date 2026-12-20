module

public import EsmSplit.CoreJS.Equivalence.UnitAgreement
public import EsmSplit.CoreJS.Equivalence.SyntaxMatch

@[expose] public section

namespace CoreJS.InitializerCallBody

def returnArrow (display : DisplayName) (body : Expr) : Func :=
  .mk display .arrow false [] [.ret body]

theorem agree_of_capture {env closed : Env} {names : List Name}
    (same : env.capture names = closed.capture names) : Agree names env closed := by
  have sameThis := congrArg Env.this same
  have sameHome := congrArg Env.home same
  refine ⟨sameThis, sameHome, fun name mem => ?_⟩
  have vars := congrArg (fun e : Env => e.vars.lookup name) same
  exact ((Agree.capture env names).vars name mem).symm.trans
    (vars.trans ((Agree.capture closed names).vars name mem))

/-- The immutable helper binding resolves to this ordinary closure in the
reached store. Compare captured live binding addresses, not their values. -/
structure ClosureAt {w : World} (s : State w) (env : Env) (body : Expr) (caller : Env) (candidate : Expr) where
  name : Name
  shape : candidate = .call (.var name) []
  addr : Addr
  object : Obj
  display : DisplayName
  closed : Env
  fields : List (PropertyKey × Expr)
  bound : readVar caller name s = .ok (.obj addr) s
  found : s.objAt addr = some object
  plain : object.proxy = none
  code : object.code = some (.closure (returnArrow display body) closed fields)
  captures : Agree body.free env closed

def ClosureAt.check {w : World} (s : State w) (env : Env) (body : Expr) (caller : Env) :
    (candidate : Expr) → Option (ClosureAt s env body caller candidate)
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
            if available : env.capture body.free = closed.capture body.free ∧ o.proxy = none then
              return ⟨name, rfl, a, o, display, closed, fields, by
                simp only [readVar, binding, M.bind_apply, getState, live]
                rfl, atObj, available.2, by rw [sameBody]; exact code, agree_of_capture available.1⟩
            else none
          | _ => none
        | none => none
      | _ => none
  | _ => none

end CoreJS.InitializerCallBody

end
