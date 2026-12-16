module

public import Operations.OrderedMachine
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.Reachability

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

open CoreJS.LinkedBehavior

/-- For the supported lexical initializers, evaluating the binding identifier
and initializing the cell depend only on the linked heap and bindings.
The world and display are parameters, not observations. -/
private def Step (s : State World.probe) (n id : Nat) (env : Env) (stmt : Stmt)
    (next : State World.probe) : Prop :=
  ∀ w d, inRegion id (Machine.execStmt true (n+8) env stmt) (linkState w d s) =
    .ok .normal (linkState w d next)

private def step? (s : State World.probe) (n id : Nat) (env : Env) (x : Name) (e : Expr) :
    Option {next // Step s n id env (.decl .const x e) next} := do
  match bound : env.vars.lookup x with
  | none => none
  | some dest =>
    let write := fun v => {s.assign dest v with region := 0}
    match he : e with
    | .var f =>
      match linked : env.vars.lookup f with
      | some src =>
        match cell : s.cellAt src with
        | some ⟨some v, mutable⟩ =>
          return ⟨write v, by
            intro w d
            rw [he]
            let localState := {linkState w d s with region := id + 1}
            have live : readVar env f localState = .ok v localState := by
              have stored : localState.cellAt src = some ⟨some v, mutable⟩ := cell
              simp only [readVar, linked, M.bind_apply, getState, stored]
              rfl
            unfold CoreJS.inRegion
            simp only [M.bind_apply, modifyState]
            rw [aliasInitializer live .const x n]
            simp only [initVar, bound]
            rfl⟩
        | _ => none
      | none => none
    | .call (.var f) [] =>
      match linked : env.vars.lookup f with
      | some src =>
        match cell : s.cellAt src with
        | some ⟨some (.obj a), _⟩ =>
          match found : s.objAt a with
          | some o =>
            match plain : o.proxy, code : o.code with
            | none, some (.closure (.mk _ .normal _ [] [.ret (.num value)] _) _ []) =>
              if enough : 8 ≤ n then
                return ⟨write (.num value), by
                  intro w d
                  rw [he]
                  let localState := {linkState w d s with region := id + 1}
                  have call := constantInitializer (s := localState) linked cell found plain code x (n-8)
                  rw [show n-8+16 = n+8 by omega] at call
                  unfold CoreJS.inRegion
                  simp only [M.bind_apply, modifyState]
                  rw [call]
                  simp only [initVar, bound]
                  rfl⟩
              else none
            | _, _ => none
          | _ => none
        | _ => none
      | _ => none
    | other =>
      match lit : other.literalValue? with
      | some v =>
        return ⟨write v, by
          intro w d
          rw [he, OrderedMachine.literal lit, finish env .const x v (n+3)]
          simp only [initVar, bound]
          rfl⟩
      | _ => none

/-- Construct a single post-state that describes the machine run for
every instantiation of a link snapshot. Check each read in the state left
by its predecessors, including writes to a callee's binding. -/
def check? (s : State World.probe) (n : Nat) (us : List LinkedUnit) :
    Option {next : State World.probe // ∀ w d,
      Machine.runUnits true (n+8) us (linkState w d s) = .ok () (linkState w d next)} :=
  match us with
  | [] => some ⟨s, fun _ _ => rfl⟩
  | (id, .decl .const x e, env) :: tail => do
    let ⟨mid, first⟩ ← step? s n id env x e
    let ⟨last, rest⟩ ← check? mid n tail
    return ⟨last, by
      intro w d
      simp only [Machine.runUnits, M.bind_apply, first w d]
      exact rest w d⟩
  | _ => none

end EsmSplit.Approaches.Operations.SharedPrefix

end
