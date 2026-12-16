module

public import Operations.MachineScope

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns resumeRead)

variable {w : World} {e e' : Env} {k l : List Frame} {es : List Expr}

/-- The list-valued analogue of Returns. Both outcomes carry the state
produced by the operands, including any effects before an abrupt exit. -/
structure ReturnsArgs (w : World) (k l : List Frame) : Prop where
  values : ∀ n vs, (Machine.run true n (.ret (.vals vs), k) : M w Ret) =
    Machine.run true n (.ret (.vals vs), l)
  raised : ∀ n v, (Machine.run true n (.raise v, k) : M w Ret) =
    Machine.run true n (.raise v, l)

/-- [ArgumentListEvaluation](https://tc39.es/ecma262/#sec-runtime-semantics-argumentlistevaluation)
without spread. Each element supplies its own scope proof; this makes no
claim that its effects are local or that it commutes with another unit. -/
inductive Args : List Expr → Prop
  | nil : Args []
  | cons {a : Expr} {tail : List Expr} :
      a.argument.1 = false → Scoped a → Args tail → Args (a :: tail)

private theorem ReturnsArgs.prepend (ret : ReturnsArgs w k l) (v : Val) :
    ReturnsArgs w (.argTail [v] :: k) (.argTail [v] :: l) := by
  constructor
  · intro n vs
    cases n with
    | zero => rfl
    | succ n =>
      have same := ret.values n (v :: vs)
      match vs with
      | [] | [_] | _ :: _ :: _ => exact same
  · intro n err
    cases n with
    | zero => rfl
    | succ n => exact ret.raised n err

theorem Args.eval (args : Args es) (agree : Agree (freeExprs es) e e')
    (ret : ReturnsArgs w k l) (n : Nat) :
    (Machine.run true n (.args e es, k) : M w Ret) = Machine.run true n (.args e' es, l) := by
  induction args generalizing k l n with
  | nil =>
    cases n with
    | zero => rfl
    | succ n => exact ret.values n []
  | @cons a tail plain head _ ih =>
    cases n with
    | zero => rfl
    | succ n =>
      have enter (env : Env) (stack : List Frame) :
          (Machine.run true (n+1) (.args env (a :: tail), stack) : M w Ret) =
            Machine.run true n (.expr env a, .argHead env false tail :: stack) := by
        cases a <;> first | rfl | contradiction
      rw [enter, enter]
      simp only [freeExprs] at agree
      apply head (agree.mono fun x hx => List.mem_append_left _ hx) _ n
      constructor
      · intro m v
        cases m with
        | zero => rfl
        | succ m => exact ih (agree.mono fun x hx => List.mem_append_right _ hx) (ret.prepend v) m
      · intro m err
        cases m with
        | zero => rfl
        | succ m => exact ret.raised m err

/-- Consume the argument values at the remaining machine bound. A throw
while evaluating an operand bypasses the frame and its effect. -/
theorem ReturnsArgs.effect (ret : Returns w k l) (frame : Frame) (action : Nat → List Val → M w Val)
    (value : ∀ stack n vs,
      (Machine.run true (n+1) (.ret (.vals vs), frame :: stack) : M w Ret) =
        (Next.over stack <$> guarded (do give (.val (← action n vs))) >>= Machine.run true n))
    (raised : ∀ stack n err,
      (Machine.run true (n+1) (.raise err, frame :: stack) : M w Ret) =
        Machine.run true n (.raise err, stack)) :
    ReturnsArgs w (frame :: k) (frame :: l) := by
  constructor
  · intro n vs
    cases n with
    | zero => rfl
    | succ n =>
      rw [value, value]
      exact resumeRead (action n vs) k l n (ret.value n) (ret.raised n)
  · intro n err
    cases n with
    | zero => rfl
    | succ n => rw [raised, raised, ret.raised]

/-- [ArrayAccumulation](https://tc39.es/ecma262/#sec-runtime-semantics-arrayaccumulation)
for dense arrays and elisions in the CoreJS lowering, without spread.
Both array finish frames allocate after the last element. A throw
bypasses the allocation, even if earlier elements ran user code. -/
theorem Scoped.array (args : Args es) : Scoped (.arr es) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    exact args.eval (by simpa only [Expr.free] using agree)
      (ReturnsArgs.effect ret .arrayDone (fun _ vs => do return .obj (← alloc (arrayObject vs)))
        (by
          intro stack m vs
          match vs with
          | [] | [_] | _ :: _ :: _ => simp only [bind_assoc, pure_bind]; rfl)
        (fun _ _ _ => rfl)) n

theorem Scoped.sparseArray (holes : List Nat) (args : Args es) :
    Scoped (.prim (.sparseArray holes) es) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    exact args.eval (by simpa only [Expr.free] using agree)
      (ReturnsArgs.effect ret (.primArgs (.sparseArray holes)) (fun _ vs => Val.obj <$> alloc (sparseArrayObject holes vs))
        (by
          intro stack m vs
          match vs with
          | [] | [_] | _ :: _ :: _ => rfl)
        (fun _ _ _ => rfl)) n

end EsmSplit.Approaches.Operations.MachineScope

end
