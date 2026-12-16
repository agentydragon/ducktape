module

public import Operations.MachineArguments

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {k l : List Frame} {f : Expr} {es : List Expr}

/-- [Call](https://tc39.es/ecma262/#sec-call) uses the callee and receiver
saved before argument evaluation, with the state left by the arguments.
The call can execute arbitrary code or throw. -/
theorem ReturnsArgs.call (ret : Returns w k l) (callee receiver : Val) :
    ReturnsArgs w (.callArgs callee receiver :: k) (.callArgs callee receiver :: l) :=
  ReturnsArgs.effect ret (.callArgs callee receiver) (fun n => Machine.call true n callee receiver)
    (by
      intro stack n vs
      match vs with
      | [] | [_] | _ :: _ :: _ => rfl)
    (fun _ _ _ => rfl)

/-- [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) for direct
calls with undefined thisValue and no spread. A callee throw skips the
argument list; an argument throw skips invocation. -/
theorem Scoped.call (callee : Scoped f) (args : Args es) : Scoped (.call f es) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    simp only [Expr.free] at agree
    apply callee (agree.mono fun x hx => List.mem_append_left _ hx)
      (k := .callCallee e es :: k) (l := .callCallee e' es :: l) _ n
    constructor
    · intro m v
      cases m with
      | zero => rfl
      | succ m =>
        exact args.eval (agree.mono fun x hx => List.mem_append_right _ hx)
          (ReturnsArgs.call ret v .undef) m
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

end EsmSplit.Approaches.Operations.MachineScope

end
