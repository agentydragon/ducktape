module

public import Operations.MachineScope

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {e e' : Env} {k l : List Frame} {base key rhs : Expr}

/-- [PutValue](https://tc39.es/ecma262/#sec-putvalue) on an ordinary
property reference uses the saved receiver and key, not the saved scope.
Return the assigned value on success, even if a setter returns another
value. On a throw, unwind with the post-write state. -/
private theorem put (ret : Returns w k l) (receiver name : Val) :
    Returns w (.assignPut e (.prop receiver name) :: k)
      (.assignPut e' (.prop receiver name) :: l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      let m : M w Unit := setProp (Machine.call true n) receiver name v
      let run (stack : List Frame) : M w Ret :=
        Next.over stack <$> guarded (do m; give (.val v)) >>= Machine.run true n
      change run k = run l
      funext s
      simp only [run, map_eq_pure_bind, guarded, attempt, M.bind_apply]
      cases m s with
      | ok _ next => exact congrFun (ret.value n v) next
      | throw t next => exact congrFun (ret.raised n t) next
      | _ => rfl
  · intro n v
    cases n with
    | zero => rfl
    | succ n => exact ret.raised n v

/-- [EvaluatePropertyAccessWithExpressionKey](https://tc39.es/ecma262/#sec-evaluate-property-access-with-expression-key)
and simple [assignment](https://tc39.es/ecma262/#sec-assignment-operators-runtime-semantics-evaluation).
[GetValue](https://tc39.es/ecma262/#sec-getvalue) supplies the base and
key, never the old property value. The machine saves both in a Reference
Record before evaluating the RHS; its modeled key conversion is in setProp.
This covers member targets, excluding super and compound assignment. -/
theorem Scoped.assignMember (receiver : Scoped base) (property : Scoped key) (value : Scoped rhs) :
    Scoped (.assign (.member base key) rhs) := by
  intro w e e' agree k l ret n
  match n with
  | 0 | 1 => rfl
  | n+2 =>
    have target : Agree (base.free ++ key.free) e e' :=
      agree.mono fun x hx => List.mem_append_left _ hx
    have right : Agree rhs.free e e' := agree.mono fun x hx => List.mem_append_right _ hx
    have pending : Returns w (.assignTarget e rhs :: k) (.assignTarget e' rhs :: l) := by
      constructor
      · intro m v
        cases m <;> rfl
      · intro m t
        cases m with
        | zero => rfl
        | succ m => exact ret.raised m t
    refine operands receiver property target pending (fun env => .targetBase env key)
      Frame.targetKey ?_ (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n
    intro obj
    constructor
    · intro m name
      match m with
      | 0 | 1 => rfl
      | m+2 => exact value right (put ret obj name) m
    · intro m t
      cases m with
      | zero => rfl
      | succ m => exact pending.raised m t

end EsmSplit.Approaches.Operations.MachineScope

end
