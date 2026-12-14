module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.WeakMapTag

public section

namespace CoreJS

variable {W : World}

/-- Eligibility supplies both the original callable's builtin tag and a
side-effect-free read with the actual receiver. In particular an inherited
getter returning undefined cannot be justified by its result alone. -/
theorem weakMapToStringEligible_read {s : State W} {this : Val} {args : List Val}
    (eligible : weakMapToStringEligible s this args = true) (call : Call W) :
    this = .host CollectionKind.weakMap.identity ∧ args = [] ∧
    (∃ host, W.hostObject CollectionKind.weakMap.identity = some host ∧
      host.identity = CollectionKind.weakMap.identity ∧ host.htmlDda = false ∧
      host.ownFunctionTag = some false ∧ host.builtinFunctionTag = true) ∧
    weakMapTag? s CollectionKind.weakMap.identity = some false ∧
    getFrom call functionProto this (.symbol (.wellKnown .toStringTag)) s = .ok .undef s := by
  unfold weakMapToStringEligible at eligible
  split at eligible
  · rename_i name
    obtain ⟨measured, absent⟩ := Bool.and_eq_true_iff.mp eligible
    have missing := beq_iff_eq.mp absent
    obtain ⟨rfl, host, own, _, _, found, original, ordinary, _, observed, _, _, _, _, _, _, absent⟩ :=
      weakMapTag?_evidence missing
    have inherited := observed.trans (congrArg some (absent.mp rfl).1)
    exact ⟨rfl, rfl, ⟨host, found, original, ordinary, inherited, by simpa [found] using measured⟩,
      missing, weakMapTag?_absent_getFrom call missing⟩
  · contradiction

theorem hostAnswers_objectToString (s : State W) (this : Val) (args : List Val) :
    hostAnswers s Object.prototypeToStringHandle this args = weakMapToStringEligible s this args := by
  have untyped : Object.prototypeToStringHandle.startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  have skipped : regexpWordReplaceEligible s Object.prototypeToStringHandle this args = false := by
    unfold regexpWordReplaceEligible
    split <;> rfl
  unfold hostAnswers
  rw [untyped, skipped]
  cases weakMapToStringEligible s this args <;> rfl

/-- The evaluator reads the live tag on a branded arguments object.
Otherwise it retains the guarded callable case and the complete fallback
conversation, including the original receiver and evaluated arguments. -/
theorem callFn_objectToString (s : State W) (n : Nat) (this : Val) (args : List Val) :
    callFn (n + 1) (.host Object.prototypeToStringHandle) this args s =
      match strictArgumentsReceiver s this with
      | some a => (getFrom (callFn n) a this (.symbol (.wellKnown .toStringTag)) >>= argumentsTagResult) s
      | none =>
        if weakMapToStringEligible s this args then .ok (.str "[object Function]") s
        else (do
          let receiver ← toW this
          let argv ← args.mapM toW
          converse n hostCode [] (.host Object.prototypeToStringHandle receiver argv false)) s := by
  change (match strictArgumentsReceiver s this with
    | some a => getFrom (callFn n) a this (.symbol (.wellKnown .toStringTag)) >>= argumentsTagResult
    | none => hostInvoke (fun run => run) (converse n) Object.prototypeToStringHandle this args) s = _
  cases strictArgumentsReceiver s this
  case some => rfl
  have other : CollectionCall.local? Object.prototypeToStringHandle this args = none := by cases this <;> rfl
  simp only [hostInvoke, other, M.bind_apply, getState, hostAnswers_objectToString,
    show IntrinsicName.resumesGenerator Object.prototypeToStringHandle = false from rfl, Bool.and_false,
    show (Object.prototypeToStringHandle == Object.getOwnPropertyDescriptorsHandle) = false from rfl,
    show (Object.prototypeToStringHandle == Object.hasOwnHandle) = false from rfl,
    Bool.false_eq_true, ↓reduceIte]
  change (if weakMapToStringEligible s this args then weakMapToString this args else _) s = _
  cases h : weakMapToStringEligible s this args <;>
    simp only [Bool.false_eq_true, ↓reduceIte, weakMapToString, h, M.bind_apply]

end CoreJS

end
