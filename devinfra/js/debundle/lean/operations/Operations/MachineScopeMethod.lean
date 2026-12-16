module

public import Operations.MachineScopeCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {e e' : Env} {k l : List Frame} {o key : Expr} {es : List Expr}

/-- [GetValue](https://tc39.es/ecma262/#sec-getvalue) on the property
reference happens before argument evaluation. Carry the post-lookup state
into the arguments on success and directly into unwinding on a throw. -/
private theorem methodKey (args : Args es) (agree : Agree (freeExprs es) e e')
    (ret : Returns w k l) (receiver : Val) :
    Returns w (.methodKey e receiver es :: k) (.methodKey e' receiver es :: l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      let read := getProp (Machine.call (W := w) true n) receiver v
      let next (env : Env) : M w Next := do
        let callee ← read
        pure (.args env es, [.callArgs callee receiver])
      change (Next.over k <$> guarded (next e) >>= Machine.run true n) =
        (Next.over l <$> guarded (next e') >>= Machine.run true n)
      funext s
      simp only [next, map_eq_pure_bind, guarded, attempt, M.bind_apply]
      cases read s with
      | ok callee t => exact congrFun (args.eval agree (ReturnsArgs.call ret callee receiver) n) t
      | throw err t => exact congrFun (ret.raised n err) t
      | _ => rfl
  · intro n err
    cases n with
    | zero => rfl
    | succ n => exact ret.raised n err

/-- [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) for ordinary
property references without spread. The evaluated base is thisValue, even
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
        exact property (agree.mono fun x hx => List.mem_append_right _ (List.mem_append_left _ hx))
          (methodKey args (agree.mono fun x hx => List.mem_append_right _ (List.mem_append_right _ hx))
            ret receiver) m
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

end EsmSplit.Approaches.Operations.MachineScope

end
