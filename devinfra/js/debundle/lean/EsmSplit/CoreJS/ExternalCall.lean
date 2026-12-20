module

public import EsmSplit.CoreJS.Machine.Machine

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

/-- The suspending machine spends one tick before entering the conversation.
No assumption about the world's reply or the remaining fuel is required. -/
theorem machine (route : eligible s name this args) (n : Nat) :
    Machine.call (n + 1) (.host name) this args s =
    (do let receiver ← toW this
        let inputs ← args.mapM toW
        Machine.converse n hostCode [] (.host name receiver inputs false)) s := by
  obtain ⟨set, get, reflected, one, read, define⟩ := ordinary_of_eligible route
  simp [Machine.call]
  apply dispatch route (Machine.call n) (Machine.converse n)
  rfl

/-- A single argument with an undefined receiver enters the conversation
in the successor of its conversion. In particular, a newly handed object
is already available to the first request, even if the host throws. -/
theorem machine_one {arg : Val} {input : WVal} {t : State w}
    (route : eligible s name .undef [arg]) (sent : toW arg s = .ok input t) (n : Nat) :
    Machine.call (n + 1) (.host name) .undef [arg] s =
      Machine.converse n hostCode [] (.host name (.prim .undef) [input] false) t := by
  rw [machine route]
  simp only [show (toW .undef : M w WVal) = pure (.prim .undef) from rfl,
    List.mapM_cons, List.mapM_nil, bind_assoc, pure_bind]
  erw [M.bind_apply, sent]

theorem machine_num {x : Float} (route : eligible s name .undef [.num x]) (n : Nat) :
    Machine.call (n + 1) (.host name) .undef [.num x] s =
      Machine.converse n hostCode [] (.host name (.prim .undef) [.prim (.num x)] false) s :=
  machine_one route rfl n

theorem worldArgs_object (name : String) (a : Addr) : worldArgs name .undef [.obj a] = none := by
  unfold worldArgs
  cases worldFunction name with
  | none => rfl
  | some method => cases method <;> rfl

end CoreJS.ExternalCall

namespace CoreJS.HoistedFunctionLink

/-- A direct call with one object argument reaches the host conversation
after ruling out the intrinsic handlers. -/
def hostFallback {w : World} (s : State w) (name : String) (a : Addr) : Bool :=
  ExternalCall.eligible s name .undef [.obj a]

end CoreJS.HoistedFunctionLink

end
