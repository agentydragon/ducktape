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
checks the expression behind each argument, including a spread operand.
The machine runs GetIterator (#sec-getiterator) and consumes the modeled
synchronous iterator with the remaining fuel. No purity premise is needed. -/
inductive Args : List Expr → Prop
  | nil : Args []
  | cons {a : Expr} {tail : List Expr} :
      Scoped a.argument.2 → Args tail → Args (a :: tail)

private theorem ReturnsArgs.prepend (ret : ReturnsArgs w k l) (front : List Val) :
    ReturnsArgs w (.argTail front :: k) (.argTail front :: l) := by
  constructor
  · intro n vs
    cases n with
    | zero => rfl
    | succ n =>
      have same := ret.values n (front ++ vs)
      match vs with
      | [] | [_] | _ :: _ :: _ => exact same
  · intro n err
    cases n with
    | zero => rfl
    | succ n => exact ret.raised n err

/-- Fixed-environment agreement also covers operands such as variables
which only need a lookup equality, without agreement on this or home. -/
def SameExpr (w : World) (e e' : Env) (a : Expr) : Prop :=
  ∀ {k l : List Frame}, Returns w k l → ∀ n,
    (Machine.run true n (.expr e a, k) : M w Ret) = Machine.run true n (.expr e' a, l)

def SameArgs (w : World) (e e' : Env) (es : List Expr) : Prop :=
  ∀ {k l : List Frame}, ReturnsArgs w k l → ∀ n,
    (Machine.run true n (.args e es, k) : M w Ret) = Machine.run true n (.args e' es, l)

theorem SameArgs.nil : SameArgs w e e' [] := by
  intro k l ret n
  cases n with
  | zero => rfl
  | succ n => exact ret.values n []

/-- A normal operand contributes one value or all values from iteratorValues.
An abrupt iterator skips the remaining arguments and propagates the state
after its last effect. -/
theorem SameArgs.cons {a : Expr} (head : SameExpr w e e' a.argument.2)
    (tail : SameArgs w e e' es) : SameArgs w e e' (a :: es) := by
  intro k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine head (k := .argHead e a.argument.1 es :: k) (l := .argHead e' a.argument.1 es :: l) ?_ n
    constructor
    · intro m v
      cases m with
      | zero => rfl
      | succ m =>
        change advance k m (resume (hooks w m) (.val v) (.argHead e a.argument.1 es)) =
          advance l m (resume (hooks w m) (.val v) (.argHead e' a.argument.1 es))
        simp only [resume, Ret.val?, pure_bind]
        split
        · refine advanceBind (ret.raised m) rfl fun values => ?_
          exact tail (ret.prepend values) m
        · exact tail (ret.prepend [v]) m
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

theorem Args.eval (args : Args es) (agree : Agree (freeExprs es) e e')
    (ret : ReturnsArgs w k l) (n : Nat) :
    (Machine.run true n (.args e es, k) : M w Ret) = Machine.run true n (.args e' es, l) := by
  induction args generalizing k l n with
  | nil => exact SameArgs.nil ret n
  | cons head _ ih =>
    simp only [freeExprs] at agree
    exact SameArgs.cons (head (agree.mono fun x hx => List.mem_append_left _ (by simpa using hx)))
      (fun ret => ih (agree.mono fun x hx => List.mem_append_right _ hx) ret) ret n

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
for the dense and sparse arrays in the CoreJS lowering.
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

/-- CoreJS evaluates primitive operands with ArgumentListEvaluation. Run the
actual operation at the remaining bound, including effects such as the
@@hasInstance call in [InstanceofOperator](https://tc39.es/ecma262/#sec-instanceofoperator).
Only awaitValue can expose the stack at the primitive argument frame. -/
theorem Scoped.primitive {p : Prim} (ordinary : p ≠ .awaitValue) (args : Args es) :
    Scoped (.prim p es) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    exact args.eval (by simpa only [Expr.free] using agree)
      (ReturnsArgs.effect ret (.primArgs p) (fun m vs => prim (Machine.call true m) p vs)
        (by
          intro stack m vs
          match vs with
          | [] | _ :: _ :: _ => rfl
          | [_] => cases p <;> first | rfl | contradiction)
        (fun _ _ _ => rfl)) n

theorem Scoped.sparseArray (holes : List Nat) (args : Args es) :
    Scoped (.prim (.sparseArray holes) es) :=
  Scoped.primitive (by intro h; cases h) args

end EsmSplit.Approaches.Operations.MachineScope

end
