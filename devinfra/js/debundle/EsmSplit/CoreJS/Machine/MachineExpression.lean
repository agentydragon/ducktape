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
