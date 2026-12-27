module

public import CoreJS.Runtime.OwnDataRead

@[expose] public section

namespace CoreJS

/-- An own data property resolves without traversing a prototype. -/
theorem lookupProp_ownData {s : State W} {a : Addr} {w e c : Bool} {o : Obj} {old : Val} (key : String)
    (record : s.objAt a = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data old w e c)) :
    lookupProp a (.str key) s = .ok (some (.data old w e c)) s := by
  have enough := State.objectCount_pos_of_objAt record
  cases count : s.objectCount with
  | zero => simp [count] at enough
  | succ n => simp [lookupProp, proxyLookup, hostConstructorLookup, hostConstructorLookupStep,
      count, findOnPrototype_succ, proxyLookupStep, plain, findProp, record, propertyAt, field]

def Obj.replaceData (key : String) (v : Val) (e c : Bool) (o : Obj) : Obj :=
  {o with props := setOwn o.props (.str key) (.data v true e c)}

/-- OrdinarySetWithOwnDescriptor updates only the value of an existing
writable own data property. Keep the write guard and enumeration revision. -/
theorem setProp_ownWritable {s : State W} {a : Addr} {o : Obj} {old : Val} {e c : Bool}
    (key : String) (v : Val) (call : Call W)
    (record : s.objAt a = some o) (plain : o.proxy = none)
    (ordinary : o.array = false) (noView : o.integerView = none)
    (field : o.props.lookup (.str key) = some (.data old true e c)) :
    setProp call (.obj a) (.str key) v s = writeObj a (Obj.replaceData key v e c) s := by
  have lookup := lookupProp_ownData key record plain field
  have inspect : inspectProxyLookup a (.str key) s = .ok none s := by
    cases found : proxyLookup s a (.str key) with
    | none => simp [inspectProxyLookup, found]
    | some proxy => simp [lookupProp, found, unknown] at lookup
  have direct : inspectProxy (.obj a) s = .ok none s := by
    simp [inspectProxy, State.proxyOf, record, plain]
  have get : getNonProxyObj a s = .ok o s := by
    simp [getNonProxyObj, record, plain]
  simp only [setProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl,
    direct, get, noView]
  rw [setFromWith, setFromWithOutcome, setFromWithOutcomeFuel.eq_1]
  simp only [M.bind_apply, inspect, direct, ordinarySetOutcome, lookup, setOnReceiverWithOutcome,
    setOnReceiverOutcome, get, field, ordinarySetWithOwnDescriptorReceiver, defineOwnForSet,
    defineOwnWith, ordinary, ownIndexWrite, noView,
    Option.isSome_none, Option.isNone_some, Option.getD_some, Bool.and_false, Bool.false_and,
    Bool.false_eq_true, ↓reduceIte]
  suffices put : ((writeObj a (Obj.replaceData key v e c) >>= fun _ => pure SetOutcome.applied) >>=
    SetOutcome.requireSuccess) s = writeObj a (Obj.replaceData key v e c) s by
    cases e <;> cases c <;> exact put
  simp only [M.bind_apply]
  cases writeObj a (Obj.replaceData key v e c) s <;> rfl

/-- An ordinary receiver creates a fresh property only after a miss on the entire chain.
Restrict the name to non-indices: a typed array in the chain can absorb an indexed write. -/
theorem setProp_fresh {s : State W} {a : Addr} {o : Obj} (key : String) (v : Val) (call : Call W)
    (record : s.objAt a = some o) (plain : o.proxy = none)
    (ordinary : o.array = false) (noView : o.integerView = none) (extensible : o.extensible = true)
    (field : o.props.lookup (.str key) = none) (nonIndex : (integerIndex (.str key)).isCanonical = false)
    (lookup : lookupProp a (.str key) s = .ok none s) :
    setProp call (.obj a) (.str key) v s = writeObj a (Obj.replaceData key v true true) s := by
  have inspect : inspectProxyLookup a (.str key) s = .ok none s := by
    cases found : proxyLookup s a (.str key) with
    | none => simp [inspectProxyLookup, found]
    | some proxy => simp [lookupProp, found, unknown] at lookup
  have direct : inspectProxy (.obj a) s = .ok none s := by
    simp [inspectProxy, State.proxyOf, record, plain]
  have get : getNonProxyObj a s = .ok o s := by
    simp [getNonProxyObj, record, plain]
  simp only [setProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl,
    direct, get, noView]
  rw [setFromWith, setFromWithOutcome, setFromWithOutcomeFuel.eq_1]
  simp only [M.bind_apply, inspect, direct, ordinarySetOutcome, lookup,
    inspectMissingIntegerIndex, missingIntegerIndexOwner, nonIndex, setOnReceiverWithOutcome, setOnReceiverOutcome,
    get, field, ordinarySetWithOwnDescriptorReceiver, defineOwnForSet, defineOwnWith, ordinary, extensible, ownIndexWrite,
    Option.isNone_some, Option.getD_some, Bool.and_false, Bool.false_and,
    Bool.false_eq_true, ↓reduceIte]
  suffices put : ((writeObj a (Obj.replaceData key v true true) >>= fun _ => pure SetOutcome.applied) >>=
    SetOutcome.requireSuccess) s = writeObj a (Obj.replaceData key v true true) s from put
  simp only [M.bind_apply]
  cases writeObj a (Obj.replaceData key v true true) s <;> rfl

end CoreJS

end
