module

public import Operations.LiveClosureSource
public import EsmSplit.CoreJS.EvalFuel
public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.Split

public section

/-! The recursive comparison runner and its stock substitution proof.
The machine dispatcher and its source checks do not require this runner. -/
namespace EsmSplit.Approaches.Operations.LiveClosureSource

open CoreJS ModuleFiles

variable {plan : CallableReceiver.Plan} {tree : Readback}

/-- A call at the root of an expression. Reuse ordinary subexpression
evaluation, getter dispatch, and argument order even in recursive use. -/
@[expose] def callSite {W : World} (call : Call W) (n : Nat) (env : Env) : Expr → M W Val
  | .call f args => directExprCall call (evalExpr n env f) (evalArgs n env args)
  | .callMethod o k args => do
    let base ← evalExpr n env o
    let key ← evalExpr n env k
    let callee ← getProp (callFn n) base key
    call callee base (← evalArgs n env args)
  | e => evalExpr (n + 1) env e

theorem callSite_stock {W : World} (n : Nat) (env : Env) (e : Expr) :
    callSite (W := W) (callFn n) n env e = evalExpr (n + 1) env e := by
  cases e <;> rfl

/-- Extend only the final call in a top-level const initializer. -/
@[expose] def rhs {W : World} (call : Nat → Call W) : Nat → Env → Expr → M W Val
  | n + 1, env, e => callSite (call n) n env e
  | 0, env, e => evalExpr 0 env e

@[expose] def step {W : World} (call : Nat → Call W) : Nat → Env → CoreJS.Stmt → M W Flow
  | n + 1, env, .decl .const name e => do
    initVar env name (← rhs call n env e)
    pure .normal
  | n, env, stmt => execStmt n env stmt

@[expose] def units {W : World} (call : Nat → Call W) (fuel : Nat) : List LinkedUnit → M W Unit
  | [] => pure ()
  | (id, stmt, env) :: rest => do
    let _ ← inRegion id (step call fuel env stmt)
    units call fuel rest

@[expose] def run {W : World} (call : Nat → Call W) (display : Display) (n : Nat) (p : Program) :
    Res W Unit :=
  (do units call n (unitsOf (← link p))) (initialState W p.regions display)

/-- Substituting the stock dispatcher recovers the ordinary evaluator at
every fuel, including throws, model stops and resource exhaustion. -/
theorem run_stock (W : World) (display : Display) (n : Nat) (p : Program) :
    run callFn display n p = runProgram W display n p := by
  have hr : rhs (W := W) callFn = evalExpr := by
    funext fuel env e
    cases fuel <;> cases e <;> rfl
  have hs : step (W := W) callFn = execStmt := by
    funext fuel env stmt
    cases fuel <;> cases stmt <;> try rfl
    case decl k x e =>
      cases k <;> simp only [step, hr, execStmt]
  have hu : units (W := W) callFn n = runUnits n := by
    funext us
    induction us with
    | nil => rfl
    | cons u us ih =>
      obtain ⟨id, stmt, env⟩ := u
      simp only [units, runUnits, runUnit, hs, ih]
  simp only [run, hu, runProgram]

variable (view : View plan tree)

/-- The opt-in runner is paired: both programs get the same authenticated
view and final presentation. The second must come from physical readback. -/
def replay (n : Nat) (invoke : View plan tree → Nat → Call World.probe := dispatch) : Except String (Res World.probe Unit × Res World.probe Unit) := do
  let candidate ← reinstall (GraphRealization.decode plan.input plan.final tree) plan.final.templates
  let start := run (invoke view) plan.final.startupDisplay n
  return (start plan.initial.installed, start candidate)

theorem replay_installed (n : Nat) (invoke : View plan tree → Nat → Call World.probe := dispatch) :
    replay view n invoke =
      .ok (run (invoke view) plan.final.startupDisplay n plan.initial.installed,
           run (invoke view) plan.final.startupDisplay n plan.final.layout.installed) := by
  unfold replay
  rw [view.gate.physical.installed]
  rfl

end EsmSplit.Approaches.Operations.LiveClosureSource

namespace EsmSplit.Approaches.Operations.RecursiveSource

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

abbrev ReturnSite (W : World) := Call W → Nat → Env → Expr → M W Val

/-- Enter the existing expression rule only for a single returned expression.
Three ticks pay for the statement list, return and root expression. -/
private def body (site : ReturnSite W) (next : Call W) (fuel : Nat) (env : Env) : List CoreJS.Stmt → M W Flow
  | [.ret e] =>
    match fuel with
    | n + 3 => continueBody (Flow.ret <$> site next n env e) (execStmts (n + 2) env [])
    | _ => execStmts fuel env [.ret e]
  | ss => execStmts fuel env ss

private theorem body_stock (n : Nat) :
    body callSite (W := W) (callFn (n - 3)) n = execStmts n := by
  funext env ss
  unfold body
  split
  · split
    · simp only [Nat.succ_sub_succ_eq_sub, Nat.sub_zero, callSite_stock, execStmts, execStmt]
    · rfl
  · rfl

/-- Enter one helper. Only a normal local body can use the supplied
return site. Keep built-in calls and proxy dispatch on the ordinary path. -/
def helper (site : ReturnSite W) (n : Nat) (next : Call W) : Call W :=
  fun callee this args =>
    match callee with
    | .obj _ => dispatchCall (fun x => x)
      (fun f => runLocalCall (callFn n) (if f.kind = .normal then body site next n else execStmts n) f)
      (converse n) callee this args
    | _ => callFn (n + 1) callee this args

theorem helper_stock (n : Nat) :
    helper (W := W) callSite n (callFn (n - 3)) = callFn (n + 1) := by
  funext callee this args
  cases callee <;> simp only [helper, body_stock, ite_self] <;> rfl

private def route (site : ReturnSite W) (source : Option (View p tree)) (n : Nat) (next : Call W) : Call W :=
  fun callee this args =>
    let regular := helper site n next callee this args
    match callee, source, this with
    | .obj a, some view, .obj addr => if a = functionToString then LiveClosureSource.read view addr else regular
    | _, _, _ => regular

def callWith (site : ReturnSite W) (source : Option (View p tree)) : Nat → Call W
  | 0 => callFn 0
  | n + 1 => route site source n (callWith site source (n - 3))
termination_by n => n

abbrev call (source : Option (View p tree)) : Nat → Call W :=
  callWith callSite source

private theorem step (source : Option (View p tree)) (n : Nat) :
    call (W := W) source (n + 1) = route callSite source n (call source (n - 3)) := by
  unfold call
  rw [callWith]

theorem call_stock (n : Nat) :
    call (W := W) (p := p) (tree := tree) none n = callFn n := by
  induction n using Nat.strongRecOn with
  | ind n ih =>
    cases n with
    | zero => unfold call; rw [callWith]
    | succ n =>
      rw [step, ih (n - 3) (by omega)]
      funext callee this args
      cases callee <;> simp only [route, helper_stock]

theorem run_stock (d : Display) (n : Nat) (program : Program) :
    run (call (p := p) (tree := tree) none) d n program = runProgram W d n program := by
  rw [show call (W := W) (p := p) (tree := tree) none = callFn from funext call_stock]
  exact LiveClosureSource.run_stock W d n program

theorem intrinsicWith (view : View p tree) (n : Nat) (addr : Addr) (args : List Val) :
    call (W := W) (some view) (n + 1) (.obj functionToString) (.obj addr) args =
      dispatchWith view (n + 1) (.obj functionToString) (.obj addr) args := by
  rw [step]
  simp only [route, dispatchWith, ↓reduceIte]

theorem intrinsic (view : View p tree) (n : Nat) (addr : Addr) (args : List Val) :
    call (some view) (n + 1) (.obj functionToString) (.obj addr) args =
      dispatch view (n + 1) (.obj functionToString) (.obj addr) args :=
  intrinsicWith view n addr args

/-- Expose the actual returned site after ordinary dispatch and entry.
No assumption on the returned call or its effects. -/
theorem call_return (onReturn : ReturnSite W) (source : Option (View p tree))
    {s : State W} {addr o name params e site closed}
    (found : s.objAt addr = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal false params [.ret e] site) closed []))
    (args : List Val) (n : Nat) :
    callWith onReturn source (n + 4) (.obj addr) .undef args s =
      (enterFunction (.mk name .normal false params [.ret e] site) closed .undef args >>=
        fun env => onReturn (callWith onReturn source n) n env e) s := by
  let f := Func.mk name .normal false params [.ret e] site
  have get : getNonProxyObj addr s = .ok o s := by simp [getNonProxyObj, found, plain]
  have dispatch : callWith onReturn source (n + 4) (.obj addr) .undef args s =
      runLocalCall (callFn (n + 3)) (body onReturn (callWith onReturn source n) (n + 3)) f closed .undef args s := by
    rw [callWith]
    cases source <;> simp only [route, helper, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
      State.proxyOf, pure, M.bind_apply, found, Option.bind_some, plain, get, code, Nat.add_sub_cancel] <;> rfl
  rw [dispatch]
  change (enterFunction f closed .undef args >>= fun env =>
    body onReturn (callWith onReturn source n) (n + 3) env [.ret e] >>= Flow.functionResult) s = _
  have ret (env : Env) : (body (W := W) onReturn (callWith onReturn source n) (n + 3) env [.ret e] >>=
      Flow.functionResult) = onReturn (callWith onReturn source n) n env e := by
    funext t
    change (((onReturn (callWith onReturn source n) n env e >>= fun x => pure (Flow.ret x)) >>= fun flow =>
      match flow with
      | .normal => execStmts (n + 2) env []
      | other => pure other) >>= Flow.functionResult) t = _
    simp only [M.bind_apply]
    cases onReturn (callWith onReturn source n) n env e t <;> rfl
  simp only [ret, f]

theorem site_frame {G r R cells A n env} {next : Call W}
    (framed : CallFramed G r R cells A next)
    (eval : ∀ e, ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (args : ∀ es, ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (evalArgs n env es : M W _))
    (get : ∀ base key, SafeVal A base →
      ReachFrame G r R cells A (SafeVal A) (getProp (callFn n) base key : M W Val))
    (stock : ∀ e, ReachFrame G r R cells A (SafeVal A) (evalExpr (n+1) env e : M W Val))
    (e : Expr) : ReachFrame G r R cells A (SafeVal A) (callSite next n env e) := by
  cases e <;> simp only [callSite] <;> try exact stock _
  case call f es =>
    exact (eval f).bind fun v hv =>
      (args es).bind fun vs hs => framed v .undef vs hv (fun _ hn => by cases hn) hs
  case callMethod o k es =>
    exact (eval o).bind fun base hb => (eval k).bind fun key _ =>
      (get base key hb).bind fun f hf => (args es).bind fun vs hvs => framed f base vs hf hb hvs

section

variable {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
    {cells : List (Option Addr)} {A : HeapNode → Prop}
    (away : Away r R A)
    (fresh : ∀ a : Addr, Runs G r a.region → A (.obj a) ∧ A (.cell a))
    (roots : ∀ i, A (.obj ⟨0, i⟩))

include away fresh roots

private theorem body_frame {next : Call W} (framed : CallFramed G r R cells A next)
    (n : Nat) (env : Env) (safe : Env.Safe A env) (ss : List CoreJS.Stmt) :
    ReachFrame G r R cells A (FlowSafe A) (body callSite next n env ss) := by
  have stock := evaluatorFramesIn W away fresh roots
  unfold body
  split
  · rename_i e
    split
    · rename_i k
      have site := site_frame framed (fun x => (stock k).expr cells env x safe)
        (fun xs => (stock k).args cells env xs safe)
        (reachFrame_getProp away (callFn k) ((stock k).call cells) (roots _) (roots _) roots)
        (fun x => (stock (k + 1)).expr cells env x safe) e
      have ret : ReachFrame G r R cells A (FlowSafe A) (Flow.ret <$> callSite next k env e) := by
        apply site.bind
        intro v hv
        exact reachFrame_pure r R cells A (P := FlowSafe A) (Flow.ret v)
          (by intro w eq; cases eq; exact hv)
      apply ret.bind
      intro flow hf
      cases flow
      case normal => exact (stock _).stmts cells env [] safe
      all_goals exact reachFrame_pure _ _ _ _ _ hf
    · exact (stock _).stmts cells env _ safe
  · exact (stock _).stmts cells env _ safe

private theorem local_frame {next : Call W} (framed : CallFramed G r R cells A next)
    (n : Nat) (f : Func) (closed : Env) (this : Val) (args : List Val)
    (safe : Env.Safe A closed) (ht : SafeVal A this) (ha : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A)
      (runLocalCall (callFn n) (if f.kind = .normal then body callSite next n else execStmts n) f closed this args) := by
  have stock := evaluatorFramesIn W away fresh roots n
  have object (a : Addr) (h : Runs G r a.region) := (fresh a h).1
  have enter : ReachFrame G r R cells A (Env.Safe A) (enterFunction f closed this args : M W Env) :=
    reachFrame_enterFunction away (fun a h => (fresh a h).2)
      (by intro kind; cases kind <;> exact roots _)
      (by intro g; unfold Func.intrinsicProto; cases g.kind <;> exact roots _)
      (roots _) (fun o ho => reachFrame_alloc o ho object)
      f closed safe this ht args ha .undef (fun _ h => by cases h)
  unfold runLocalCall
  split
  · rename_i isAsync
    have diff : f.kind ≠ .normal := by intro eq; simp [eq, FuncKind.isAsync] at isAsync
    rw [ite_eq_right diff]
    have resolve := AsyncPrefix.resolveObject_reachFrame away (nativeErrorsFramed object roots) (stock.call cells)
      (reachFrame_prim away (callFn n) (stock.call cells) object (roots _) (roots _) (roots _) roots)
    exact AsyncPrefix.invokeBody_reachFrame away promiseProto (roots _) object resolve fun promise hp =>
      enter.bind fun env henv =>
        runAsyncBody_reachFrame away (nativeErrorsFramed object roots) object (roots _) (roots _)
          (stock.call cells) resolve (stock.stmts cells) hp henv f.body
  · unfold ordinaryCallBody
    apply enter.bind
    intro env henv
    have run : ReachFrame G r R cells A (FlowSafe A)
        ((if f.kind = .normal then body callSite next n else execStmts n) env f.body) := by
      split
      · exact body_frame away fresh roots framed n env henv f.body
      · exact stock.stmts cells env f.body henv
    apply run.bind
    intro flow hf
    cases flow
    case ret v => exact reachFrame_pure r R cells A v (hf v rfl)
    all_goals exact reachFrame_pure r R cells A Val.undef (fun _ h => by cases h)

private theorem route_frame (source : Option (View p tree)) (n : Nat)
    {next : Call W} (framed : CallFramed G r R cells A next) :
    CallFramed G r R cells A (route callSite source n next) := by
  have stock := evaluatorFramesIn W away fresh roots
  intro callee this args hc ht ha
  have regular := dispatchCall_reachFrame (W := W) (respond := converse (W := W) n) away
    (nativeErrorsFramed (fun a h => (fresh a h).1) roots) (roots _) (roots _) (roots _)
    (fun a h => (fresh a h).1) (fun code inner told _ => (stock n).converse code inner told)
    (fun f => runLocalCall (callFn n) (if f.kind = .normal then body callSite next n else execStmts n) f)
    (local_frame away fresh roots framed n) callee this args hc ht ha
  have standard := (stock (n + 1)).call cells callee this args hc ht ha
  cases callee <;> try exact standard
  cases source <;> cases this <;> try exact regular
  simp only [route]
  split
  · exact read_frame _ away (safeVal_obj.mpr (roots _)) ht
  · exact regular

/-- The checked source view requires only the stock evaluator envelope.
The recursive call used at a returned call site has strictly smaller fuel. -/
theorem call_frame (source : Option (View p tree)) (n : Nat) :
    CallFramed G r R cells A (call (W := W) source n) := by
  induction n using Nat.strongRecOn with
  | ind n ih =>
    cases n with
    | zero => unfold call; rw [callWith]; exact (evaluatorFramesIn W away fresh roots 0).call cells
    | succ n =>
      rw [step]
      exact route_frame away fresh roots source n (ih (n - 3) (by omega))

end

private theorem site_le {n m : Nat} (le : n ≤ m) {a b : Call W}
    (calls : Call.le a b) (env : Env) (e : Expr) :
    callSite a n env e ⊑ callSite b m env e := by
  have h := mono (W := W) n m le
  cases e <;> simp only [callSite] <;> try exact (mono _ _ (Nat.succ_le_succ le)).expr env _
  case call f es =>
    exact M.le_bind (h.expr env f) fun _ => M.le_bind (h.args env es) fun _ => calls _ _ _
  case callMethod o k es =>
    exact M.le_bind (h.expr env o) fun _ => M.le_bind (h.expr env k) fun _ =>
      M.le_bind (getProp_le h.callLe _ _) fun _ => M.le_bind (h.args env es) fun _ => calls _ _ _

private theorem body_le {n m : Nat} (le : n ≤ m) {a b : Call W}
    (calls : Call.le a b) (env : Env) (ss : List CoreJS.Stmt) :
    body callSite a n env ss ⊑ body callSite b m env ss := by
  have stock := (mono (W := W) n m le).stmts env ss
  cases ss with
  | nil => exact stock
  | cons s rest =>
    cases rest with
    | cons => cases s <;> exact stock
    | nil =>
      cases s <;> try exact stock
      case ret e =>
        match n, m with
        | 0, _ | 1, _ | 2, _ => exact M.le_outOfFuel _
        | n + 3, m + 3 =>
          simp only [body, continueBody, execStmts]
          exact M.le_bind (M.le_map _ (site_le (by omega) calls env e)) fun _ => M.le_refl _
        | _ + 3, 0 | _ + 3, 1 | _ + 3, 2 => omega

private theorem route_le (source : Option (View p tree)) {n m : Nat} (le : n ≤ m)
    {a b : Call W} (calls : Call.le a b) :
    Call.le (route callSite source n a) (route callSite source m b) := by
  intro callee this args
  have h := mono (W := W) n m le
  have regular :
      (dispatchCall (fun x => x)
        (fun f => runLocalCall (callFn n) (if f.kind = .normal then body callSite a n else execStmts n) f)
        (converse n) callee this args : M W Val) ⊑
      dispatchCall (fun x => x)
        (fun f => runLocalCall (callFn m) (if f.kind = .normal then body callSite b m else execStmts m) f)
        (converse m) callee this args := by
    unfold dispatchCall dispatchCallWithDeferred runLocalCall hostInvoke
    repeat' first
      | exact body_le le calls _ _
      | mono_part h
      | apply AsyncPrefix.invokeBody_le h.callLe
      | mono_step
    dsimp only
    split
    · apply AsyncPrefix.invokeBody_le h.callLe
      intro promise
      apply M.le_bind (M.le_refl _)
      intro env
      apply runAsyncBody_le h.callLe
      intro localEnv stmts
      split <;> first | exact body_le le calls _ _ | exact h.stmts _ _
    · unfold ordinaryCallBody
      split <;> repeat' first | exact body_le le calls _ _ | mono_part h | mono_step
    all_goals
      dsimp only
      repeat' first | mono_part h | mono_step
  have stock := (mono (W := W) _ _ (Nat.succ_le_succ le)).call callee this args
  cases callee <;> try exact stock
  cases source <;> cases this <;> try exact regular
  simp only [route]
  split <;> first | exact M.le_refl _ | exact regular

theorem call_le (source : Option (View p tree)) (n m : Nat) (le : n ≤ m) :
    Call.le (call (W := W) source n) (call source m) := by
  induction n using Nat.strongRecOn generalizing m with
  | ind n ih =>
    cases n with
    | zero => unfold call; rw [callWith]; exact fun _ _ _ => M.le_outOfFuel _
    | succ n =>
      cases m with
      | zero => omega
      | succ m =>
        rw [step, step]
        exact route_le source (by omega) (ih (n - 3) (by omega) (m - 3) (by omega))

end EsmSplit.Approaches.Operations.RecursiveSource

end
