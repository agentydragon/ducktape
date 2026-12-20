module

public import Operations.Machine.Scope.Call

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {e e' : Env} {k l : List Frame} {o key : Expr} {es : List Expr}

private def lookupMethod (read : M w Val) (receiver : Val) (env : Env) (es : List Expr) : M w Next := do
  let callee ← read
  pure (.args env es, [.callArgs callee receiver])

/-- [GetValue](https://tc39.es/ecma262/#sec-getvalue) on the property
reference happens before argument evaluation. Carry the post-lookup state
into the arguments on success and directly into unwinding on a throw. -/
private theorem afterKey (args : Args es) (agree : Agree (freeExprs es) e e')
    (ret : Returns w k l) (read : M w Val) (receiver : Val) (n : Nat) :
    (Next.over k <$> guarded (lookupMethod read receiver e es) >>= Machine.run n) =
      (Next.over l <$> guarded (lookupMethod read receiver e' es) >>= Machine.run n) := by
  unfold lookupMethod
  exact advanceBind (ret.raised n) rfl fun callee => args.eval agree (ReturnsArgs.call ret callee receiver) n

/-- [MakeSuperPropertyReference](https://tc39.es/ecma262/#sec-makesuperpropertyreference)
and [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall). Look up the
method on the home object's current prototype after computing the key.
Both an inherited getter and the eventual call receive the lexical this. -/
theorem Scoped.callSuper (property : Scoped key) (args : Args es) : Scoped (.callSuper key es) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    simp only [Expr.free] at agree
    refine property.computedKey (agree.mono fun x hx => List.mem_append_left _ hx) ret
      (fun env => .superCallKey env es) (fun _ _ _ _ => rfl) ?_ n
    intro m v
    simp only [resume, Ret.val?, pure_bind, agree.home, agree.this]
    exact afterKey args (agree.mono fun x hx => List.mem_append_right _ hx) ret
      (getSuperProp (Machine.call m) e'.home e'.this v) e'.this m

/-- [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) for ordinary
property references. The evaluated base is thisValue, even
when the method comes from a prototype. -/
theorem Scoped.callMethod (base : Scoped o) (property : Scoped key) (args : Args es) :
    Scoped (.callMethod o key es) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    simp only [Expr.free] at agree
    apply base (agree.mono fun x hx => List.mem_append_left _ hx)
      (k := .methodBase e key es :: k) (l := .methodBase e' key es :: l) _ n
    constructor
    · intro m receiver
      cases m with
      | zero => rfl
      | succ m =>
        refine property.computedKey (agree.mono fun x hx => List.mem_append_right _ (List.mem_append_left _ hx))
          ret (fun env => .methodKey env receiver es) (fun _ _ _ _ => rfl) ?_ m
        intro i v
        exact afterKey args (agree.mono fun x hx => List.mem_append_right _ (List.mem_append_right _ hx))
          ret (getProp (Machine.call i) receiver v) receiver i
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

end EsmSplit.Approaches.Operations.MachineScope

end
