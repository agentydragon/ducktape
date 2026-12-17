module

public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.OpaqueFrame
public import EsmSplit.CoreJS.Schedule
public import EsmSplit.CoreJS.Scope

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

/-- Reading a live lexical binding outside the pivot region returns the same
value after replacing the pivot's heap and cell rows. -/
structure ArgumentRead (r : Nat) (s : State W) (env : Env) (x : Name) (v : Val) : Prop where
  live : readVar env x s = .ok v s
  put : ∀ H C, readVar env x (s.put r H C) = .ok v (s.put r H C)

theorem ArgumentRead.of_cell {env : Env} {x : Name} {a : Addr} {s : State W} {r : Nat} {b : Binding} {v : Val}
    (addr : env.vars.lookup x = some a) (outside : a.region ≠ r)
    (cell : s.cellAt a = some b) (value : b.value = some v) : ArgumentRead r s env x v := by
  obtain ⟨val, writable⟩ := b
  cases value
  refine ⟨by simp only [readVar, addr, M.bind_apply, getState, cell]; rfl, fun H C => ?_⟩
  simp only [readVar, addr, M.bind_apply, getState, State.cellAt_put, ite_eq_right outside, cell]
  rfl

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

/-- Everything outside the alias region is accessible except its source
binding. Objects allocated alongside that binding may be passed to a call. -/
def readArgumentAllowed (r : Nat) (source : Addr) (node : HeapNode) : Bool :=
  node.addr.region != r && node != .cell source

abbrev ArgumentEnvelope (r : Nat) (source : Addr) (node : HeapNode) : Prop :=
  readArgumentAllowed r source node = true

theorem ArgumentEnvelope.obj {r source} (a : Addr) (hr : a.region ≠ r) : ArgumentEnvelope r source (.obj a) := by
  simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, hr]

theorem ArgumentEnvelope.cell {r source} (a : Addr) (hr : a.region ≠ r) (ne : a ≠ source) :
    ArgumentEnvelope r source (.cell a) := by simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, hr, ne]

theorem ArgumentEnvelope.away {r source} : Away r (· = source) (ArgumentEnvelope r source) := by
  refine ⟨fun node hn => ?_, fun a ha eq => ?_⟩
  · exact (Bool.and_eq_true_iff.mp hn).1 |> bne_iff_ne.mp
  · subst a
    simp [ArgumentEnvelope, readArgumentAllowed] at ha

theorem ArgumentEnvelope.fresh (r : Nat) (src : Addr) (a : Addr) (runs : Runs (· ≠ src.region) r a.region) :
    ArgumentEnvelope r src (.obj a) ∧ ArgumentEnvelope r src (.cell a) := by
  have ne : a ≠ src := fun eq => runs.2 (congrArg Addr.region eq)
  simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, runs.1, ne]

theorem ArgumentEnvelope.intrinsic {r : Nat} (src : Addr) (nz : r ≠ 0) (i : Nat) : ArgumentEnvelope r src (.obj ⟨0, i⟩) := by
  simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, Ne.symm nz]

def liveRead? (r : Nat) (env : Env) (s : State W) (x : Name) :
    Option ((v : Val) ×' PLift (ArgumentRead r s env x v)) := do
  match found : env.vars.lookup x with
  | some a =>
    if outside : a.region ≠ r then
      match cell : s.cellAt a with
      | some ⟨some v, _⟩ =>
        return ⟨v, ⟨ArgumentRead.of_cell found outside cell rfl⟩⟩
      | _ => none
    else none
  | none => none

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
    match hsrc : env.vars.lookup x, hdest : env.vars.lookup name with
    | some source, some dest =>
      if own : dest.region = id + 1 then
        let ⟨frame⟩ ← checkReadArgumentAt? { s with region := call.id + 1 } (id + 1) source call.env call.stmt
        return ⟨by
          intro n
          have loc : Local (id + 1) (· = source) (execStmt n env (.decl kind name (.var x)) : M W Flow) := by
            apply decl_local (by rfl)
            · intro z hz c hc
              obtain rfl : z = x := by simpa [Expr.readsNow] using hz
              exact Or.inl (Option.some.inj (hc.symm.trans hsrc))
            · intro c hc
              exact (congrArg Addr.region (Option.some.inj (hc.symm.trans hdest))).trans own
          have reached : ∀ t : State W, t = s →
              FramesAt (id + 1) (· = source) (execStmt n call.env call.stmt) { t with region := call.id + 1 } := by
            rintro _ rfl
            exact (frame n).1
          exact ⟨frame_local_units_commuteOn loc reached, local_frame_units_commuteOn loc reached⟩⟩
      else none
    | _, _ => none
  | _ => none

end CoreJS

end
