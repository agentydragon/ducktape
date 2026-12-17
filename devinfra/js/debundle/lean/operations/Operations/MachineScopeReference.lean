module

public import Operations.MachineScope

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns)

variable {w : World} {e e' : Env} {k l : List Frame} {base key : Expr} {t : Target}

/-- [Reference Record](https://tc39.es/ecma262/#sec-reference-record-specification-type).
An assignment or update consumes the same reference, with the same
binding address for a name. An abrupt target bypasses that consumer. -/
def ScopedTarget (t : Target) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree t.free e e' → ∀ {k l : List Frame}, Returns w k l →
    (∀ r : Ref, Agree r.names e e' → ∀ n,
      (Machine.run n (.ret (.ref r), k) : M w Ret) = Machine.run n (.ret (.ref r), l)) →
    ∀ n, (Machine.run n (.target e t, k) : M w Ret) = Machine.run n (.target e' t, l)

theorem ScopedTarget.name (x : Name) : ScopedTarget (.var x) := by
  intro w e e' agree k l _ ref n
  cases n with
  | zero => rfl
  | succ n => exact ref (.name x) agree n

theorem ScopedTarget.frozen (x : Name) : ScopedTarget (.frozen x) := by
  intro w e e' agree k l _ ref n
  cases n with
  | zero => rfl
  | succ n => exact ref (.frozen x) agree n

/-- [EvaluatePropertyAccessWithExpressionKey](https://tc39.es/ecma262/#sec-evaluate-property-access-with-expression-key).
Evaluate the base and key once. CoreJS saves their values and models
[ToPropertyKey](https://tc39.es/ecma262/#sec-topropertykey) in the
property operations; object coercion requiring user code stays unknown. -/
theorem ScopedTarget.member (receiver : Scoped base) (property : Scoped key) :
    ScopedTarget (.member base key) := by
  intro w e e' agree k l ret ref n
  cases n with
  | zero => rfl
  | succ n =>
    refine operands receiver property agree ret (fun env => .targetBase env key)
      Frame.targetKey ?_ (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n
    intro obj
    constructor
    · intro m name
      cases m with
      | zero => rfl
      | succ m => exact ref (.prop obj name) (agree.mono fun _ hx => by cases hx) m
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

/-- [MakeSuperPropertyReference](https://tc39.es/ecma262/#sec-makesuperpropertyreference).
After the key runs, read the home object's current prototype and save it
with the receiver. CoreJS leaves key coercion to the property operations. -/
theorem ScopedTarget.superMember (property : Scoped key) : ScopedTarget (.superMember key) := by
  intro w e e' agree k l ret ref n
  cases n with
  | zero => rfl
  | succ n =>
    refine property agree (k := .targetSuperKey e :: k) (l := .targetSuperKey e' :: l) ?_ n
    constructor
    · intro m v
      cases m with
      | zero => rfl
      | succ m =>
        simp only [Machine.run, Config.stop?, Config.finished?, Config.pause?, Machine.step,
          resume, Ret.val?, pure_bind, agree.home, agree.this]
        cases e'.home with
        | none => rfl
        | some home =>
          refine advanceBind (ret.raised m) rfl fun obj => ?_
          exact ref (.superProp home obj.proto e'.this v) (agree.mono fun _ hx => by cases hx) m
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

/-- The [delete operator](https://tc39.es/ecma262/#sec-delete-operator)
on a property reference uses [[Delete]] without reading its value. -/
theorem Scoped.delete (receiver : Scoped base) (property : Scoped key) :
    Scoped (.delete base key) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine operands receiver property agree ret (fun env => .deleteBase env key)
      Frame.deleteKey ?_ (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n
    intro obj
    exact ret.effect _ (fun _ v => deleteProp obj v)
      (fun _ _ _ => rfl) (fun _ _ _ => rfl)

/-- Relate the effects of a frame before handing control to the rest
of the stack. A throw at any intermediate operation skips its suffix. -/
def Resumes (k l : List Frame) (n : Nat) (left right : M w Next) : Prop :=
  (Next.over k <$> guarded left >>= Machine.run n) =
    (Next.over l <$> guarded right >>= Machine.run n)

theorem Resumes.bind {n : Nat} {α : Type} (ret : Returns w k l)
    (m : M w α) {f g : α → M w Next} (next : ∀ x, Resumes k l n (f x) (g x)) :
    Resumes k l n (m >>= f) (m >>= g) := by
  unfold Resumes at *
  funext s
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s with
  | ok v t => exact congrFun (next v) t
  | throw err t => exact congrFun (ret.raised n err) t
  | _ => rfl

/-- The frame waiting for a Reference Record rejects bare values and
unwinds on a throw. Only a returned reference runs its effects. -/
theorem ScopedTarget.consume (target : ScopedTarget t) (agree : Agree t.free e e')
    (ret : Returns w k l) (frame : Env → Frame)
    (reject : ∀ env stack m v,
      (Machine.run (m+1) (.ret (.val v), frame env :: stack) : M w Ret) = mismatch)
    (unwind : ∀ env stack m err,
      (Machine.run (m+1) (.raise err, frame env :: stack) : M w Ret) =
        Machine.run m (.raise err, stack))
    (next : ∀ r : Ref, Agree r.names e e' → ∀ m,
      Resumes (w := w) k l m (resume (hooks w m) (.ref r) (frame e))
        (resume (hooks w m) (.ref r) (frame e'))) (n : Nat) :
    (Machine.run n (.target e t, frame e :: k) : M w Ret) =
      Machine.run n (.target e' t, frame e' :: l) := by
  refine target agree ⟨?_, ?_⟩ ?_ n
  · intro m v
    cases m with
    | zero => rfl
    | succ m => rw [reject, reject]
  · intro m err
    cases m with
    | zero => rfl
    | succ m => rw [unwind, unwind, ret.raised]
  · intro r same m
    cases m with
    | zero => rfl
    | succ m => exact next r same m

/-- [Update Expressions](https://tc39.es/ecma262/#sec-update-expressions).
Follow the actual GetValue, ToNumeric (BigInt or modeled ToNumber), and
PutValue operations. The frame selects the pre- or post-update value. -/
theorem Scoped.update (target : ScopedTarget t) (inc pre : Bool) :
    Scoped (.update t inc pre) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine target.consume agree ret
      (fun env => .updateTarget env inc pre) (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) ?_ n
    intro r same m
    simp only [resume, Ret.ref?, pure_bind, getRef_agree _ same]
    apply Resumes.bind ret
    intro v
    split
    · rw [putRef_agree _ same]
      apply Resumes.bind ret
      intro _
      exact ret.value m _
    · apply Resumes.bind ret
      intro old
      rw [putRef_agree _ same]
      apply Resumes.bind ret
      intro _
      exact ret.value m _

end EsmSplit.Approaches.Operations.MachineScope

end
