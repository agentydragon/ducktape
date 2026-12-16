module

public import Operations.MachineRegion

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineLocalCall

open CoreJS CoreJS.Machine MachineRegion

variable {w : World} {r : Nat} {R : Addr → Prop} {env : Env}

def arrow (name : DisplayName) (body : List Stmt) (site : Option (Nat × Nat)) : Func :=
  .mk name .arrow false [] body site

/-- [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) for an
immediately invoked, zero-argument synchronous arrow. Discarding its
result still leaves its closure and all body allocations in the region. -/
private theorem discard (env : Env) (f : Func) (n : Nat) :
    (Machine.execStmt true (n+8) env (.expr (.call (.func f) [])) : M w Flow) =
      (makeFunc env f >>= fun v => Machine.call true (n+2) v .undef [] >>= fun _ => pure .normal) := by
  change ((Next.over [.callCallee env [], .exprStmt] <$> guarded
    (do give (.val (← makeFunc env f)))) >>= Machine.run true (n+5) >>= Ret.flow?) = _
  funext s
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases makeFunc env f f.display s with
  | ok v t =>
    change ((Next.over [.exprStmt] <$> guarded
      (do give (.val (← Machine.call true (n+2) v .undef [])))) >>= Machine.run true (n+2) >>= Ret.flow?) t =
        (Machine.call true (n+2) v .undef [] >>= fun _ => pure Flow.normal) t
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases Machine.call true (n+2) v .undef [] t <;> rfl
  | _ => rfl

private theorem dispatchArrow {name : DisplayName} {body : List Stmt} {site : Option (Nat × Nat)}
    {closed : Env} {a : Addr} {o : Obj} {s : State w} (hit : s.objAt a = some o)
    (plain : o.proxy = none) (code : o.code = some (.closure (arrow name body site) closed [])) (n : Nat) :
    Machine.call true (n+1) (.obj a) .undef [] s =
      (enterFunction (arrow name body site) closed .undef [] >>= fun inner =>
        (Machine.run true n (.stmts inner body, []) >>= Ret.flow?) >>= Flow.functionResult) s := by
  simp only [Machine.call, dispatch, continuation?, getState, hit, Option.bind_some, code,
    dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, plain,
    M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
  rfl

/-- The callee is fresh, so its dispatch uses exactly the captured
environment. No premise about pre-existing code or ambient heap entries. -/
theorem invoke (name : DisplayName) (body : List Stmt) (site : Option (Nat × Nat)) (n : Nat)
    (safe : ∀ closed : Env, Local r R (enterFunction (arrow name body site) closed .undef [] >>=
      fun inner => Machine.run true (n+1) (.stmts inner body, []) : M w Ret)) :
    Local r R (Machine.execStmt true (n+8) env
      (.expr (.call (.func (arrow name body site)) [])) : M w Flow) := by
  let f := arrow name body site
  let closed := env.capture f.closes
  let o : Obj :=
    { proto := some f.intrinsicProto, code := some (.closure f closed []),
      props := [("length", .data (.num (Float.ofNat f.length)) false false true),
      ("name", name.property)] }
  have eq : (makeFunc env f >>= fun v => Machine.call true (n+2) v .undef [] >>= fun _ => pure Flow.normal : M w Flow) =
      (alloc o >>= fun _ => enterFunction f closed .undef [] >>= fun inner =>
       ((Machine.run true (n+1) (.stmts inner body, []) >>= Ret.flow?) >>= Flow.functionResult) >>=
       fun _ => pure Flow.normal) := by
    change ((alloc o >>= fun a => pure (Val.obj a)) >>= _) = _
    rw [bind_assoc]
    simp only [pure_bind]
    funext s
    rw [M.bind_apply, M.bind_apply]
    cases hit : alloc o s with
    | ok a t =>
      simp only [M.bind_apply, dispatchArrow (closed := closed) (name := name) (body := body)
        (site := site) (alloc_objAt hit) rfl rfl (n+1)]
      cases enterFunction f closed .undef [] .undef t <;> rfl
    | _ => rfl
  rw [discard, eq]
  refine (local_alloc o).bind' fun _ => ?_
  have h := (safe closed).bind' (f := Ret.flow?) (fun v => by
    cases v <;> first | exact local_unknown _ | exact local_pure _)
  have done := h.bind' (f := Flow.functionResult) (fun v => by cases v <;> exact local_pure _)
  simpa only [bind_assoc] using done.seq (local_pure Flow.normal)

private theorem raised (msg : Error.NativeMessage) :
    Local r R (attempt (Error.raiseNative .reference msg : M w Val)) := by
  unfold Error.raiseNative
  split
  · exact local_pure _
  · rename_i proto _
    let o := Error.failureObject proto msg
    have h : (attempt (alloc o >>= fun a => throwVal (.obj a)) : M w (Except Val Val)) =
        (alloc o >>= fun a => pure (.error (.obj a))) := by
      funext u
      cases row : u.heap[u.region]? <;> simp only [attempt, M.bind_apply, alloc, row] <;> rfl
    rw [h]
    exact (local_alloc _).bind' fun _ => local_pure _

private theorem attemptedRead {x : Name} (owned : ∀ c, env.vars.lookup x = some c → c.region = r) :
    Local r R (attempt (readVar env x) : M w _) := by
  unfold readVar
  cases found : env.vars.lookup x with
  | none => exact local_pure _
  | some c =>
    have view (g : State w → M w Val) :
        attempt (getState >>= g) = (getState >>= fun u => attempt (g u)) := rfl
    rw [view]
    refine local_getState_bind fun s t sees => ⟨by rw [sees.cellAt (.inr (owned c found))], ?_⟩
    split
    · exact local_pure _
    · exact raised _
    · cases w.errorRealm <;> first | exact local_pure _ | exact local_unknown _

/-- [ThrowStatement](https://tc39.es/ecma262/#sec-throw-statement).
A failed GetValue unwinds through the throw frame. A successful read
throws its result instead. Both enter the same handler at the same fuel. -/
theorem throwRead {x : Name} {k : List Frame}
    (owned : ∀ c, env.vars.lookup x = some c → c.region = r)
    (raised : ∀ n v, Local r R (Machine.run true n (.raise v, k) : M w Ret)) (n : Nat) :
    Local r R (Machine.run true n (.expr env (.var x), .throwStmt :: k) : M w Ret) := by
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    let next : Except Val Val → M w Ret
      | .ok v => Machine.run true n (.ret (.val v), .throwStmt :: k)
      | .error v => Machine.run true n (.raise v, .throwStmt :: k)
    have eq : (Machine.run true (n+1) (.expr env (.var x), .throwStmt :: k) : M w Ret) =
        (attempt (readVar env x) >>= next) := by
      change (Next.over (.throwStmt :: k) <$> guarded (do give (.val (← readVar env x))) >>=
        Machine.run true n) = _
      funext s
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
      cases readVar env x s <;> rfl
    rw [eq]
    apply (attemptedRead owned).bind'
    intro outcome
    cases n with
    | zero => cases outcome <;> exact local_outOfFuel
    | succ n => cases outcome with
      | ok v | error v => exact raised n v

private theorem empty : Uncaught w [] := by
  intro n err s v t
  cases n <;> intro h <;> cases h

private def inner (env : Env) (x : Name) (a : Addr) : Env :=
  { env with vars := (x, a) :: env.vars }

private theorem inside {a : Addr} (x : Name) (own : a.region = r) (c : Addr)
    (found : (inner env x a).vars.lookup x = some c) : c.region = r := by
  simp [inner] at found
  exact found ▸ own

private theorem declareOne (env : Env) (x : Name) (b : CoreJS.Binding) :
    (declare env [(x,b)] : M w Env) = (newCell b >>= fun a => pure (inner env x a)) := by
  simp only [declare, newCells, bind_assoc, pure_bind]
  rfl

private theorem caught {k : List Frame} (h : Uncaught w k) (y : Name)
    (done : ∀ n v, Local r R (Machine.run true n (.ret (.flow (.ret v)), k) : M w Ret))
    (n : Nat) (v : Val) :
    Local r R (Machine.run true n (.raise v, .catch env (some y) (.block [.ret (.var y)]) :: k) :
      M w Ret) := by
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    change Local r R (Next.over k <$> guarded
      (do pure (.stmt (← declare env [(y, ⟨some v, true⟩)]) (.block [.ret (.var y)]), [])) >>=
        Machine.run true n : M w Ret)
    rw [declareOne, bind_assoc]
    simp only [pure_bind]
    refine advance (n := n) (next := fun a => (.stmt (inner env y a) (.block [.ret (.var y)]), []))
      h (local_newCell ⟨some v, true⟩) ?_
    rintro a ⟨s, t, region, hit⟩
    let e := inner env y a
    have own := (newCell_region hit).trans region
    match n with
    | 0 | 1 | 2 => exact local_outOfFuel
    | n+3 =>
      have frames := (h.cons (.stmtsRest e []) (fun _ _ => rfl)).cons .retStmt (fun _ _ => rfl)
      cases n with
      | zero => exact local_outOfFuel
      | succ n =>
        refine advance (n := n) (next := fun val => (.ret (.val val), [])) frames
          (local_readVar (env := e) (x := y) fun c found => .inr (inside y own c found)) ?_
        intro val _
        match n with
        | 0 | 1 => exact local_outOfFuel
        | n+2 => exact done n val

def handler (x y : Name) : Stmt :=
  .tryCatch (.block [.throw (.var x)]) (some y) (.block [.ret (.var y)])

private theorem handle {x : Name} (y : Name) (own : ∀ c, env.vars.lookup x = some c → c.region = r)
    (n : Nat) : Local r R (Machine.run true n (.stmts env [handler x y], []) : M w Ret) := by
  match n with
  | 0 | 1 | 2 | 3 | 4 => exact local_outOfFuel
  | n+5 =>
    let k := [Frame.stmtsRest env [], .catch env (some y) (.block [.ret (.var y)]), .stmtsRest env []]
    refine throwRead (k := k) own ?_ n
    intro m v
    cases m with
    | zero => exact local_outOfFuel
    | succ m =>
      refine caught (env := env) (empty.cons (.stmtsRest env []) (fun _ _ => rfl)) y ?_ m v
      intro i val
      match i with
      | 0 | 1 => exact local_outOfFuel
      | _+2 => exact local_pure _

def body (x y : Name) (e : Expr) : List Stmt := [.decl .let_ x e, handler x y]

theorem localBody {x y : Name} {e : Expr}
    (operand : ∀ env, Operand w r R env e)
    (own : ∀ c, env.vars.lookup x = some c → c.region = r) (n : Nat) :
    Local r R (Machine.run true n (.stmts env (body x y e), []) : M w Ret) := by
  match n with
  | 0 | 1 => exact local_outOfFuel
  | n+2 =>
    have rest := empty (w := w) |>.cons (.stmtsRest env [handler x y]) (fun _ _ => rfl)
    refine operand env (rest.cons (.declStmt env .let_ x) (fun _ _ => rfl)) ?_ n
    intro m v
    cases m with
    | zero => exact local_outOfFuel
    | succ m =>
      refine advance (n := m) (next := fun _ => (.ret (.flow .normal), []))
        rest (local_initVar own v) ?_
      intro _ _
      cases m with
      | zero => exact local_outOfFuel
      | succ m => exact handle y own m

theorem localArrow {e : Expr} (name : DisplayName) (x y : Name) (site : Option (Nat × Nat))
    (operand : ∀ env, Operand w r R env e) (n : Nat) :
    Local r R (Machine.execStmt true (n+8) env
      (.expr (.call (.func (arrow name (body x y e) site)) [])) : M w Flow) := by
  apply invoke
  intro closed
  let f := arrow name (body x y e) site
  have enter : (enterFunction f closed .undef [] : M w Env) =
      (newCell ⟨none, true⟩ >>= fun a => pure (inner closed x a)) := by
    change (declare closed [(x, ⟨none, true⟩)] >>= fun env => pure env) = _
    rw [declareOne, bind_pure]
  rw [enter, bind_assoc]
  simp only [pure_bind]
  apply (local_newCell _).bind
  rintro a ⟨s, t, region, hit⟩
  exact localBody operand (inside x ((newCell_region hit).trans region)) _

/-- The current [CatchClauseEvaluation](https://tc39.es/ecma262/#sec-runtime-semantics-catchclauseevaluation)
certificate checks a local initialization, an explicit throw of that
binding and a handler returning its own parameter. Compare identifiers
at each use: a different name could resolve into the peer's region. -/
def local? (w : World) (n peer : Nat) : (u : LinkedUnit) →
    Option (PLift (Local (u.id+1) (fun c => c.region ≠ peer+1)
      (Machine.execStmt true (n+8) u.env u.stmt : M w Flow)))
  | (_, .expr (.call (.func (.mk name .arrow false [] [.decl .let_ x e,
      .tryCatch (.block [.throw (.var z)]) (some y) (.block [.ret (.var a)])] site)) []), _) => do
    if same : x = z ∧ y = a then
      match hit : e.literalValue? with
      | some _ => return ⟨by
          obtain ⟨rfl, rfl⟩ := same
          exact localArrow name x y site (fun _ => Operand.literal hit) n⟩
      | none => none
    else none
  | _ => none

end EsmSplit.Approaches.Operations.MachineLocalCall

end
