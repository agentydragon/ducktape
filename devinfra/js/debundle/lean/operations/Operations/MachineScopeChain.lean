module

public import Operations.MachineArguments

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {e e' : Env} {k l : List Frame} {steps : List (ChainStep Expr)}

/-- [ChainEvaluation](https://tc39.es/ecma262/#sec-optional-chains-runtime-semantics-chainevaluation)
over the CoreJS chain spine. The receiver belongs to the last Reference
Record. A guard skips keys and arguments up to the next boundary. -/
def Chain (steps : List (ChainStep Expr)) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree (freeChain steps) e e' →
    ∀ {k l : List Frame}, Returns w k l → ∀ value receiver skip n,
    (Machine.run true n (.chain e steps value receiver skip, k) : M w Ret) =
      Machine.run true n (.chain e' steps value receiver skip, l)

theorem Chain.nil : Chain [] := by
  intro w e e' _ k l ret value receiver skip n
  cases n with
  | zero => rfl
  | succ n => exact ret.value n value

/-- Parentheses end short-circuiting without losing the receiver. -/
theorem Chain.boundary (tail : Chain steps) : Chain (.boundary :: steps) := by
  intro w e e' agree k l ret value receiver skip n
  cases n with
  | zero => rfl
  | succ n => exact tail agree ret value receiver false n

theorem Chain.guard (tail : Chain steps) : Chain (.guard :: steps) := by
  intro w e e' agree k l ret value receiver skip n
  cases n with
  | zero => rfl
  | succ n =>
    cases skip with
    | true => exact tail agree ret value receiver true n
    | false =>
      let test : M w Bool := lift (shortCircuits .nullish value w.hostObject)
      let branch (env : Env) : M w Next := do
        if ← test then pure (.chain env steps value receiver false, [])
        else pure (.chain env steps .undef .undef true, [])
      change (Next.over k <$> guarded (branch e) >>= Machine.run true n) =
        (Next.over l <$> guarded (branch e') >>= Machine.run true n)
      funext s
      simp only [branch, map_eq_pure_bind, guarded, attempt, M.bind_apply]
      cases test s with
      | ok b t =>
        cases b with
        | true => exact congrFun (tail agree ret value receiver false n) t
        | false => exact congrFun (tail agree ret .undef .undef true n) t
      | throw err t => exact congrFun (ret.raised n err) t
      | _ => rfl

/-- A property read keeps the base as receiver; a call clears it.
Either operation can run arbitrary code and throw with a changed state. -/
private theorem Chain.resume (tail : Chain steps) (agree : Agree (freeChain steps) e e')
    (ret : Returns w k l) (m : M w Val) (receiver : Val) (n : Nat) :
    (Next.over k <$> guarded (do pure (.chain e steps (← m) receiver false, [])) >>= Machine.run true n) =
      (Next.over l <$> guarded (do pure (.chain e' steps (← m) receiver false, [])) >>= Machine.run true n) := by
  funext s
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s with
  | ok v t => exact congrFun (tail agree ret v receiver false n) t
  | throw err t => exact congrFun (ret.raised n err) t
  | _ => rfl

theorem Chain.get {key : Expr} (property : Scoped key) (tail : Chain steps) :
    Chain (.get key :: steps) := by
  intro w e e' agree k l ret value receiver skip n
  simp only [freeChain] at agree
  have rest : Agree (freeChain steps) e e' := agree.mono fun x hx => List.mem_append_right _ hx
  cases n with
  | zero => rfl
  | succ n =>
    cases skip with
    | true => exact tail rest ret value receiver true n
    | false =>
      apply property (agree.mono fun x hx => List.mem_append_left _ hx)
        (k := .chainGet e steps value :: k) (l := .chainGet e' steps value :: l) _ n
      constructor
      · intro m name
        cases m with
        | zero => rfl
        | succ m => exact tail.resume rest ret (getProp (Machine.call true m) value name) value m
      · intro m err
        cases m with
        | zero => rfl
        | succ m => exact ret.raised m err

theorem Chain.call {es : List Expr} (args : Args es) (tail : Chain steps) :
    Chain (.call es :: steps) := by
  intro w e e' agree k l ret value receiver skip n
  simp only [freeChain] at agree
  have rest : Agree (freeChain steps) e e' := agree.mono fun x hx => List.mem_append_right _ hx
  cases n with
  | zero => rfl
  | succ n =>
    cases skip with
    | true => exact tail rest ret value receiver true n
    | false =>
      apply args.eval (agree.mono fun x hx => List.mem_append_left _ hx)
        (k := .chainCall e steps value receiver :: k) (l := .chainCall e' steps value receiver :: l) _ n
      constructor
      · intro m vs
        cases m with
        | zero => rfl
        | succ m =>
          have same := tail.resume rest ret (Machine.call true m value receiver vs) .undef m
          match vs with
          | [] | [_] | _ :: _ :: _ => exact same
      · intro m err
        cases m with
        | zero => rfl
        | succ m => exact ret.raised m err

/-- [Optional Chains](https://tc39.es/ecma262/#sec-optional-chains)
with scoped computed keys and non-spread arguments. Evaluate the base
once, seeding a super reference with the enclosing thisValue. -/
theorem Scoped.chain {a : Expr} (base : Scoped a) (spine : Chain steps) (superReceiver : Bool) :
    Scoped (.chain a steps superReceiver) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    simp only [Expr.free] at agree
    apply base (agree.mono fun x hx => List.mem_append_left _ hx)
      (k := .chainBase e steps superReceiver :: k) (l := .chainBase e' steps superReceiver :: l) _ n
    constructor
    · intro m value
      cases m with
      | zero => rfl
      | succ m =>
        change (Machine.run true m (.chain e steps value (if superReceiver then e.this else .undef) false, k) : M w Ret) =
          Machine.run true m (.chain e' steps value (if superReceiver then e'.this else .undef) false, l)
        rw [agree.this]
        exact spine (agree.mono fun x hx => List.mem_append_right _ hx) ret value _ false m
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

end EsmSplit.Approaches.Operations.MachineScope

end
