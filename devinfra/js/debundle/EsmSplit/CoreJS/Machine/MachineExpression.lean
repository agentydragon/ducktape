module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.PrimitiveLiteral

public section

namespace CoreJS.Machine

variable {w : World} {s t u z : State w} {env : Env} {a b : Expr} {x y v : Val} {i j : Nat}

/-- Evaluate an expression above arbitrary saved frames. Account for its
own transitions and pass the resulting state to the continuation. The
remaining budget can be zero. -/
@[expose] def Evaluates (s : State w) (env : Env) (a : Expr) (cost : Nat) (v : Val) (t : State w) : Prop :=
  ∀ k n, run (n + cost) (.expr env a, k) s = run n (.ret (.val v), k) t

/-- A primitive literal returns to the pending frames in one tick. -/
theorem literalStep {e : Expr} {v : Val} (hit : e.literalValue? = some v)
    (env : Env) (k : List Frame) (n : Nat) :
    (run (n+1) (.expr env e, k) : M w Ret) = run n (.ret (.val v), k) := by
  cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;> subst hit <;> rfl

theorem resumeValue {m : M w Val} (hit : m s = .ok v t) (k : List Frame) (n : Nat) :
    ((Next.over k <$> guarded (do give (.val (← m)))) >>= run n) s =
      run n (.ret (.val v), k) t := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, hit]
  rfl

theorem Evaluates.named {name : Name} (live : readVar env name s = .ok v s) :
    Evaluates s env (.var name) 1 v s :=
  fun k n => resumeValue live k n

/-- [GetValue](https://tc39.es/ecma262/#sec-getvalue) with a literal
String key. The base may allocate the receiver. Inspect the property in
the resulting store and keep any effects of the read. -/
theorem Evaluates.member {key : String} (base : Evaluates s env a i x t)
    (get : ∀ n, getProp (call n) x (.str key) t = .ok v u) :
    Evaluates s env (.get a (.str key)) (i + 4) v u := by
  intro k n
  rw [show n + (i + 4) = n + 3 + i + 1 by omega]
  change run (n + 3 + i) (.expr env a, .getBase env (.str key) :: k) s = _
  rw [base]
  exact resumeValue (get n) k n

/-- [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) and
[EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew) save the callee
before ArgumentListEvaluation. Both argument lists start in the state
left by the callee. A call supplies undefined as thisValue. Construction
uses the saved value as newTarget too. -/
theorem Evaluates.beforeArguments (callee : Evaluates s env a i v t) (es : List Expr)
    (k : List Frame) (n : Nat) :
    run (n+1+i+1) (.expr env (.call a es), k) s =
      run n (.args env es, .callArgs v .undef :: k) t ∧
    run (n+1+i+1) (.expr env (.new a es), k) s =
      run n (.args env es, .newArgs v :: k) t :=
  ⟨callee (.callCallee env es :: k) (n+1), callee (.newCallee env es :: k) (n+1)⟩

/-- Evaluate both operands in order before applying the operation. -/
theorem Evaluates.operands (left : Evaluates s env a i x t) (right : Evaluates t env b j y u)
    (op : BinOp) (k : List Frame) (n : Nat) :
    run (n + (i + j + 2)) (.expr env (.binary op a b), k) s =
      run n (.ret (.val y), .binaryRight op x :: k) u := by
  rw [show n + (i + j + 2) = n + j + 1 + i + 1 by omega]
  change run (n + j + 1 + i) (.expr env a, .binaryLeft env op b :: k) s = _
  rw [left]
  exact right (.binaryRight op x :: k) n

theorem Evaluates.binary {op : BinOp} (left : Evaluates s env a i x t)
    (right : Evaluates t env b j y u) (operation : ∀ n, applyBinary (call n) op x y u = .ok v z) :
    Evaluates s env (.binary op a b) (i + j + 3) v z := by
  intro k n
  rw [show n + (i + j + 3) = n + 1 + (i + j + 2) by omega, left.operands right]
  exact resumeValue (operation n) k n

/-- A machine expression returns to any continuation after exactly `cost`
transitions. A prefix with too little fuel cannot already have thrown,
returned, or reached an unsupported operation. -/
structure ExactEval (s : State w) (env : Env) (e : Expr) (cost : Nat) (v : Val) (t : State w) : Prop where
  done : Evaluates s env e cost v t
  short : ∀ k n, n < cost → run n (.expr env e, k) s = .fuel

theorem ExactEval.literal (hit : a.literalValue? = some v) : ExactEval s env a 1 v s :=
  ⟨fun k n => congrFun (literalStep hit env k n) s, by
    intro k n lt
    have : n = 0 := by omega
    subst n
    rfl⟩

theorem ExactEval.named {name : Name} (live : readVar env name s = .ok v s) :
    ExactEval s env (.var name) 1 v s :=
  ⟨Evaluates.named live, by
    intro k n lt
    have : n = 0 := by omega
    subst n
    rfl⟩

theorem ExactEval.unary {op : UnOp} (arg : ExactEval s env a i x t) (ordinary : op ≠ .typeof)
    (operation : unop t op x = .ok v) : ExactEval s env (.unary op a) (i + 2) v t := by
  have enter (k : List Frame) (n : Nat) :
      run (n+1) (.expr env (.unary op a), k) s =
        run n (.expr env a, .unaryOperand op :: k) s := by
    cases op <;> first | rfl | contradiction
  constructor
  · intro k n
    rw [show n + (i+2) = n+1+i+1 by omega, enter, arg.done]
    change ((Next.over k <$> guarded (do give (.val (← lift (unop (← getState) op x))))) >>=
      run n) t = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, getState, operation]
    rfl
  · intro k n lt
    cases n with
    | zero => rfl
    | succ n =>
      rw [enter]
      by_cases h : n < i
      · exact arg.short _ _ h
      rw [show n = 0 + i by omega, arg.done]
      rfl

theorem ExactEval.binary {op : BinOp} (left : ExactEval s env a i x t)
    (right : ExactEval t env b j y u) (operation : ∀ n, applyBinary (call n) op x y u = .ok v z) :
    ExactEval s env (.binary op a b) (i + j + 3) v z := by
  refine ⟨left.done.binary right.done operation, ?_⟩
  intro k n lt
  cases n with
  | zero => rfl
  | succ n =>
    change run n (.expr env a, .binaryLeft env op b :: k) s = _
    by_cases h : n < i
    · exact left.short _ _ h
    rw [show n = n - i + i by omega, left.done]
    generalize h₁ : n - i = m
    cases m with
    | zero => rfl
    | succ m =>
      change run m (.expr env b, .binaryRight op x :: k) t = _
      by_cases h₂ : m < j
      · exact right.short _ _ h₂
      rw [show m = 0 + j by omega, right.done]
      rfl

/-- The empty continuation needs one further transition to return a value. -/
theorem ExactEval.result (h : ExactEval s env a i x t) (n : Nat) :
    (hooks w n).expr env a s = if n < i + 1 then .fuel else .ok x t := by
  change (run n (.expr env a, []) >>= Ret.val?) s = _
  by_cases lt : n < i
  · rw [M.bind_apply, h.short _ _ lt, ite_eq_left (by omega)]
  rw [show n = n - i + i by omega, M.bind_apply, h.done]
  generalize hh : n - i = m
  cases m with
  | zero => rw [ite_eq_left (by omega)]; rfl
  | succ m => rw [ite_eq_right (by omega)]; rfl

/-- A single value and cost across stores, environments and host worlds.
The witness uses the machine's operators, including their refusal paths. -/
structure ClosedEval (e : Expr) where
  value : Val
  cost : Nat
  exactRun : ∀ w (s : State w) env, ExactEval s env e cost value s

namespace ExactEval

theorem sameUnary {op : UnOp} {v : Val} (ordinary : op ≠ .typeof)
    (plain : (v matches .host _) = false) (s : State w) {w' : World} (t : State w') :
    unop s op v = unop t op v := by
  cases op <;> first | rfl | contradiction | (cases v <;> first | rfl | contradiction)

/-- Check the operation once. Exclude typeof, which can inspect the heap,
and opaque host operands whose truthiness can depend on the world. -/
@[expose] def unaryValue? (sample : State w) (op : UnOp) (x : Val) :
    Option {v : Val // op ≠ .typeof ∧ ∀ w (s : State w), unop s op x = .ok v} := do
  if ordinary : op ≠ .typeof then
    if plain : (x matches .host _) = false then
      match hit : unop sample op x with
      | .ok v => return ⟨v, ordinary, fun _ s => (sameUnary ordinary plain s sample).trans hit⟩
      | _ => none
    else none
  else none

/-- ApplyStringOrNumericBinaryOperator without invoking ToPrimitive on
an object or consulting a world's host identity classifier. -/
@[expose] def binaryValue? (op : BinOp) (x y : Val) :
    Option {v : Val // ∀ w (s : State w) n, applyBinary (call n) op x y s = .ok v s} := do
  if direct : objectAddition op x y = false then
    if arith : op.comparison = false then
      match hit : binop op x y with
      | .ok v => return ⟨v, by
          intro w s n
          simp only [applyBinary, direct, Bool.false_eq_true, ↓reduceIte, binop_arithmetic arith, hit]
          rfl⟩
      | _ => none
    else none
  else none

end ExactEval

namespace ClosedEval

def check? (sample : State w) : (e : Expr) → Option (ClosedEval e)
  | .unary op a => do
    let x ← check? sample a
    let ⟨v, ordinary, hit⟩ ← ExactEval.unaryValue? sample op x.value
    return ⟨v, x.cost + 2, fun w s env => (x.exactRun w s env).unary ordinary (hit w s)⟩
  | .binary op a b => do
    let x ← check? sample a
    let y ← check? sample b
    let ⟨v, hit⟩ ← ExactEval.binaryValue? op x.value y.value
    return ⟨v, x.cost + y.cost + 3, fun w s env =>
      (x.exactRun w s env).binary (y.exactRun w s env) (hit w s)⟩
  | e => match hit : e.literalValue? with
    | some v => some ⟨v, 1, fun _ _ _ => .literal hit⟩
    | none => none

end ClosedEval

/-- With no enclosing frames, return the actual operation result. Keep
throws and unsupported comparisons as well as successful values. -/
theorem Evaluates.binaryResult (left : Evaluates s env a i x t) (right : Evaluates t env b j y u)
    (op : BinOp) (n : Nat) :
    (run (n + (i + j + 4)) (.expr env (.binary op a b), []) >>= Ret.val?) s =
      applyBinary (call (n+1)) op x y u := by
  rw [show n + (i + j + 4) = n + 2 + (i + j + 2) by omega, M.bind_apply, left.operands right]
  rw [← M.bind_apply]
  change ((Next.over [] <$> guarded (do give (.val (← applyBinary (call (n+1)) op x y)))) >>=
    run (n+1) >>= Ret.val?) u = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases applyBinary (call (n+1)) op x y u <;> rfl

/-- Form a property reference before evaluating the RHS. The saved base
survives reentry. The write acts on the store left by the RHS. -/
theorem Evaluates.assignMember {key : JSString} (base : Evaluates s env a i x t)
    (rhs : Evaluates t env b j v u) (put : ∀ n, setProp (call n) x (.str key) v u = .ok () z) :
    Evaluates s env (.assign (.member a (.str key)) b) (i + j + 7) v z := by
  intro k n
  rw [show n + (i + j + 7) = n + 1 + j + 4 + i + 2 by omega]
  change run (n + 1 + j + 4 + i) (.expr env a,
    .targetBase env (.str key) :: .assignTarget env b :: k) s = _
  rw [base]
  change run (n + 1 + j) (.expr env b, .assignPut env (.prop x (.str key)) :: k) t = _
  rw [rhs]
  change ((Next.over k <$> guarded (do
    setProp (call n) x (.str key) v
    give (.val v))) >>= run n) u = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, put n]
  rfl

end CoreJS.Machine

end
