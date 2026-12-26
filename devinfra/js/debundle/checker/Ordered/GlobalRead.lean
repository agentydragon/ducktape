module

public import Checker.Statement.Advance
public import CoreJS.Equivalence.ScopeKernel

@[expose] public section

namespace Debundle.Checker.OrderedGlobalRead

open CoreJS CoreJS.Machine

variable {w : World}

/-- Resume a real read on two stacks. Even an abrupt answer carries the
post-read state into unwinding. A decline, violation or exhaustion stops both. -/
theorem resumeRead (m : M w Val) (k l : List Frame) (n : Nat)
    (value : ∀ v, (Machine.run n (.ret (.val v), k) : M w Ret) =
      Machine.run n (.ret (.val v), l))
    (raised : ∀ v, (Machine.run n (.raise v, k) : M w Ret) =
      Machine.run n (.raise v, l)) :
    ((Next.over k <$> guarded (do give (.val (← m)))) >>= Machine.run n : M w Ret) =
      ((Next.over l <$> guarded (do give (.val (← m)))) >>= Machine.run n) := by
  exact MachineScope.advanceBind raised rfl value

/-- Two stacks may save different environments. They must agree on both
ways an expression can return, with any amount of fuel left. -/
structure Returns (w : World) (k l : List Frame) : Prop where
  value : ∀ n v, (Machine.run n (.ret (.val v), k) : M w Ret) =
    Machine.run n (.ret (.val v), l)
  raised : ∀ n v, (Machine.run n (.raise v, k) : M w Ret) =
    Machine.run n (.raise v, l)

/-- A value-consuming frame whose effect is independent of the saved
environment. The effect may run user code; unwinding bypasses it. -/
theorem Returns.effect {k l : List Frame} (ret : Returns w k l) (frame : Frame) (action : Nat → Val → M w Val)
    (value : ∀ stack n v,
      (Machine.run (n+1) (.ret (.val v), frame :: stack) : M w Ret) =
        (Next.over stack <$> guarded (do give (.val (← action n v))) >>= Machine.run n))
    (raised : ∀ stack n v,
      (Machine.run (n+1) (.raise v, frame :: stack) : M w Ret) =
        Machine.run n (.raise v, stack)) :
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

/-- [GetValue](https://tc39.es/ecma262/#sec-getvalue) uses the evaluated
base as the receiver, even for an inherited accessor. -/
theorem Returns.getKey {k l : List Frame} (ret : Returns w k l) (receiver : Val) :
    Returns w (.getKey receiver :: k) (.getKey receiver :: l) :=
  ret.effect _ (fun m v => getProp (Machine.call m) receiver v)
    (fun _ _ _ => rfl) (fun _ _ _ => rfl)

/-- Both forms produce a value in one entry step. GetBindingValue reads a
binding now. OrdinaryFunctionCreate (#sec-ordinaryfunctioncreate) saves
[[Environment]]; CoreJS keeps the free binding addresses, receiver and
home object. Equal current values would not suffice after a later write. -/
inductive Immediate (e e' : Env) : Expr → Prop where
  | named {x} : e.vars.lookup x = e'.vars.lookup x → Immediate e e' (.var x)
  | inlineFunc {f : Func} : Agree f.free e e' → Immediate e e' (.func f)

theorem Immediate.eval {e e' : Env} {a : Expr} {k l : List Frame}
    (same : Immediate e e' a) (ret : Returns w k l) (n : Nat) :
    (Machine.run n (.expr e a, k) : M w Ret) =
      Machine.run n (.expr e' a, l) := by
  cases n with
  | zero => rfl
  | succ n =>
    let run (m : M w Val) (stack : List Frame) : M w Ret :=
      Next.over stack <$> guarded (do give (.val (← m))) >>= Machine.run n
    have resume (m : M w Val) : run m k = run m l :=
      resumeRead m k l n (ret.value n) (ret.raised n)
    cases same with
    | @named x h =>
      change run (readVar e x) k = run (readVar e' x) l
      rw [readVar_agree h, resume]
    | @inlineFunc f h =>
      change run (makeFunc e f) k = run (makeFunc e' f) l
      rw [makeFunc_agree h, resume]

end Debundle.Checker.OrderedGlobalRead

end
