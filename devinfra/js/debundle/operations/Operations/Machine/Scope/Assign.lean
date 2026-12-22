module

public import Operations.Machine.Scope.Reference

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {e e' : Env} {k l : List Frame} {rhs : Expr}

/-- [PutValue](https://tc39.es/ecma262/#sec-putvalue) uses the saved
Reference Record. Return the assigned value even if a setter returns
another value. A throw unwinds with the post-write state. -/
private theorem put {ref : Ref} (same : Agree ref.names e e') (ret : Returns w k l)
    (frame : Env → Frame) (compute : Nat → Val → M w Val)
    (value : ∀ env stack n v,
      (Machine.run (n+1) (.ret (.val v), frame env :: stack) : M w Ret) =
        (Next.over stack <$> guarded (do
          let result ← compute n v
          putRef (Machine.call n) env ref result
          give (.val result)) >>= Machine.run n))
    (raised : ∀ env stack n err,
      (Machine.run (n+1) (.raise err, frame env :: stack) : M w Ret) =
        Machine.run n (.raise err, stack)) :
    Returns w (frame e :: k) (frame e' :: l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      rw [value, value]
      apply Resumes.bind ret
      intro result
      rw [putRef_agree _ same]
      apply Resumes.bind ret
      intro _
      exact ret.value n result
  · intro n err
    cases n with
    | zero => rfl
    | succ n => rw [raised, raised, ret.raised]

private theorem assignPut {ref : Ref} (same : Agree ref.names e e') (ret : Returns w k l) :
    Returns w (.assignPut e ref :: k) (.assignPut e' ref :: l) :=
  put same ret (fun env => .assignPut env ref) (fun _ v => pure v)
    (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl)

private theorem putOp {ref : Ref} (same : Agree ref.names e e') (ret : Returns w k l)
    (op : BinOp) (old : Val) :
    Returns w (.assignOpRhs e ref op old :: k) (.assignOpRhs e' ref op old :: l) := by
  exact put same ret (fun env => .assignOpRhs env ref op old)
    (fun n v => applyBinary (Machine.call n) op old v)
    (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl)

/-- Simple [assignment](https://tc39.es/ecma262/#sec-assignment-operators-runtime-semantics-evaluation)
evaluates the RHS before testing writability, without reading the old value. -/
theorem Scoped.assign {t : Target} (target : ScopedTarget t) (value : Scoped rhs) :
    Scoped (.assign t rhs) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine target.consume (agree.mono fun _ hx => List.mem_append_left _ hx) ret
      (fun env => .assignTarget env rhs) (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) ?_ n
    intro r same m
    exact value (agree.mono fun _ hx => List.mem_append_right _ hx) (assignPut same ret) m

/-- Compound [assignment](https://tc39.es/ecma262/#sec-assignment-operators-runtime-semantics-evaluation).
[GetValue](https://tc39.es/ecma262/#sec-getvalue) saves the old value
before the RHS can overwrite it. An abrupt read skips the RHS; an abrupt
RHS or binary operation skips PutValue. -/
theorem Scoped.assignOp {t : Target} (target : ScopedTarget t) (op : BinOp) (value : Scoped rhs) :
    Scoped (.assignOp t op rhs) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine target.consume (agree.mono fun _ hx => List.mem_append_left _ hx) ret
      (fun env => .assignOpTarget env op rhs) (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) ?_ n
    intro r same m
    simp only [resume, Ret.ref?, pure_bind, getRef_agree _ same]
    apply Resumes.bind ret
    intro old
    exact value (agree.mono fun _ hx => List.mem_append_right _ hx) (putOp same ret op old) m

/-- [Logical assignment](https://tc39.es/ecma262/#sec-assignment-operators-runtime-semantics-evaluation)
reads the reference once. Short-circuiting returns the old value without
evaluating the RHS or writing; otherwise PutValue uses the saved reference. -/
theorem Scoped.assignLogical {t : Target} (target : ScopedTarget t) (op : LogOp) (value : Scoped rhs) :
    Scoped (.assignLogical t op rhs) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine target.consume (agree.mono fun _ hx => List.mem_append_left _ hx) ret
      (fun env => .assignLogicalTarget env op rhs) (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) ?_ n
    intro r same m
    simp only [resume, Ret.ref?, pure_bind, getRef_agree _ same]
    apply Resumes.bind ret
    intro old
    apply Resumes.bind ret
    intro skip
    split
    · exact ret.value m old
    · exact value (agree.mono fun _ hx => List.mem_append_right _ hx) (assignPut same ret) m

end EsmSplit.Approaches.Operations.MachineScope

end
