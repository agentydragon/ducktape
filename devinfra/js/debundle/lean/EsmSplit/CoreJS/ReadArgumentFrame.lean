module

public import EsmSplit.CoreJS.ArgumentRead
public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.LinkedStep
public import EsmSplit.CoreJS.OpaqueFrame
public import EsmSplit.CoreJS.Scope
public import EsmSplit.CoreJS.StateImage

@[expose] public section

/-! A plain argument `receiver` passes its current value, without giving the
callee its binding cell. Other argument expressions and callbacks may run
arbitrary code. The frame therefore checks their complete capability envelope. -/

namespace CoreJS

private def finishArgumentCall (n : Nat) (env : Env) (tail : List Expr) (callee receiver : Val) : M W Flow := do
  let args ← evalArgs (n + 1) env tail
  let _ ← callFn (n + 2) callee .undef (receiver :: args)
  pure .normal

private theorem capturedArgs (env : Env) (tail : List Expr) (n : Nat) :
    evalArgs (W := W) n (env.capture (freeExprs tail)) tail = evalArgs n env tail := by
  apply (same n).args
  refine ⟨rfl, rfl, fun x hx => ?_⟩
  simp only [Env.capture, lookup_filterMap, List.mem_eraseDups, hx, ite_true]

private theorem readArgumentCall_eq {s : State W} (env : Env) (fn x : Name) (tail : List Expr)
    {f v : Val} (callee : readVar env fn s = .ok f s) (receiver : readVar env x s = .ok v s) (n : Nat) :
    execStmt (n + 4) env (.expr (.call (.var fn) (.var x :: tail))) s =
      finishArgumentCall n (env.capture (freeExprs tail)) tail f v s := by
  unfold finishArgumentCall
  rw [capturedArgs]
  simp only [execStmt, evalExpr, directExprCall, evalArgs, Expr.argument, bind_assoc, pure_bind,
    M.bind_apply, callee, receiver, List.cons_append, List.nil_append]
  simp only [Bool.false_eq_true, ↓reduceIte, M.bind_apply]
  cases evalArgs (W := W) (n + 1) env tail s <;> rfl

/-- The real expression statement's reached-state frame. Both live values and
the captures of the *remaining* arguments must be safe. In particular, a class
method that closes over the protected receiver binding invalidates the envelope.
Callbacks, host calls and abrupt outcomes use the same evaluator as the move checker. -/
theorem readArgumentCall_frame {s : State W} {G : Nat → Prop} {R : Addr → Prop}
    {A : HeapNode → Prop} {r : Nat} (env : Env) (fn x : Name) (tail : List Expr)
    {f v : Val} (callee : ArgumentRead r s env fn f) (receiver : ArgumentRead r s env x v)
    (hf : SafeVal A f) (hv : SafeVal A v) (hs : ∀ node ∈ (env.capture (freeExprs tail)).nodes, A node)
    (away : Away r R A) (fresh : ∀ a : Addr, Runs G r a.region → A (.obj a) ∧ A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (access : Access [] A s) (runs : Runs G r s.region) (n : Nat) :
    let step := execStmt n env (.expr (.call (.var fn) (.var x :: tail)))
    FramesAt r R step s ∧ (step s).Accessible [] A (FlowSafe A) := by
  match n with
  | 0 | 1 | 2 => exact ⟨⟨fun _ _ => rfl, trivial⟩, trivial⟩
  | 3 =>
    refine ⟨⟨fun H C => ?_, ?_⟩, ?_⟩ <;>
      simp only [execStmt, evalExpr, directExprCall, evalArgs, Expr.argument, M.bind_apply, callee.live, callee.put] <;>
      first | rfl | trivial
  | n + 4 =>
    dsimp only
    let tailEnv := env.capture (freeExprs tail)
    have frame : ReachFrame G r R [] A (FlowSafe A) (finishArgumentCall (W := W) n tailEnv tail f v) := by
      apply ((evaluatorFramesIn W away fresh intrinsic (n + 1)).args [] tailEnv tail hs).bind
      intro args hargs
      apply ((evaluatorFramesIn W away fresh intrinsic (n + 2)).call [] f .undef (v :: args) hf
        (by simp [SafeVal, Val.nodes]) (by simpa only [List.forall_mem_cons] using And.intro hv hargs)).bind
      intro _ _
      exact reachFrame_pure r R [] A Flow.normal (P := FlowSafe A) (FlowSafe.normal A)
    have orig := readArgumentCall_eq env fn x tail callee.live receiver.live n
    refine ⟨⟨fun H C => ?_, ?_⟩, ?_⟩
    · rw [orig, readArgumentCall_eq env fn x tail (callee.put H C) (receiver.put H C) n]
      exact (frame.framesAt s access runs).replace H C
    · rw [orig]
      exact (frame.framesAt s access runs).preserves
    · rw [orig]
      exact frame.accessible s access runs

/-- Certify a direct call at a reached state. The checked result covers every
fuel and outcome, including reentry through getters or host functions. An
operations schedule needs this premise at every reachable crossing state. -/
def checkReadArgumentAt? (s : State W) (r : Nat) (source : Addr) (env : Env) :
    (st : Stmt) → Option (PLift (∀ n,
      let step := execStmt n env st
      let A := fun node => readArgumentAllowed r source node = true
      FramesAt r (· = source) step s ∧ (step s).Accessible [] A (FlowSafe A)))
  | .expr (.call (.var fn) (.var x :: tail)) => do
    guard (env.vars.lookup x == some source)
    let allowed := readArgumentAllowed r source
    if region : r ≠ 0 ∧ s.region ≠ r ∧ s.region ≠ source.region then
      let ⟨f, ⟨callee⟩⟩ ← liveRead? r env s fn
      let ⟨v, ⟨receiver⟩⟩ ← liveRead? r env s x
      if checked : accessOk s [] allowed = true ∧ f.nodes.all allowed = true ∧
          v.nodes.all allowed = true ∧ (env.capture (freeExprs tail)).nodes.all allowed = true then
        have ⟨access, fsafe, vsafe, scope⟩ := checked
        return ⟨fun n => readArgumentCall_frame env fn x tail callee receiver
          (List.all_eq_true.mp fsafe) (List.all_eq_true.mp vsafe) (List.all_eq_true.mp scope)
          ArgumentEnvelope.away (ArgumentEnvelope.fresh r source) (ArgumentEnvelope.intrinsic source region.1)
          (accessOk_sound access) region.2 n⟩
      else none
    else none
  | _ => none

/-- Check the outer binding read by a following alias against the actual call
and scopes. Both orders of normal completion produce the same complete state. -/
def checkCallAliasAt? (s : State W) (call : LinkedUnit) : (alias : LinkedUnit) →
    Option (PLift (∀ n,
      CommuteOn (· = s) (unitStep n call) (unitStep n alias) ∧
      CommuteOn (· = s) (unitStep n alias) (unitStep n call)))
  | (id, .decl kind name (.var x), env) => do
    let a ← argumentAlias? (id + 1) env name x
    let ⟨frame⟩ ← checkReadArgumentAt? { s with region := call.id + 1 } (id + 1) a.source call.env call.stmt
    return ⟨by
      intro n
      have loc : Local (id + 1) (· = a.source) (execStmt n env (.decl kind name (.var x)) : M W Flow) := by
        apply decl_local (by rfl)
        · intro z hz c hc
          obtain rfl : z = x := by simpa [Expr.readsNow] using hz
          exact Or.inl (Option.some.inj (hc.symm.trans a.read))
        · intro c hc
          exact (congrArg Addr.region (Option.some.inj (hc.symm.trans a.write))).trans a.own
      have reached : ∀ t : State W, t = s →
          FramesAt (id + 1) (· = a.source) (execStmt n call.env call.stmt) { t with region := call.id + 1 } := by
        rintro _ rfl
        exact (frame n).1
      exact ⟨frame_local_units_commuteOn loc reached, local_frame_units_commuteOn loc reached⟩⟩
  | _ => none

end CoreJS

end
