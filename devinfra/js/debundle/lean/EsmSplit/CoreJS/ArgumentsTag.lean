module

public import EsmSplit.CoreJS.ObjectIdentity
public import EsmSplit.CoreJS.WeakMapToString

public section

namespace CoreJS

variable {W : World}

private theorem strictArguments_noOwnTag (args : List Val) :
    (strictArgumentsObject args).props.lookup (.symbol (.wellKnown .toStringTag)) = none := by
  apply List.lookup_eq_none_iff.mpr
  intro pair member
  simp only [strictArgumentsObject, List.mem_append, List.mem_map, List.mem_cons, List.not_mem_nil,
    or_false] at member
  rcases member with ⟨⟨_, _⟩, _, rfl⟩ | rfl | rfl | rfl <;> rfl

/-- For any number of actual arguments, the caller can save the alias
through Object and invoke the original method on it. Only the live
prototype's relevant descriptor and links are constrained. -/
theorem callFn_strictArguments_alias {s : State W} {a : Addr} {args : List Val} {root : Obj}
    (fresh : s.objAt a = some (strictArgumentsObject args))
    (parent : s.objAt objectProto = some root) (plain : root.proxy = none)
    (last : root.proto = none) (missing : root.props.lookup (.symbol (.wellKnown .toStringTag)) = none)
    (n : Nat) (this : Val) (rest extra : List Val) :
    (do
      let alias ← callFn (n + 1) (.host IntrinsicName.object) this (.obj a :: rest)
      callFn (n + 1) (.host Object.prototypeToStringHandle) alias extra : M W Val) s =
      .ok (.str "[object Arguments]") s := by
  let key := PropertyKey.symbol (.wellKnown .toStringTag)
  have original : callFn (n + 1) (.host IntrinsicName.object) this (.obj a :: rest) s =
      .ok (.obj a) s := by
    rw [callFn_object]
    simp [objectIdentityEligible, fresh, strictArgumentsObject, Obj.proxy, ObjKind.proxy?, Obj.strictArguments]
  have branded : strictArgumentsReceiver s (.obj a) = some a := by
    simp [strictArgumentsReceiver, fresh, strictArgumentsObject, Obj.strictArguments]
  have noSlot (o : Obj) (h : o.props.lookup key = none) : propertyAt s o key = none := by
    unfold propertyAt
    rw [h]
    cases o.integerView <;> rfl
  have skip := noSlot _ (strictArguments_noOwnTag args)
  have finish := noSlot _ missing
  have proto : (strictArgumentsObject args).proto = some objectProto := rfl
  have direct : (strictArgumentsObject args).proxy = none := rfl
  have walk : proxyLookup s a key = none ∧ hostConstructorLookup s a key = false ∧
      findProp s s.objectCount a key = .known none := by
    have distinct : objectProto ≠ functionProto := by decide
    unfold proxyLookup hostConstructorLookup findProp
    match s.objectCount with
    | 0 => exact ⟨rfl, rfl, rfl⟩
    | 1 | _ + 2 =>
      simp [findOnPrototype, proxyLookupStep, hostConstructorLookupStep, fresh, direct, skip,
        proto, parent, plain, finish, last, distinct]
  obtain ⟨noProxy, noHost, notFound⟩ := walk
  have lookup : lookupProp a key s = .ok none s := by
    simp only [lookupProp, noProxy, noHost, Bool.false_eq_true, ↓reduceIte, notFound]
  have read : getFrom (callFn n) a (.obj a) key s = .ok .undef s := by
    rw [getFrom_of_noProxy _ _ noProxy]
    simp only [getOrdinaryFromWith, M.bind_apply, lookup]
    rfl
  rw [M.bind_apply, original]
  change callFn (n + 1) (.host Object.prototypeToStringHandle) (.obj a) extra s = _
  rw [callFn_objectToString, branded]
  change (getFrom (callFn n) a (.obj a) key >>= argumentsTagResult) s = _
  rw [M.bind_apply, read]
  rfl

/-- A live accessor, own or inherited, runs once on the original receiver.
All effects and abrupt outcomes of that call reach the enclosing evaluator. -/
theorem callFn_strictArguments_getter {s : State W} {a : Addr} {o : Obj} {getter setter : Val}
    {e c : Bool} (found : s.objAt a = some o) (brand : o.strictArguments = true)
    (lookup : lookupProp a (.symbol (.wellKnown .toStringTag)) s =
      .ok (some (.accessor getter setter e c)) s) (present : getter ≠ .undef)
    (n : Nat) (args : List Val) :
    callFn (n + 1) (.host Object.prototypeToStringHandle) (.obj a) args s =
      (callFn n getter (.obj a) [] >>= argumentsTagResult) s := by
  let key := PropertyKey.symbol (.wellKnown .toStringTag)
  have direct : proxyLookup s a key = none := by
    cases h : proxyLookup s a key with
    | none => rfl
    | some proxy => simp [lookupProp, show proxyLookup s a (.symbol (.wellKnown .toStringTag)) =
        some proxy from h, unknown] at lookup
  have read : getFrom (callFn n) a (.obj a) key s = callFn n getter (.obj a) [] s := by
    rw [getFrom_of_noProxy _ _ direct]
    simp only [getOrdinaryFromWith, M.bind_apply, key, lookup]
  have branded : strictArgumentsReceiver s (.obj a) = some a := by
    simp [strictArgumentsReceiver, found, brand]
  rw [callFn_objectToString, branded]
  change (getFrom (callFn n) a (.obj a) key >>= argumentsTagResult) s = _
  rw [M.bind_apply, read, M.bind_apply]

/-- A copy with precisely the same prototype and descriptors must still
ask the world. No builtin tag follows from the copied properties. -/
theorem callFn_strictArguments_copy {s : State W} {a : Addr} (values : List Val)
    (copy : s.objAt a = some
      { proto := (strictArgumentsObject values).proto, props := (strictArgumentsObject values).props })
    (n : Nat) (args : List Val) :
    callFn (n + 1) (.host Object.prototypeToStringHandle) (.obj a) args s =
      (do
        let receiver ← toW (.obj a)
        let argv ← args.mapM toW
        converse n hostCode [] (.host Object.prototypeToStringHandle receiver argv false)) s := by
  rw [callFn_objectToString]
  simp [strictArgumentsReceiver, copy, Obj.strictArguments, callableToStringEligible]

end CoreJS

end
