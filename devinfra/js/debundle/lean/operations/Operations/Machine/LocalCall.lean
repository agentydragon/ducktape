module

public import Operations.Machine.Region
public import Operations.Machine.Declaration
import EsmSplit.CoreJS.SuspendingFuel
import EsmSplit.CoreJS.Machine.MachineCall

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
    (Machine.execStmt (n+8) env (.expr (.call (.func f) [])) : M w Flow) =
      (makeFunc env f >>= fun v => Machine.call (n+2) v .undef [] >>= fun _ => pure .normal) := by
  change ((Next.over [.callCallee env [], .exprStmt] <$> guarded
    (do give (.val (← makeFunc env f)))) >>= Machine.run (n+5) >>= Ret.flow?) = _
  funext s
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases makeFunc env f f.display s with
  | ok v t =>
    change ((Next.over [.exprStmt] <$> guarded
      (do give (.val (← Machine.call (n+2) v .undef [])))) >>= Machine.run (n+2) >>= Ret.flow?) t =
        (Machine.call (n+2) v .undef [] >>= fun _ => pure Flow.normal) t
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases Machine.call (n+2) v .undef [] t <;> rfl
  | _ => rfl

private theorem dispatchArrow {name : DisplayName} {body : List Stmt} {site : Option (Nat × Nat)}
    {closed : Env} {a : Addr} {o : Obj} {s : State w} (hit : s.objAt a = some o)
    (plain : o.proxy = none) (code : o.code = some (.closure (arrow name body site) closed [])) (n : Nat) :
    Machine.call (n+1) (.obj a) .undef [] s =
      (enterFunction (arrow name body site) closed .undef [] >>= fun inner =>
        (Machine.run n (.stmts inner body, []) >>= Ret.flow?) >>= Flow.functionResult) s :=
  Machine.call_local hit plain code rfl rfl n .undef []

/-- The callee is fresh, so its dispatch uses exactly the captured
environment. No premise about pre-existing code or ambient heap entries. -/
theorem invoke (name : DisplayName) (body : List Stmt) (site : Option (Nat × Nat)) (n : Nat)
    (safe : ∀ closed : Env, Local r R (enterFunction (arrow name body site) closed .undef [] >>=
      fun inner => Machine.run (n+1) (.stmts inner body, []) : M w Ret)) :
    Local r R (Machine.execStmt (n+8) env
      (.expr (.call (.func (arrow name body site)) [])) : M w Flow) := by
  let f := arrow name body site
  let closed := env.capture f.closes
  let o : Obj :=
    { proto := some f.intrinsicProto, code := some (.closure f closed []),
      props := [("length", .data (.num (Float.ofNat f.length)) false false true),
      ("name", name.property)] }
  have eq : (makeFunc env f >>= fun v => Machine.call (n+2) v .undef [] >>= fun _ => pure Flow.normal : M w Flow) =
      (alloc o >>= fun _ => enterFunction f closed .undef [] >>= fun inner =>
       ((Machine.run (n+1) (.stmts inner body, []) >>= Ret.flow?) >>= Flow.functionResult) >>=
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
    (raised : ∀ n v, Local r R (Machine.run n (.raise v, k) : M w Ret)) (n : Nat) :
    Local r R (Machine.run n (.expr env (.var x), .throwStmt :: k) : M w Ret) := by
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    let next : Except Val Val → M w Ret
      | .ok v => Machine.run n (.ret (.val v), .throwStmt :: k)
      | .error v => Machine.run n (.raise v, .throwStmt :: k)
    have eq : (Machine.run (n+1) (.expr env (.var x), .throwStmt :: k) : M w Ret) =
        (attempt (readVar env x) >>= next) := by
      change (Next.over (.throwStmt :: k) <$> guarded (do give (.val (← readVar env x))) >>=
        Machine.run n) = _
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
    (done : ∀ n v, Local r R (Machine.run n (.ret (.flow (.ret v)), k) : M w Ret))
    (n : Nat) (v : Val) :
    Local r R (Machine.run n (.raise v, .catch env (some y) (.block [.ret (.var y)]) :: k) :
      M w Ret) := by
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    change Local r R (Next.over k <$> guarded
      (do pure (.stmt (← declare env [(y, ⟨some v, true⟩)]) (.block [.ret (.var y)]), [])) >>=
        Machine.run n : M w Ret)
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
    (n : Nat) : Local r R (Machine.run n (.stmts env [handler x y], []) : M w Ret) := by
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
    Local r R (Machine.run n (.stmts env (body x y e), []) : M w Ret) := by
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
    Local r R (Machine.execStmt (n+8) env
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
      (Machine.execStmt (n+8) u.env u.stmt : M w Flow)))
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

open CoreJS.LinkedBehavior

/-- Replay the two live reads, one in the local scope and one in the
handler. The final return is a separate tick at the fuel boundary. -/
private theorem bodyRun {s t : State w} {x y : Name} {e : Expr} {v : Val} {a b : Addr}
    (lit : e.literalValue? = some v)
    (first : (s.assign a v).cellAt a = some ⟨some v, true⟩)
    (allocated : newCell ⟨some v, true⟩ (s.assign a v) = .ok b t)
    (second : t.cellAt b = some ⟨some v, true⟩) (n : Nat) :
    Machine.run (n+21) (.stmts (inner env x a) (body x y e), []) s =
      Machine.run n (.ret (.flow (.ret v)), []) t := by
  let localEnv := inner env x a
  let caughtEnv := inner localEnv y b
  have bound : localEnv.vars.lookup x = some a := by simp [localEnv, inner]
  have caught : caughtEnv.vars.lookup y = some b := by simp [caughtEnv, inner]
  have read := MachineProjection.Reads.named (env := localEnv) (name := x) (s := s.assign a v)
    (v := v) (by simp only [readVar, bound, M.bind_apply, getState, first]; rfl)
  have result := MachineProjection.Reads.named (env := caughtEnv) (name := y) (s := t)
    (v := v) (by simp only [readVar, caught, M.bind_apply, getState, second]; rfl)
  let rest := [Frame.stmtsRest localEnv [handler x y]]
  change Machine.run (n+18+1) (.expr localEnv e, .declStmt localEnv .let_ x :: rest) s = _
  rw [MachineProjection.Reads.literal lit]
  change ((Next.over rest <$> guarded (do
    initVar localEnv x v
    give (.flow .normal))) >>= Machine.run (n+17)) s = _
  simp only [initVar, bound, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  let k := [Frame.stmtsRest localEnv []]
  let h := Frame.catch localEnv (some y) (.block [.ret (.var y)])
  change Machine.run (n+10+1) (.expr localEnv (.var x),
    .throwStmt :: .stmtsRest localEnv [] :: h :: k) (s.assign a v) = _
  rw [read]
  change ((Next.over k <$> guarded
    (do pure (.stmt (← declare localEnv [(y, ⟨some v, true⟩)]) (.block [.ret (.var y)]), []))) >>=
    Machine.run (n+7)) (s.assign a v) = _
  rw [declareOne, bind_assoc]
  simp only [pure_bind, map_eq_pure_bind, guarded, attempt, M.bind_apply, allocated]
  change Machine.run (n+3+1) (.expr caughtEnv (.var y),
    .retStmt :: .stmtsRest caughtEnv [] :: k) t = _
  rw [result]
  rfl

/-- Two cells are allocated in the active region. Replay the closure, both
bindings and the handler at the boundary, then use fuel monotonicity. -/
def arrowBudget? (s : State World.probe) (id : Nat) (env : Env) (name : DisplayName)
    (x y : Name) (e : Expr) (site : Option (Nat × Nat)) :
    Option (MachineDeclaration.Budget s (id, .expr (.call (.func (arrow name (body x y e) site)) []), env)) := do
  let ⟨v, lit⟩ ← e.literalValue?.attach
  let f := arrow name (body x y e) site
  let active := {s with region := id+1}
  let closed := env.capture f.closes
  let o : Obj :=
    { proto := some f.intrinsicProto, code := some (.closure f closed []),
      props := [("length", .data (.num (Float.ofNat f.length)) false false true),
      ("name", name.property)] }
  match made : alloc o active with
  | .ok fn start =>
    match localCell : newCell ⟨none, true⟩ start with
    | .ok a mid =>
      let .isTrue first := (inferInstance : Decidable ((mid.assign a v).cellAt a = some ⟨some v, true⟩)) | none
      match param : newCell ⟨some v, true⟩ (mid.assign a v) with
      | .ok b t =>
        let .isTrue second := (inferInstance : Decidable (t.cellAt b = some ⟨some v, true⟩)) | none
        return ⟨29, {t with region := 0}, by
          intro fuel w _ d
          have closure : makeFunc env f f.display active = .ok (.obj fn) start := by
            change (alloc o >>= fun a => pure (Val.obj a)) active = _
            rw [M.bind_apply, made]
            rfl
          have make := makeFunc_from_probe closure w d
          have found := alloc_objAt made
          have obj : (linkState w d start).objAt fn = some o := found
          have fresh := wi_newCell (display := d) w ⟨none, true⟩ start
          rw [localCell, transportResult] at fresh
          have caught := wi_newCell (display := d) w ⟨some v, true⟩ (mid.assign a v)
          rw [param, transportResult] at caught
          have enter : enterFunction f closed .undef [] .undef (linkState w d start) =
              .ok (inner closed x a) (linkState w d mid) := by
            change (declare closed [(x, ⟨none, true⟩)] >>= fun env => pure env) _ = _
            rw [declareOne, bind_pure, M.bind_apply, fresh]
            rfl
          have boundary (n : Nat) :
              Machine.execStmt (n+28) env (.expr (.call (.func f) [])) (linkState w d active) =
                ((Machine.run n (.ret (.flow (.ret v)), []) >>= Ret.flow? >>= Flow.functionResult) >>=
                  fun _ => pure Flow.normal) (linkState w d t) := by
            rw [discard, M.bind_apply, make]
            have call := dispatchArrow (name := name) (body := body x y e) (site := site)
              (closed := closed) obj rfl rfl (n+21)
            have ran := bodyRun (env := closed) (s := linkState w d mid) (t := linkState w d t)
              (x := x) (y := y) (a := a) (b := b) lit first caught second n
            simp only [f, M.bind_apply, call, enter, ran]
          apply Machine.Suspending.resultAtBoundary (k := 28)
            (run := fun n => inRegion id (Machine.execStmt n env (.expr (.call (.func f) []))) (linkState w d s))
            (fun le => Machine.Suspending.unitStep_le le _ _ _ _)
          · rw [inRegion_result]
            have eq := boundary 0
            change Machine.execStmt 28 _ _ {linkState w d s with region := id+1} = _ at eq
            rw [eq]
            rfl
          · rw [inRegion_result]
            have eq := boundary 1
            change Machine.execStmt 29 _ _ {linkState w d s with region := id+1} = _ at eq
            rw [eq]
            rfl⟩
      | _ => none
    | _ => none
  | _ => none

def budget? (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .expr (.call (.func (.mk name .arrow false [] [.decl .let_ x e,
      .tryCatch (.block [.throw (.var z)]) (some y) (.block [.ret (.var a)])] site)) []), env) => do
    if same : x = z ∧ y = a then
      let budget ← arrowBudget? s id env name x y e site
      return by obtain ⟨rfl, rfl⟩ := same; exact budget
    else none
  | _ => none

end EsmSplit.Approaches.Operations.MachineLocalCall

end
