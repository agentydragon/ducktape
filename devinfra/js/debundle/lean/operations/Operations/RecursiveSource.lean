module

public import Operations.LiveClosureSource

public section

namespace EsmSplit.Approaches.Operations.RecursiveSource

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

/-- Enter the existing expression rule only for a single returned expression.
Three ticks pay for the statement list, return and root expression. -/
private def body (next : Call W) (fuel : Nat) (env : Env) : List CoreJS.Stmt → M W Flow
  | [.ret e] =>
    match fuel with
    | n + 3 => continueBody (Flow.ret <$> callSite next n env e) (execStmts (n + 2) env [])
    | _ => execStmts fuel env [.ret e]
  | ss => execStmts fuel env ss

private theorem body_stock (n : Nat) :
    body (W := W) (callFn (n - 3)) n = execStmts n := by
  funext env ss
  unfold body
  split
  · split
    · simp only [Nat.succ_sub_succ_eq_sub, Nat.sub_zero, callSite_stock, execStmts, execStmt]
    · rfl
  · rfl

/-- Keep ordinary dispatch in charge of proxy resolution, closure selection,
deferred calls and conversations. Only a normal local body gets the next call. -/
private def route (source : Option (View p tree)) (n : Nat) (next : Call W) : Call W :=
  fun callee this args =>
    match callee with
    | .obj a =>
      let regular := dispatchCall (fun x => x)
        (fun f => runLocalCall (if f.kind = .normal then body next n else execStmts n) f)
        (converse n) callee this args
      match source, this with
      | some view, .obj addr => if a = functionToString then LiveClosureSource.read view addr else regular
      | _, _ => regular
    | _ => callFn (n + 1) callee this args

def call (source : Option (View p tree)) : Nat → Call W
  | 0 => callFn 0
  | n + 1 => route source n (call source (n - 3))
termination_by n => n

theorem call_stock (n : Nat) :
    call (W := W) (p := p) (tree := tree) none n = callFn n := by
  induction n using Nat.strongRecOn with
  | ind n ih =>
    cases n with
    | zero => rw [call]
    | succ n =>
      rw [call, ih (n - 3) (by omega)]
      funext callee this args
      cases callee <;> simp only [route, body_stock, ite_self] <;> rfl

theorem run_stock (d : Display) (n : Nat) (program : Program) :
    run (call (p := p) (tree := tree) none) d n program = runProgram W d n program := by
  rw [show call (W := W) (p := p) (tree := tree) none = callFn from funext call_stock]
  exact LiveClosureSource.run_stock W d n program

theorem intrinsic (view : View p tree) (n : Nat) (addr : Addr) (args : List Val) :
    call (some view) (n + 1) (.obj functionToString) (.obj addr) args =
      dispatch view (n + 1) (.obj functionToString) (.obj addr) args := by
  rw [call]
  simp only [route, dispatch, ↓reduceIte]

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
    body a n env ss ⊑ body b m env ss := by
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
    Call.le (route source n a) (route source m b) := by
  intro callee this args
  have h := mono (W := W) n m le
  have regular :
      (dispatchCall (fun x => x)
        (fun f => runLocalCall (if f.kind = .normal then body a n else execStmts n) f)
        (converse n) callee this args : M W Val) ⊑
      dispatchCall (fun x => x)
        (fun f => runLocalCall (if f.kind = .normal then body b m else execStmts m) f)
        (converse m) callee this args := by
    unfold dispatchCall dispatchCallWithDeferred runLocalCall hostInvoke
    repeat' first
      | exact body_le le calls _ _
      | mono_part h
      | apply AsyncPrefix.invokeBody_le
      | mono_step
    dsimp only
    split
    · apply AsyncPrefix.invokeBody_le
      intro promise
      apply M.le_bind (M.le_refl _)
      intro env
      apply runAsyncBody_le
      intro localEnv stmts
      split <;> first | exact body_le le calls _ _ | exact h.stmts _ _
    · unfold ordinaryCallBody
      split <;> repeat' first | exact body_le le calls _ _ | mono_part h | mono_step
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
    | zero => rw [call]; exact fun _ _ _ => M.le_outOfFuel _
    | succ n =>
      cases m with
      | zero => omega
      | succ m =>
        rw [call, call]
        exact route_le source (by omega) (ih (n - 3) (by omega) (m - 3) (by omega))

end EsmSplit.Approaches.Operations.RecursiveSource

end
