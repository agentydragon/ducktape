module

public import EsmSplit.CoreJS.Eval

@[expose] public section

namespace CoreJS.ExternalCall

variable {w : World} {s : State w} {name : String} {this : Val} {args : List Val}

/-- Skip the host patterns matched directly by `callFn` and `Machine.call`. -/
def ordinary (name : String) : Bool :=
  name != IntrinsicName.reflectSet && name != IntrinsicName.reflectGet &&
  name != IntrinsicName.reflectDefineProperty &&
  name != Object.definePropertyHandle && name != IntrinsicName.objectGetOwnPropertyDescriptor &&
  name != Object.definePropertiesHandle

/-- A sufficient check for the conversation route of a direct host call.
Exclude the descriptor and reflection cases in both evaluators before
checking the shared host dispatch. In particular, a negative answer from
`hostAnswers` alone does not rule out a getter on strict arguments. -/
def eligible (s : State w) (name : String) (this : Val) (args : List Val) : Bool :=
  ordinary name && (OwnKeyKind.ofIntrinsic? name).isNone &&
  !(Val.host name == .host Object.prototypeToStringHandle && (strictArgumentsReceiver s this).isSome) &&
  name != Object.getOwnPropertyDescriptorsHandle && name != Object.hasOwnHandle &&
  (CollectionCall.local? name this args).isNone &&
  !(s.programGenerator this && IntrinsicName.resumesGenerator name) &&
  !hostAnswers s name this args

theorem ordinary_of_eligible (route : eligible s name this args) :
    name ≠ IntrinsicName.reflectSet ∧ name ≠ IntrinsicName.reflectGet ∧
    name ≠ IntrinsicName.reflectDefineProperty ∧
    name ≠ Object.definePropertyHandle ∧ name ≠ IntrinsicName.objectGetOwnPropertyDescriptor ∧
    name ≠ Object.definePropertiesHandle := by
  simp only [eligible, ordinary, Bool.and_eq_true, bne_iff_ne, and_assoc] at route
  obtain ⟨set, get, reflected, one, read, define, _⟩ := route
  exact ⟨set, get, reflected, one, read, define⟩

/-- Both evaluators reduce their direct dispatch to `hostInvoke` at the
entry state. The two surrounding wrappers must preserve that state. -/
theorem dispatch (route : eligible s name this args) (call : Call w)
    (body : Nat → List (Option Addr) → Told → M w Val) {target : Val} (fallback : M w Val)
    (direct : fallback s = hostInvoke (fun run => run) body name this args s) :
    withArgumentsTag call (.host name) this (withKeyReflection call (.host name) target fallback) s =
    (do let receiver ← toW this
        let inputs ← args.mapM toW
        body hostCode [] (.host name receiver inputs false)) s := by
  simp only [eligible, Bool.and_eq_true, bne_iff_ne, Option.isNone_iff_eq_none, Bool.not_eq_true',
    and_assoc] at route
  obtain ⟨_, keys, tag, descriptors, own, collection, generator, answers⟩ := route
  have skip (fallback : M w Val) : withArgumentsTag call (.host name) this fallback s = fallback s := by
    unfold withArgumentsTag
    split
    · next h =>
        have found : strictArgumentsReceiver s this = none := by
          cases e : strictArgumentsReceiver s this with
          | none => rfl
          | some => simp [h, e] at tag
        change (match strictArgumentsReceiver s this with
          | some a => getFrom call a this (.symbol (.wellKnown .toStringTag)) >>= argumentsTagResult
          | none => fallback) s = _
        rw [found]
    · rfl
  rw [skip]
  simp only [withKeyReflection, keys, direct, hostInvoke, beq_eq_false_iff_ne.mpr descriptors,
    beq_eq_false_iff_ne.mpr own, Bool.false_eq_true, ↓reduceIte, collection, M.bind_apply, getState,
    generator, answers]

/-- Hand off the receiver before the arguments: repeated objects must
reuse the handle allocated on their first appearance. -/
theorem eval (route : eligible s name this args) (n : Nat) :
    callFn (n + 1) (.host name) this args s =
    (do let receiver ← toW this
        let inputs ← args.mapM toW
        converse n hostCode [] (.host name receiver inputs false)) s := by
  obtain ⟨set, get, reflected, one, read, define⟩ := ordinary_of_eligible route
  simp [callFn]
  apply dispatch route (callFn n) (converse n)
  rfl

theorem eval_object {a : Addr} (route : eligible s name .undef [.obj a]) (n : Nat) :
    callFn (n + 1) (.host name) .undef [.obj a] s =
      (toW (.obj a) >>= fun arg => converse n hostCode [] (.host name (.prim .undef) [arg] false)) s := by
  rw [eval route]
  simp only [show (toW .undef : M w WVal) = pure (.prim .undef) from rfl,
    List.mapM_cons, List.mapM_nil, bind_assoc, pure_bind]

theorem worldArgs_object (name : String) (a : Addr) : worldArgs name .undef [.obj a] = none := by
  unfold worldArgs
  cases worldFunction name with
  | none => rfl
  | some method => cases method <;> rfl

end CoreJS.ExternalCall

end
