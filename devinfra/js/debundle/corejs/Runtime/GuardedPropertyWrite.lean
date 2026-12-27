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

def Obj.replaceData (growth : Option Nat) (key : String) (v : Val) (e c : Bool) (o : Obj) : Obj :=
  {o with props := defineOwnProps growth o (.str key) (.data v true e c)}

/-- A plain receiver and a proxy-free search path enter OrdinarySet. -/
theorem setProp_of_noProxy {s : State W} {a : Addr} {o : Obj} (key : String) (v : Val) (call : Call W)
    (record : s.objAt a = some o) (plain : o.proxy = none) (noView : o.integerView = none)
    (noProxy : proxyLookup s a (.str key) = none) :
    setProp call (.obj a) (.str key) v s =
      (ordinarySetOutcome call a (.obj a) (.str key) v
        (setOnReceiverWithOutcome call (.obj a) (.str key) v) >>= SetOutcome.requireSuccess) s := by
  have direct : inspectProxy (.obj a) s = .ok none s := by
    simp [inspectProxy, State.proxyOf, record, plain]
  have get : getNonProxyObj a s = .ok o s := by
    simp [getNonProxyObj, record, plain]
  simp only [setProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl,
    direct, get, noView]
  rw [setFromWith, setFromWithOutcome, setFromWithOutcomeFuel.eq_1]
  simp only [M.bind_apply, inspectProxyLookup, noProxy]

/-- A missing own descriptor permits creation only on an extensible receiver. -/
theorem setOnReceiverWithOutcome_fresh {s : State W} {a : Addr} {o : Obj} (key : String) (v : Val) (call : Call W)
    (record : s.objAt a = some o) (plain : o.proxy = none)
    (ordinary : (o.array && ((.str key : PropertyKey) == .str "length")) = false) (noView : o.integerView = none)
    {growth : Option Nat} (index : ownIndexWrite o (.str key) = some growth)
    (field : o.props.lookup (.str key) = none) :
    setOnReceiverWithOutcome call (.obj a) (.str key) v s =
      (if o.extensible then writeObj a (Obj.replaceData growth key v true true) >>= fun _ => pure SetOutcome.applied
       else pure (.rejected "cannot add property to a non-extensible object")) s := by
  have direct : inspectProxy (.obj a) s = .ok none s := by
    simp [inspectProxy, State.proxyOf, record, plain]
  have get : getNonProxyObj a s = .ok o s := by
    simp [getNonProxyObj, record, plain]
  cases extensible : o.extensible <;> simp only [setOnReceiverWithOutcome, M.bind_apply, direct, setOnReceiverOutcome, get, field,
    ordinarySetWithOwnDescriptorReceiver, defineOwnForSet, defineOwnWith, ordinary, extensible, Obj.hasOwnIntegerIndex,
    index, Option.isNone_some, Option.getD_some, Bool.false_and,
    Bool.false_eq_true, ↓reduceIte] <;>
    simp only [noView, Option.isNone_none, Option.any_none, Bool.not_false,
      Bool.not_true, Bool.false_and, Bool.true_and, Bool.false_eq_true, ↓reduceIte] <;> rfl

/-- OrdinarySetWithOwnDescriptor updates only the value of an existing
writable own data property. Keep the write guard and enumeration revision. -/
theorem setProp_ownWritable {s : State W} {a : Addr} {o : Obj} {old : Val} {e c : Bool}
    (key : String) (v : Val) (call : Call W)
    (record : s.objAt a = some o) (plain : o.proxy = none)
    (ordinary : (o.array && ((.str key : PropertyKey) == .str "length")) = false) (noView : o.integerView = none)
    {growth : Option Nat} (index : ownIndexWrite o (.str key) = some growth)
    (field : o.props.lookup (.str key) = some (.data old true e c)) :
    setProp call (.obj a) (.str key) v s = writeObj a (Obj.replaceData growth key v e c) s := by
  have lookup := lookupProp_ownData key record plain field
  have noProxy : proxyLookup s a (.str key) = none := by
    cases found : proxyLookup s a (.str key) with
    | none => rfl
    | some proxy => simp [lookupProp, found, unknown] at lookup
  rw [setProp_of_noProxy key v call record plain noView noProxy]
  have direct : inspectProxy (.obj a) s = .ok none s := by
    simp [inspectProxy, State.proxyOf, record, plain]
  have get : getNonProxyObj a s = .ok o s := by
    simp [getNonProxyObj, record, plain]
  simp only [M.bind_apply, direct, ordinarySetOutcome, lookup, setOnReceiverWithOutcome,
    setOnReceiverOutcome, get, field, ordinarySetWithOwnDescriptorReceiver, defineOwnForSet,
    defineOwnWith, ordinary, index,
    Option.isNone_some, Option.getD_some, Bool.and_false, Bool.false_and,
    Bool.false_eq_true, ↓reduceIte]
  suffices put : ((writeObj a (Obj.replaceData growth key v e c) >>= fun _ => pure SetOutcome.applied) >>=
    SetOutcome.requireSuccess) s = writeObj a (Obj.replaceData growth key v e c) s by
    cases e <;> cases c <;> exact put
  simp only [M.bind_apply]
  cases writeObj a (Obj.replaceData growth key v e c) s <;> rfl

end CoreJS

end
