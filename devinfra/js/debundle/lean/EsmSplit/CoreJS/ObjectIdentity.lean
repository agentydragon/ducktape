module

public import EsmSplit.CoreJS.Eval

public section

namespace CoreJS

variable {W : World}

/-- Only the intrinsic function catalog or a non-proxy object with code
can authorize the identity path. A primitive, a dangling address or an
unclassified host handle cannot supply this evidence. -/
theorem objectIdentityEligible_iff (s : State W) (arg : Val) :
    objectIdentityEligible s arg = true ↔
      (∃ name, arg = .host name ∧ intrinsicType? name = some .function) ∨
      (∃ a o, arg = .obj a ∧ s.objAt a = some o ∧ o.proxy = none ∧ o.code.isSome = true) := by
  cases arg with
  | obj a =>
    cases found : s.objAt a <;> simp [objectIdentityEligible, found]
  | _ => simp [objectIdentityEligible]

theorem hostAnswers_object (s : State W) (this : Val) (args : List Val) :
    hostAnswers s IntrinsicName.object this args = objectIdentityEligible s (args.headD .undef) := by
  have untyped : IntrinsicName.object.startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  have skipped : regexpWordReplaceEligible s IntrinsicName.object this args = false := by
    unfold regexpWordReplaceEligible
    split <;> rfl
  unfold hostAnswers
  rw [untyped, skipped]
  cases objectIdentityEligible s (args.headD .undef) <;> rfl

/-- The actual ordinary dispatcher returns the first argument unchanged,
without even handing the world a handle. Otherwise it runs the original
conversation with the full receiver and argument list. -/
theorem callFn_object (s : State W) (n : Nat) (this : Val) (args : List Val) :
    callFn (n + 1) (.host IntrinsicName.object) this args s =
      if objectIdentityEligible s (args.headD .undef) then .ok (args.headD .undef) s
      else (do
        let receiver ← toW this
        let argv ← args.mapM toW
        converse n hostCode [] (.host IntrinsicName.object receiver argv false)) s := by
  have other : CollectionCall.local? IntrinsicName.object this args = none := by cases this <;> rfl
  change hostInvoke (fun run => run) (converse n) IntrinsicName.object this args s = _
  simp only [hostInvoke, other, M.bind_apply, getState, hostAnswers_object,
    show IntrinsicName.resumesGenerator IntrinsicName.object = false from rfl, Bool.and_false,
    show (IntrinsicName.object == Object.getOwnPropertyDescriptorsHandle) = false from rfl,
    show (IntrinsicName.object == Object.hasOwnHandle) = false from rfl, Bool.false_eq_true, ↓reduceIte]
  change (if objectIdentityEligible s (args.headD .undef) then objectIdentity (args.headD .undef)
    else _) s = _
  cases h : objectIdentityEligible s (args.headD .undef) <;>
    simp only [Bool.false_eq_true, ↓reduceIte, objectIdentity, h, M.bind_apply]

/-- This concerns the resolved intrinsic, independently of a later read of
the writable property. Conversion preserves the full post-argument state,
and equality against any catalogued identity uses the exact handle. -/
theorem object_defineProperty (s : State W) (n : Nat) (this : Val) (rest : List Val) :
    typeOf s (.host Object.definePropertyHandle) = .ok "function" ∧
    (∀ other, (intrinsicType? other).isSome = true →
      strictEq (.host Object.definePropertyHandle) (.host other) W.hostObject =
        .ok (Object.definePropertyHandle == other)) ∧
    callFn (n + 1) (.host IntrinsicName.object) this (.host Object.definePropertyHandle :: rest) s =
      .ok (.host Object.definePropertyHandle) s := by
  have known : intrinsicType? Object.definePropertyHandle = some .function := rfl
  refine ⟨rfl, ?_, ?_⟩
  · intro other classified
    simp [strictEq, known, classified]
    rfl
  · rw [callFn_object]
    simp [objectIdentityEligible, known]

/-- Even a world that reports "function" for an unclassified handle must
still answer the Object call. Keep the receiver and all evaluated arguments. -/
theorem callFn_object_unclassified (s : State W) (n : Nat) (this : Val) (rest : List Val)
    {name : String} (unknown : intrinsicType? name = none) :
    callFn (n + 1) (.host IntrinsicName.object) this (.host name :: rest) s =
      (do
        let receiver ← toW this
        let argv ← (Val.host name :: rest).mapM toW
        converse n hostCode [] (.host IntrinsicName.object receiver argv false)) s := by
  rw [callFn_object]
  simp [objectIdentityEligible, unknown]

end CoreJS

end
