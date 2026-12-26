module

public import Checker.Statement.Arguments

@[expose] public section

namespace Debundle.Checker.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {k l : List Frame} {f : Expr} {es : List Expr}

private theorem run_newArgs (ctor : Val) (k : List Frame) (n : Nat) (vs : List Val) :
    (run (n+1) (.ret (.vals vs), .newArgs ctor :: k) : M w Ret) =
      (Next.over k <$> guarded (do give (.val (← construct n ctor ctor vs))) >>= run n) := by
  match vs with
  | [] | [_] | _ :: _ :: _ => rfl

/-- [Call](https://tc39.es/ecma262/#sec-call) uses the callee and receiver
saved before argument evaluation, with the state left by the arguments.
The call can execute arbitrary code or throw. -/
theorem ReturnsArgs.call (ret : Returns w k l) (callee receiver : Val) :
    ReturnsArgs w (.callArgs callee receiver :: k) (.callArgs callee receiver :: l) :=
  ReturnsArgs.effect ret (.callArgs callee receiver) (fun n => Machine.call n callee receiver)
    (by
      intro stack n vs
      match vs with
      | [] | [_] | _ :: _ :: _ => rfl)
    (fun _ _ _ => rfl)

/-- [Construct](https://tc39.es/ecma262/#sec-construct) for an ordinary
`new` expression uses the saved constructor as newTarget too. This is
the production operation even when the value is not constructible. -/
theorem ReturnsArgs.construct (ret : Returns w k l) (ctor : Val) :
    ReturnsArgs w (.newArgs ctor :: k) (.newArgs ctor :: l) :=
  ReturnsArgs.effect ret (.newArgs ctor) (fun n => Machine.construct n ctor ctor)
    (run_newArgs ctor)
    (fun _ _ _ => rfl)

/-- Save the callee before ArgumentListEvaluation. A callee throw skips
the arguments, and an argument throw skips the final operation. -/
private theorem invoke {e e' : Env} (callee : SameExpr w e e' f) (args : SameArgs w e e' es)
    (ret : Returns w k l)
    (first : Env → Frame) (last : Val → Frame)
    (finish : ∀ v, ReturnsArgs w (last v :: k) (last v :: l))
    (value : ∀ env stack n v,
      (Machine.run (n+1) (.ret (.val v), first env :: stack) : M w Ret) =
        Machine.run n (.args env es, last v :: stack))
    (raised : ∀ env stack n err,
      (Machine.run (n+1) (.raise err, first env :: stack) : M w Ret) =
        Machine.run n (.raise err, stack)) (n : Nat) :
    (Machine.run n (.expr e f, first e :: k) : M w Ret) =
      Machine.run n (.expr e' f, first e' :: l) := by
  apply callee _ n
  constructor
  · intro m v
    cases m with
    | zero => rfl
    | succ m =>
      rw [value, value]
      exact args (finish v) m
  · intro m err
    cases m with
    | zero => rfl
    | succ m => rw [raised, raised, ret.raised]

/-- [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) for direct
calls with undefined thisValue. -/
theorem SameExpr.call {e e' : Env} (callee : SameExpr w e e' f) (args : SameArgs w e e' es) :
    SameExpr w e e' (.call f es) := by
  intro k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    exact invoke callee args ret (fun env => .callCallee env es) (fun v => .callArgs v .undef)
      (fun v => ReturnsArgs.call ret v .undef) (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n

theorem Scoped.call (callee : Scoped f) (args : Args es) : Scoped (.call f es) := by
  intro w e e' agree k l ret n
  simp only [Expr.free] at agree
  exact SameExpr.call (callee (agree.mono fun x hx => List.mem_append_left _ hx))
    (args.eval (agree.mono fun x hx => List.mem_append_right _ hx)) ret n

/-- [EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew).
The constructor check happens after the argument list has run. -/
theorem Scoped.new (callee : Scoped f) (args : Args es) : Scoped (.new f es) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    exact invoke (callee (agree.mono fun x hx => List.mem_append_left _ hx))
      (args.eval (agree.mono fun x hx => List.mem_append_right _ hx)) ret
      (fun env => .newCallee env es) Frame.newArgs
      (ReturnsArgs.construct ret) (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n

end Debundle.Checker.MachineScope

end
