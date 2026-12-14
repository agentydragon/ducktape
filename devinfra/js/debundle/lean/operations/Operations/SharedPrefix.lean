module

public import EsmSplit.CoreJS.ConstantCallSwap
public import EsmSplit.CoreJS.Machine

@[expose] public section

namespace EsmSplit.Approaches.Operations.SharedPrefix

open CoreJS CoreJS.Machine

variable {w : World}

private theorem constant {s : State w} {a : Addr} {o : Obj} {name : DisplayName}
    {site : Option (Nat × Nat)} {self : Bool} {value : Float} {closed : Env}
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (n : Nat) :
    Machine.call true (n+10) (.obj a) .undef [] s = .ok (.num value) s := by
  simp only [Machine.call, dispatch, continuation?, getState, found, Option.bind_some, code,
    dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, plain,
    M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
  rfl

private theorem finish (env : Env) (x : Name) (v : Val) (n : Nat) :
    (Machine.run true (n+3) (.ret (.val v), [.declStmt env .const x]) >>= Ret.flow? : M w Flow) =
      (initVar env x v >>= fun _ => pure .normal) := by
  let complete (m : M w Unit) :=
    (Next.over [] <$> guarded (do m; give (.flow .normal))) >>=
      Machine.run true (n+2) >>= Ret.flow?
  change complete (initVar env x v) = _
  generalize initVar env x v = m
  funext s
  simp only [complete, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s <;> rfl

private theorem value_ok {s : State w} {m : M w Val} {v : Val} (ok : m s = .ok v s)
    (k : List Frame) :
    (Next.over k <$> guarded (do give (.val (← m)))) s = .ok (.ret (.val v), k) s := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, ok]
  rfl

theorem direct {s : State w} {a src : Addr} {o : Obj} {env : Env} {f : Name}
    {name : DisplayName} {site : Option (Nat × Nat)} {self mutable : Bool} {value : Float} {closed : Env}
    (linked : env.vars.lookup f = some src)
    (cell : s.cellAt src = some ⟨some (.obj a), mutable⟩)
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (x : Name) (n : Nat) :
    Machine.execStmt true (n+16) env (.decl .const x (.call (.var f) [])) s =
      execStmt 6 env (.decl .const x (.call (.var f) [])) s := by
  have read : readVar env f s = .ok (.obj a) s := by
    simp only [readVar, linked, M.bind_apply, getState, cell]
    rfl
  have called := constant found plain code n
  have ordinary := ConstantCallSwap.callResult found plain code 4
  let stack := [Frame.declStmt env .const x]
  change ((Next.over (.callCallee env [] :: stack) <$> guarded (do give (.val (← readVar env f)))) >>=
    Machine.run true (n+13) >>= Ret.flow?) s = _
  simp only [M.bind_apply, value_ok read]
  change ((Next.over stack <$> guarded (do give (.val (← Machine.call true (n+10) (.obj a) .undef [])))) >>=
    Machine.run true (n+10) >>= Ret.flow?) s = _
  simp only [M.bind_apply, value_ok called]
  have done := congrFun (finish (w := w) env x (.num value) (n+7)) s
  simp only [M.bind_apply] at done
  rw [done]
  simp only [CoreJS.execStmt, evalExpr, directExprCall, evalArgs, M.bind_apply, read,
    pure_bind, ordinary]
  rfl

end EsmSplit.Approaches.Operations.SharedPrefix
