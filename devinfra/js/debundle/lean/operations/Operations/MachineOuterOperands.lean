module

public import Operations.MachineOuterOrdered

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.Machine

variable {w : World}

/-- Pending sites may save different scopes. The call itself has identical
inputs, state and remaining budget, and its two continuations agree. -/
inductive SameBoundary (w : World) : Split w → Split w → Prop where
  | over (r) : SameBoundary w (.over r) (.over r)
  | call {a b : Use} (ret : OrderedGlobalRead.Returns w [a.frame] [b.frame])
      (f : Val) (vs : List Val) (n : Nat) (s : State w) :
      SameBoundary w (.atCall ⟨a, f, vs⟩ n s) (.atCall ⟨b, f, vs⟩ n s)

theorem SameBoundary.run {u v : Split w} (h : SameBoundary w u v) (dispatch : Nat → Call w) :
    u.run dispatch = v.run dispatch := by
  cases h with
  | over => rfl
  | @call a b ret f vs n s =>
    have resume := OrderedGlobalRead.resumeRead (dispatch n f .undef vs)
      [a.frame] [b.frame] n (ret.value n) (ret.raised n)
    exact congrFun (M.bind_congr resume (fun _ => rfl : ∀ r, (Ret.flow? r : M w Flow) = Ret.flow? r)) s

private abbrev At (w : World) (i j : Config) :=
  ∀ (n : Nat) (s : State w), SameBoundary w (seek n i s) (seek n j s)

private structure Tail (w : World) (k l : List Frame) : Prop where
  value : ∀ v, At w (.ret (.val v), k) (.ret (.val v), l)
  raised : ∀ v, At w (.raise v, k) (.raise v, l)

private def Operand (e e' : Env) (arg : Expr) : Prop :=
  ∀ {k l : List Frame}, Tail w k l → At w (.expr e arg, k) (.expr e' arg, l)

private theorem variableOperand {e e' : Env} {x : Name} (h : e.vars.lookup x = e'.vars.lookup x) :
    Operand (w := w) e e' (.var x) := by
  intro k l tail n s
  cases n with
  | zero => exact .over _
  | succ n =>
    simp only [seek, Config.stop?, Config.finished?, Config.pause?, boundary, step, enter,
      readVar_agree h, map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases readVar (W := w) e' x s with
    | ok v t => exact tail.value v n t
    | throw v t => exact tail.raised v n t
    | _ => exact .over _

private theorem binaryOperand {e e' : Env} {a b : Expr} (op : BinOp)
    (left : Operand (w := w) e e' a) (right : Operand (w := w) e e' b) :
    Operand (w := w) e e' (.binary op a b) := by
  intro k l tail n s
  cases n with
  | zero => exact .over _
  | succ n =>
    apply left (k := .binaryLeft e op b :: k) (l := .binaryLeft e' op b :: l) _ n s
    constructor
    · intro x m t
      cases m with
      | zero => exact .over _
      | succ m =>
        apply right (k := .binaryRight op x :: k) (l := .binaryRight op x :: l) _ m t
        constructor
        · intro y j u
          cases j with
          | zero => exact .over _
          | succ j =>
            simp only [seek, Config.stop?, Config.finished?, Config.pause?, boundary, step, resume,
              Ret.val?, pure_bind, map_eq_pure_bind, guarded, attempt, M.bind_apply]
            cases applyBinary (hooks w j).call op x y u with
            | ok v t => exact tail.value v j t
            | throw v t => exact tail.raised v j t
            | _ => exact .over _
        · intro err j u
          cases j with
          | zero => exact .over _
          | succ j => exact tail.raised err j u
    · intro err m t
      cases m with
      | zero => exact .over _
      | succ m => exact tail.raised err m t

/-- Lexical reads and numeric literals composed with binary operations.
Coercions inside the operator use the real machine hooks. -/
def computed : Expr → Bool
  | .var _ | .num _ => true
  | .binary _ a b => computed a && computed b
  | _ => false

private theorem operand {e e' : Env} (arg : Expr) (ok : computed arg = true)
    (agree : ∀ x ∈ arg.free, e.vars.lookup x = e'.vars.lookup x) :
    Operand (w := w) e e' arg := by
  unfold computed at ok
  split at ok
  next x => exact variableOperand (agree x (by simp [Expr.free]))
  next x =>
    intro k l tail n s
    cases n with
    | zero => exact .over _
    | succ n => exact tail.value (.num x) n s
  next op a b =>
    obtain ⟨ha, hb⟩ := Bool.and_eq_true_iff.mp ok
    exact binaryOperand op (operand a ha fun x hx => agree x (by simp [Expr.free, hx]))
      (operand b hb fun x hx => agree x (by simp [Expr.free, hx]))
  next => contradiction
termination_by sizeOf arg

private structure ArgsTail (w : World) (k l : List Frame) : Prop where
  values : ∀ vs, At w (.ret (.vals vs), k) (.ret (.vals vs), l)
  raised : ∀ v, At w (.raise v, k) (.raise v, l)

private theorem argsBoundary {e e' : Env} (args : List Expr) (ok : args.all computed)
    (agree : ∀ x ∈ freeExprs args, e.vars.lookup x = e'.vars.lookup x)
    {k l : List Frame} (tail : ArgsTail w k l) : At w (.args e args, k) (.args e' args, l) := by
  induction args generalizing k l with
  | nil =>
    intro n s
    cases n with
    | zero => exact .over _
    | succ n => exact tail.values [] n s
  | cons a rest ih =>
    obtain ⟨head, more⟩ := Bool.and_eq_true_iff.mp (show computed a && rest.all computed from ok)
    have shape : a.argument = (false, a) := by cases a <;> first | rfl | contradiction
    intro n s
    cases n with
    | zero => exact .over _
    | succ n =>
      change SameBoundary w
        (seek n (.expr e a.argument.2, .argHead e a.argument.1 rest :: k) s)
        (seek n (.expr e' a.argument.2, .argHead e' a.argument.1 rest :: l) s)
      rw [shape]
      apply operand a head (fun x hx => agree x (by simp [freeExprs, hx])) _ n s
      constructor
      · intro v m t
        cases m with
        | zero => exact .over _
        | succ m =>
          apply ih more (fun x hx => agree x (by simp [freeExprs, hx]))
            (k := .argTail [v] :: k) (l := .argTail [v] :: l) _ m t
          constructor
          · intro vs j u
            cases j with
            | zero => exact .over _
            | succ j =>
              match vs with
              | [] | [_] | _ :: _ :: _ => exact tail.values _ j u
          · intro err j u
            cases j with
            | zero => exact .over _
            | succ j => exact tail.raised err j u
      · intro err m t
        cases m with
        | zero => exact .over _
        | succ m => exact tail.raised err m t

/-- Compare the boundary itself before choosing an outer handler. Covers
zero fuel, failed callee/operand reads and exceptions during coercion. -/
theorem computedBoundary {e e' : Env} {f : Name} {args : List Expr} {a b : Use}
    (ret : OrderedGlobalRead.Returns w [a.frame] [b.frame])
    (callee : e.vars.lookup f = e'.vars.lookup f) (ok : args.all computed)
    (agree : ∀ x ∈ freeExprs args, e.vars.lookup x = e'.vars.lookup x) (n : Nat) (s : State w) :
    SameBoundary w (seek n (.expr e (.var f), [.callCallee e args, a.frame]) s)
      (seek n (.expr e' (.var f), [.callCallee e' args, b.frame]) s) := by
  apply variableOperand callee _ n s
  constructor
  · intro fn m t
    cases m with
    | zero => exact .over _
    | succ m =>
      apply argsBoundary args ok agree (k := [.callArgs fn .undef, a.frame])
        (l := [.callArgs fn .undef, b.frame]) _ m t
      constructor
      · intro vs j u
        cases j with
        | zero => exact .over _
        | succ j =>
          match vs with
          | [] | [_] | _ :: _ :: _ => cases a <;> cases b <;> exact .call ret fn _ j u
      · intro v j u
        cases a <;> cases b <;> match j with
          | 0 | 1 | 2 | _+3 => exact .over _
  · intro v j u
    cases a <;> cases b <;> match j with
      | 0 | 1 | 2 | _+3 => exact .over _

end EsmSplit.Approaches.Operations.MachineOuter

end
