module

public import EsmSplit.CoreJS.ConstantCallSwap
public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.Machine

public section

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

/-- Once the initializer returns, the declaration frame performs the binding
operation and propagates its outcome, including a failed assignment. -/
theorem finish (env : Env) (kind : DeclKind) (x : Name) (v : Val) (n : Nat) :
    (Machine.run true (n+3) (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow? : M w Flow) =
      ((if kind == .var then writeVar env x v else initVar env x v) >>= fun _ => pure .normal) := by
  let complete (m : M w Unit) :=
    (Next.over [] <$> guarded (do m; give (.flow .normal))) >>=
      Machine.run true (n+2) >>= Ret.flow?
  have done (m : M w Unit) : complete m = (m >>= fun _ => pure .normal) := by
    funext s
    simp only [complete, map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases m s <;> rfl
  cases kind with
  | var => exact done (writeVar env x v)
  | let_ | «const» => exact done (initVar env x v)

private theorem value_ok {s : State w} {m : M w Val} {v : Val} (ok : m s = .ok v s)
    (k : List Frame) :
    (Next.over k <$> guarded (do give (.val (← m)))) s = .ok (.ret (.val v), k) s := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, ok]
  rfl

/-- The suspending machine itself performs just this initialization, even
with jobs pending. The proof inspects the live callee at the call site. -/
theorem constantInitializer {s : State w} {a src : Addr} {o : Obj} {env : Env} {f : Name}
    {name : DisplayName} {site : Option (Nat × Nat)} {self mutable : Bool} {value : Float} {closed : Env}
    (linked : env.vars.lookup f = some src)
    (cell : s.cellAt src = some ⟨some (.obj a), mutable⟩)
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (x : Name) (n : Nat) :
    Machine.execStmt true (n+16) env (.decl .const x (.call (.var f) [])) s =
      (initVar env x (.num value) >>= fun _ => pure .normal) s := by
  have read : readVar env f s = .ok (.obj a) s := by
    simp only [readVar, linked, M.bind_apply, getState, cell]
    rfl
  have called := constant found plain code n
  let stack := [Frame.declStmt env .const x]
  change ((Next.over (.callCallee env [] :: stack) <$> guarded (do give (.val (← readVar env f)))) >>=
    Machine.run true (n+13) >>= Ret.flow?) s = _
  simp only [M.bind_apply, value_ok read]
  change ((Next.over stack <$> guarded (do give (.val (← Machine.call true (n+10) (.obj a) .undef [])))) >>=
    Machine.run true (n+10) >>= Ret.flow?) s = _
  simp only [M.bind_apply, value_ok called]
  have done := congrFun (finish (w := w) env .const x (.num value) (n+7)) s
  simp only [M.bind_apply] at done
  exact done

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
  have ordinary := ConstantCallSwap.callResult found plain code 4
  rw [constantInitializer linked cell found plain code x n]
  simp only [CoreJS.execStmt, evalExpr, directExprCall, evalArgs, M.bind_apply, read,
    pure_bind, ordinary]
  rfl

/-- Reading a live alias leaves the state intact for the declaration frame. -/
theorem aliasInitializer {s : State w} {env : Env} {f : Name} {v : Val}
    (read : readVar env f s = .ok v s) (kind : DeclKind) (x : Name) (n : Nat) :
    Machine.execStmt true (n+8) env (.decl kind x (.var f)) s =
      ((if kind == .var then writeVar env x v else initVar env x v) >>= fun _ => pure .normal) s := by
  let stack := [Frame.declStmt env kind x]
  change ((Next.over stack <$> guarded (do give (.val (← readVar env f)))) >>=
    Machine.run true (n+6) >>= Ret.flow?) s = _
  simp only [M.bind_apply, value_ok read]
  have done := congrFun (finish (w := w) env kind x v (n+3)) s
  simp only [M.bind_apply] at done
  exact done

private theorem alias {s : State w} {env : Env} {f : Name} {a : Addr}
    (read : readVar env f s = .ok (.obj a) s) (x : Name) (n : Nat) :
    Machine.execStmt true (n+8) env (.decl .const x (.var f)) s =
      CoreJS.execStmt 6 env (.decl .const x (.var f)) s := by
  rw [aliasInitializer read .const x n]
  simp only [CoreJS.execStmt, evalExpr, M.bind_apply, read]
  rfl

open CoreJS.LinkedBehavior

private def Step (ready : State World.probe) (n : Nat) (pre : List LinkedUnit)
    (env : Env) (stmt : Stmt) : Prop :=
  ∀ w d s, CoreJS.runUnits 6 pre (linkState w d ready) = .ok () s →
    ∀ id, Machine.execStmt true (n+8) env stmt {s with region := id} =
      CoreJS.execStmt 6 env stmt {s with region := id}

private def step? (ready : State World.probe) (n : Nat) (pre : List LinkedUnit)
    (env : Env) : (stmt : Stmt) → Option (PLift (Step ready n pre env stmt))
  | .decl .const x (.num v) =>
    some ⟨fun _ _ _ _ _ => congrFun (finish env .const x (.num v) (n+3)) _⟩
  | .decl .const x (.str v) =>
    some ⟨fun _ _ _ _ _ => congrFun (finish env .const x (.str v) (n+3)) _⟩
  | .decl .const x (.var f) => do
    match linked : env.vars.lookup f with
    | some src =>
      match cell : ready.cellAt src with
      | some ⟨some (.obj a), mutable⟩ =>
        if ok : pre.all (CalleeReadPrefix.checkUnit src a) then
          return ⟨by
            intro w d s reached id
            have same := (CalleeReadPrefix.preserves ok reached).1
            have binding : ({s with region := id} : State w).cellAt src =
                some ⟨some (.obj a), mutable⟩ := same.trans cell
            apply alias (a := a) _ x n
            simp only [readVar, linked, M.bind_apply, getState, binding]
            rfl⟩
        else none
      | _ => none
    | _ => none
  | .decl .const x (.call (.var f) []) => do
    match budget : n, linked : env.vars.lookup f with
    | k + 8, some src =>
      match cell : ready.cellAt src with
      | some ⟨some (.obj a), _⟩ =>
        match found : ready.objAt a with
        | some o =>
          match plain : o.proxy, code : o.code with
          | none, some (.closure (.mk _ .normal _ [] [.ret (.num _)] _) _ []) =>
            if ok : pre.all (CalleeReadPrefix.checkUnit src a) then
              return ⟨by
                intro w d s reached id
                have same := CalleeReadPrefix.preserves ok reached
                rw [budget]
                exact direct (s := {s with region := id}) linked (same.1.trans cell)
                  (same.2.trans found) plain code x k⟩
            else none
          | _, _ => none
        | _ => none
      | _ => none
    | _, _ => none
  | _ => none

private def Agrees (ready : State World.probe) (n : Nat) (pre us : List LinkedUnit) : Prop :=
  ∀ w d s, CoreJS.runUnits 6 pre (linkState w d ready) = .ok () s → ∀ tail,
    Machine.runUnits true (n+8) (us ++ tail) s =
      (CoreJS.runUnits 6 us >>= fun _ => Machine.runUnits true (n+8) tail) s

private def derive (ready : State World.probe) (n : Nat) (pre : List LinkedUnit) :
    (us : List LinkedUnit) → Option (PLift (Agrees ready n pre us))
  | [] => some ⟨fun _ _ _ _ _ => rfl⟩
  | (id, stmt, env) :: us => do
    let ⟨one⟩ ← step? ready n pre env stmt
    let ⟨rest⟩ ← derive ready n (pre ++ [(id, stmt, env)]) us
    return ⟨by
      intro w d s reached tail
      have agree : inRegion id (Machine.execStmt true (n+8) env stmt) s =
          runUnit 6 env id stmt s := by
        rw [runUnit, inRegion_result, inRegion_result, one w d s reached]
      rw [List.cons_append, Machine.runUnits, CoreJS.runUnits, bind_assoc]
      simp only [M.bind_apply, agree]
      cases head : runUnit 6 env id stmt s with
      | ok _ t =>
        apply rest w d t _ tail
        rw [runUnits_append]
        simp only [M.bind_apply, reached, CoreJS.runUnits, head]
        rfl
      | _ => rfl⟩

@[expose] def Cut (ready : State World.probe) (n : Nat) (us : List LinkedUnit) : Prop :=
  ∀ w d tail, Machine.runUnits true (n+8) (us ++ tail) (linkState w d ready) =
    (CoreJS.runUnits 6 us >>= fun _ => Machine.runUnits true (n+8) tail) (linkState w d ready)

def check? (ready : State World.probe) (n : Nat) (us : List LinkedUnit) :
    Option (PLift (Cut ready n us)) := do
  let ⟨proof⟩ ← derive ready n [] us
  return ⟨fun w d => proof w d _ rfl⟩

end EsmSplit.Approaches.Operations.SharedPrefix
