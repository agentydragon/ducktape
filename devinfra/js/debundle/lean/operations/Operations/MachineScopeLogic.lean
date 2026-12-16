module

public import Operations.MachineScope

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {e e' : Env} {k l : List Frame} {a b c : Expr}

/-- [The typeof Operator](https://tc39.es/ecma262/#sec-typeof-operator).
An unresolvable name returns "undefined"; a resolved binding still has
to be read and can throw in the temporal dead zone. -/
private theorem typeofName {x : Name} (same : e.vars.lookup x = e'.vars.lookup x)
    (ret : Returns w k l) (n : Nat) :
    (Machine.run true (n+1) (.expr e (.unary .typeof (.var x)), k) : M w Ret) =
      Machine.run true (n+1) (.expr e' (.unary .typeof (.var x)), l) := by
  let start (env : Env) : M w Next :=
    if (env.vars.lookup x).isNone then give (.val (.str "undefined"))
    else do
      let v ← readVar env x
      give (.val (← lift (unop (← getState) .typeof v)))
  change (Next.over k <$> guarded (start e) >>= Machine.run true n) =
    (Next.over l <$> guarded (start e') >>= Machine.run true n)
  simp only [start, same, readVar_agree same]
  split
  · exact ret.value n (.str "undefined")
  · let m : M w Val := do
      let v ← readVar e' x
      lift (unop (← getState) .typeof v)
    simpa only [m, bind_assoc] using
      OrderedGlobalRead.resumeRead m k l n (ret.value n) (ret.raised n)

/-- [Unary Operators](https://tc39.es/ecma262/#sec-unary-operators).
For CoreJS operators on an evaluated operand, run the actual coercion
in the state left by the operand, including any failure. -/
theorem Scoped.unary (op : UnOp) (operand : Scoped a) : Scoped (.unary op a) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    have usual := operand agree (effect ret (.unaryOperand op)
      (fun _ v => do lift (unop (← getState) op v))
      (fun _ _ _ => rfl) (fun _ _ _ => rfl)) n
    cases op <;> try exact usual
    cases a <;> try exact usual
    exact typeofName (agree.vars _ (by simp [Expr.free])) ret n

/-- [Comma Operator](https://tc39.es/ecma262/#sec-comma-operator).
Discard the first value, keeping its effects. An abrupt completion
bypasses the right operand and unwinds into the original continuation. -/
theorem Scoped.seq (left : Scoped a) (right : Scoped b) : Scoped (.seq a b) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    simp only [Expr.free] at agree
    apply left (agree.mono fun x hx => List.mem_append_left _ hx)
      (k := .seqLeft e b :: k) (l := .seqLeft e' b :: l) _ n
    constructor
    · intro m _
      cases m with
      | zero => rfl
      | succ m => exact right (agree.mono fun x hx => List.mem_append_right _ hx) ret m
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

/-- A test chooses a continuation without running the other one.
A throw from the operand skips the test; a failed test skips both arms. -/
theorem branch (unwind : ∀ n v, (Machine.run true n (.raise v, k) : M w Ret) =
    Machine.run true n (.raise v, l)) (frame : Env → Frame)
    (test : Val → M w Bool) (yes no : Val → Env → Next)
    (value : ∀ env stack n v,
      (Machine.run true (n+1) (.ret (.val v), frame env :: stack) : M w Ret) =
        (Next.over stack <$> guarded (do
          if ← test v then pure (yes v env) else pure (no v env)) >>= Machine.run true n))
    (raised : ∀ env stack n v,
      (Machine.run true (n+1) (.raise v, frame env :: stack) : M w Ret) =
        Machine.run true n (.raise v, stack))
    (onTrue : ∀ v n, (Machine.run true n (Next.over k (yes v e)) : M w Ret) =
      Machine.run true n (Next.over l (yes v e')))
    (onFalse : ∀ v n, (Machine.run true n (Next.over k (no v e)) : M w Ret) =
      Machine.run true n (Next.over l (no v e'))) :
    Returns w (frame e :: k) (frame e' :: l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      rw [value, value]
      funext s
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
      cases test v s with
      | ok b next =>
        cases b with
        | true => exact congrFun (onTrue v n) next
        | false => exact congrFun (onFalse v n) next
      | throw t next => exact congrFun (unwind n t) next
      | _ => rfl
  · intro n v
    cases n with
    | zero => rfl
    | succ n => rw [raised, raised, unwind]

/-- [Binary Logical Operators](https://tc39.es/ecma262/#sec-binary-logical-operators).
For && and || use the machine's ToBoolean test; ?? tests nullishness.
Short-circuiting returns the original value, without evaluating the RHS. -/
theorem Scoped.logical (op : LogOp) (left : Scoped a) (right : Scoped b) :
    Scoped (.logical op a b) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    apply left (agree.mono fun x hx => List.mem_append_left _ hx) _ n
    exact branch ret.raised (fun env => .logicalLeft env op b)
      (fun v => lift (shortCircuits op v w.hostObject))
      (fun v _ => (.ret (.val v), [])) (fun _ env => (.expr env b, []))
      (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl)
      (fun v m => ret.value m v)
      (fun _ m => right (agree.mono fun x hx => List.mem_append_right _ hx) ret m)

/-- [Conditional Operator](https://tc39.es/ecma262/#sec-conditional-operator).
Both arms must have scope evidence; only the selected arm runs. -/
theorem Scoped.cond (test : Scoped a) (yes : Scoped b) (no : Scoped c) :
    Scoped (.cond a b c) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    apply test (agree.mono fun x hx => List.mem_append_left _ hx) _ n
    have arms : Agree (b.free ++ c.free) e e' := agree.mono fun x hx => List.mem_append_right _ hx
    exact branch ret.raised (fun env => .condTest env b c) (fun v => lift (toBoolean v w.hostObject))
      (fun _ env => (.expr env b, [])) (fun _ env => (.expr env c, []))
      (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl)
      (fun _ m => yes (arms.mono fun x hx => List.mem_append_left _ hx) ret m)
      (fun _ m => no (arms.mono fun x hx => List.mem_append_right _ hx) ret m)

end EsmSplit.Approaches.Operations.MachineScope

end
