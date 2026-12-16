module

public import Operations.OrderedGlobalRead

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns Immediate resumeRead initializeDecl)

variable {w : World} {e e' : Env} {k l : List Frame} {a b : Expr}

/-- A subexpression may save either environment on the stack. It has to
deliver the same outcome to any two continuations agreeing on values and
throws. This is exact at each step bound, including exhaustion. A pause
can expose the saved frames themselves, so this law needs a separate
argument for any expression that can suspend its current activation. -/
def Scoped (a : Expr) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree a.free e e' → ∀ {k l : List Frame}, Returns w k l →
    ∀ n, (Machine.run true n (.expr e a, k) : M w Ret) = Machine.run true n (.expr e' a, l)

/-- A value-consuming frame whose effect is independent of the saved
environment. The effect may run user code; unwinding bypasses it. -/
theorem effect (ret : Returns w k l) (frame : Frame) (action : Nat → Val → M w Val)
    (value : ∀ stack n v,
      (Machine.run true (n+1) (.ret (.val v), frame :: stack) : M w Ret) =
        (Next.over stack <$> guarded (do give (.val (← action n v))) >>= Machine.run true n))
    (raised : ∀ stack n v,
      (Machine.run true (n+1) (.raise v, frame :: stack) : M w Ret) =
        Machine.run true n (.raise v, stack)) :
    Returns w (frame :: k) (frame :: l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      rw [value, value]
      exact resumeRead (action n v) k l n (ret.value n) (ret.raised n)
  · intro n v
    cases n with
    | zero => rfl
    | succ n => rw [raised, raised, ret.raised]

/-- The second operand runs with the first value saved in the frame.
An exception from the first operand skips the second operand altogether. -/
theorem operands (left : Scoped a) (right : Scoped b)
    (agree : Agree (a.free ++ b.free) e e') (ret : Returns w k l)
    (first : Env → Frame) (second : Val → Frame)
    (next : ∀ v, Returns w (second v :: k) (second v :: l))
    (value : ∀ env stack n v,
      (Machine.run true (n+1) (.ret (.val v), first env :: stack) : M w Ret) =
        Machine.run true n (.expr env b, second v :: stack))
    (raised : ∀ env stack n v,
      (Machine.run true (n+1) (.raise v, first env :: stack) : M w Ret) =
        Machine.run true n (.raise v, stack)) (n : Nat) :
    (Machine.run true n (.expr e a, first e :: k) : M w Ret) =
      Machine.run true n (.expr e' a, first e' :: l) := by
  apply left (agree.mono fun x hx => List.mem_append_left _ hx) _ n
  constructor
  · intro m v
    cases m with
    | zero => rfl
    | succ m =>
      rw [value, value]
      exact right (agree.mono fun x hx => List.mem_append_right _ hx) (next v) m
  · intro m v
    cases m with
    | zero => rfl
    | succ m => rw [raised, raised, ret.raised]

/-- [GetValue](https://tc39.es/ecma262/#sec-getvalue) on a computed property.
The actual base is the receiver, even when the descriptor is inherited. -/
theorem Scoped.get (base : Scoped a) (key : Scoped b) : Scoped (.get a b) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine operands base key agree ret (fun env => .getBase env b) Frame.getKey ?_
      (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n
    intro receiver
    exact effect ret _ (fun m v => getProp (Machine.call true m) receiver v)
      (fun _ _ _ => rfl) (fun _ _ _ => rfl)

/-- Evaluate both operands left to right, then let the machine perform
the operator, including any user code reached during coercion. -/
theorem Scoped.binary (op : BinOp) (left : Scoped a) (right : Scoped b) :
    Scoped (.binary op a b) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine operands left right agree ret (fun env => .binaryLeft env op b) (Frame.binaryRight op) ?_
      (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n
    intro x
    exact effect ret _ (fun m v => applyBinary (Machine.call true m) op x v)
      (fun _ _ _ => rfl) (fun _ _ _ => rfl)

/-- Build evidence bottom up; no value, descriptor, or world is inspected. -/
def check : (a : Expr) → Option (PLift (Scoped a))
  | .var x => some ⟨by
    intro w e e' agree k l ret
    exact Immediate.eval (.named (agree.vars x (by simp [Expr.free]))) ret⟩
  | .func f => some ⟨by
    intro w e e' agree k l ret
    exact Immediate.eval (.inlineFunc agree) ret⟩
  | .str s => some ⟨by
    intro w e e' agree k l ret n
    cases n with
    | zero => rfl
    | succ n => exact ret.value n (.str s)⟩
  | .num x => some ⟨by
    intro w e e' agree k l ret n
    cases n with
    | zero => rfl
    | succ n => exact ret.value n (.num x)⟩
  | .get base key => do
    let ⟨left⟩ ← check base
    let ⟨right⟩ ← check key
    return ⟨left.get right⟩
  | .binary op a b => do
    let ⟨left⟩ ← check a
    let ⟨right⟩ ← check b
    return ⟨Scoped.binary op left right⟩
  | _ => none

def supported : Stmt → Bool
  | .decl _ _ a => (check a).isSome
  | _ => false

/-- For the statement obligation of an ordered pair of linked units. -/
theorem statement {stmt : Stmt} (agree : Agree stmt.free e e') (ok : supported stmt = true) (n : Nat) :
    (Machine.execStmt true (n+2) e stmt : M w Flow) = Machine.execStmt true (n+2) e' stmt := by
  unfold supported at ok
  split at ok
  · rename_i kind x a
    obtain ⟨⟨proof⟩, _⟩ := Option.isSome_iff_exists.mp ok
    apply initializeDecl (agree.vars x (by simp [Stmt.free])) kind n
    exact fun ret => proof (agree.mono fun y hy => by simp [Stmt.free, hy]) ret
  · contradiction

-- Exercise composition, including a dynamic key under a binary operand.
example (x table key offset : Name) :
    supported (.decl .const x (.binary .add (.get (.var table) (.var key)) (.var offset))) = true := rfl

-- A pause can retain both a destination and its surrounding environment.
example (x promise : Name) :
    supported (.decl .const x (.prim .awaitValue [.var promise])) = false := rfl

end EsmSplit.Approaches.Operations.MachineScope

end
