module

public import EsmSplit.CoreJS.RegionLocal

@[expose] public section

namespace CoreJS.FreshPropertyWrite

def emptyObject : Obj := { proto := some objectProto, props := [] }

def withoutPrototype (o : Obj) : Obj := { o with proto := none }

def allocate : M w Addr := do
  let a ← alloc emptyObject
  initializeObj a withoutPrototype
  return a

theorem local_allocate : Local r (fun _ => False) (allocate : M w Addr) := by
  refine (local_alloc _).bind fun a ⟨s, t, hr, ha⟩ => ?_
  exact (local_initializeObj ((alloc_region ha).trans hr) _).bind' fun _ => local_pure _

def insertField (k : PropertyKey) (v : Val) (o : Obj) : Obj :=
  { o with props := setOwn o.props k (.data v true true true) }

/-- On an extensible ordinary receiver with no prototype and no own key, the
first strict assignment inserts an own data property. Its lookup cannot call
a setter. The ordinary write guard still applies. -/
theorem setFrom_nullProto {w : World} {s : State w} {a : Addr} {o : Obj} (call : Call w)
    (k : PropertyKey) (v : Val) (atReceiver : s.objAt a = some o)
    (proto : o.proto = none) (noProxy : o.proxy = none) (absent : o.props.lookup k = none)
    (ordinary : o.array = false) (noView : o.integerView = none) (extensible : o.extensible = true) :
    setFrom call a (.obj a) k v s = writeObj a (insertField k v) s := by
  have lookup : lookupProp a k s = .ok none s := by
    cases count : s.objectCount with
    | zero => simp [lookupProp, proxyLookup, hostConstructorLookup, count, findOnPrototype, findProp]
    | succ n => simp [lookupProp, proxyLookup, hostConstructorLookup, hostConstructorLookupStep, count, findOnPrototype, proxyLookupStep,
        findProp, atReceiver, propertyAt, absent, noView, noProxy, proto]
  have ordinaryMiss : missingIntegerIndexOwner s a k = none := by
    unfold missingIntegerIndexOwner
    split
    · cases s.objectCount <;> simp [findOnPrototype, atReceiver, noView, proto]
    · rfl
  simp only [setFrom, ordinarySetOutcome, SetOutcome.requireSuccess, M.bind_apply, lookup, inspectMissingIntegerIndex, ordinaryMiss, setOnReceiverOutcome, getNonProxyObj, atReceiver, noProxy, Option.isSome_none, Bool.false_eq_true, ↓reduceIte, absent,
    ordinarySetWithOwnDescriptorReceiver, defineOwnForSet, defineOwnWith, extensible, Bool.not_true,
    ordinary, Bool.false_and, Bool.false_eq_true, ↓reduceIte,
    ownIndexWrite, noView, Option.isSome_none, Bool.false_and, Option.isNone_some, Option.getD_some]
  change ((writeObj a (insertField k v) >>= fun _ => pure SetOutcome.applied) >>=
    SetOutcome.requireSuccess) s = writeObj a (insertField k v) s
  simp only [M.bind_apply]
  cases writeObj a (insertField k v) s <;> rfl

end CoreJS.FreshPropertyWrite

end
