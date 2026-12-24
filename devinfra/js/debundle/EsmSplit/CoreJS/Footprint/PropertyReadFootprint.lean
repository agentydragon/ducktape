module

public import EsmSplit.CoreJS.OwnDataRead
public import EsmSplit.CoreJS.RegionLocal

@[expose] public section

namespace CoreJS

variable {W : World}

/-- [OrdinaryHasProperty](https://tc39.es/ecma262/#sec-ordinaryhasproperty)
stops at an own descriptor of either kind and never calls its getter. An
unobserved slot has unknown presence. -/
theorem hasProp_own {s : State W} {a : Addr} {o : Obj} {key : String} {p : Property}
    (found : s.objAt a = some o) (ordinary : o.proxy = none)
    (own : o.props.lookup (.str key) = some p) (known : p ≠ .unobserved) :
    hasProp (.str key) (.obj a) s = .ok (.bool true) s := by
  simp only [hasProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl, lookupProp]
  have enough := State.objectCount_pos_of_objAt found
  cases count : s.objectCount with
  | zero => simp [count] at enough
  | succ n => cases p <;> simp_all [findProp, proxyLookup, findOnPrototype, proxyLookupStep,
      hostConstructorLookup, hostConstructorLookupStep, propertyAt, pure]

/-- The receiver has no own descriptor for this name, and its only prototype
has neither the name nor a further prototype. These facts concern the actual
two heap records at the point of evaluation. -/
structure AbsentProperty (s : State W) (receiver parent : Addr) (key : String) : Prop where
  receiverRecord : ∃ o, s.objAt receiver = some o ∧ o.proto = some parent ∧ o.integerView = none ∧ o.proxy = none ∧ o.props.lookup (.str key) = none
  parentRecord : ∃ p, s.objAt parent = some p ∧ p.proto = none ∧ p.integerView = none ∧ p.proxy = none ∧ p.props.lookup (.str key) = none

theorem AbsentProperty.transport {s t : State W} (h : AbsentProperty s a p k)
    (receiver : s.objAt a = t.objAt a) (parent : s.objAt p = t.objAt p) : AbsentProperty t a p k := by
  exact ⟨receiver ▸ h.receiverRecord, parent ▸ h.parentRecord⟩

private theorem AbsentProperty.find {s : State W} (h : AbsentProperty s a p k) (n : Nat) :
    findProp s n a (.str k) = .known none := by
  obtain ⟨⟨_, obj, proto, view, ordinary, field⟩, ⟨_, parent, last, rootView, rootOrdinary, absent⟩⟩ := h
  match n with
  | 0 => rfl
  | 1 => simp [findProp, findOnPrototype, propertyAt, obj, field, proto, view]
  | n + 2 => simp [findProp, findOnPrototype, propertyAt, obj, field, proto, view, parent, absent, last, rootView]

private theorem AbsentProperty.noProxy {s : State W} (h : AbsentProperty s a p k) :
    proxyLookup s a (.str k) = none := by
  obtain ⟨⟨_, obj, proto, view, ordinary, field⟩, ⟨_, parent, last, rootView, rootOrdinary, absent⟩⟩ := h
  match n : s.objectCount with
  | 0 => simp [proxyLookup, n, findOnPrototype]
  | 1 => simp [proxyLookup, n, findOnPrototype, proxyLookupStep, obj, field, proto, view, ordinary, propertyAt]
  | m + 2 => simp [proxyLookup, n, findOnPrototype, proxyLookupStep, obj,
      field, proto, view, ordinary, parent, absent, last, rootView, rootOrdinary, propertyAt]

private theorem AbsentProperty.noHostConstructor {s : State W} (h : AbsentProperty s a p k)
    (ordinaryParent : p ≠ functionProto) : hostConstructorLookup s a (.str k) = false := by
  obtain ⟨⟨_, obj, proto, view, _, field⟩, ⟨_, parent, last, rootView, _, absent⟩⟩ := h
  match n : s.objectCount with
  | 0 => simp [hostConstructorLookup, n, findOnPrototype]
  | 1 => simp [hostConstructorLookup, n, findOnPrototype, hostConstructorLookupStep, obj, field,
      proto, view, propertyAt, ordinaryParent]
  | m + 2 => simp [hostConstructorLookup, n, findOnPrototype, hostConstructorLookupStep, obj, field,
      proto, view, propertyAt, ordinaryParent, parent, absent, last, rootView]

/-- Both tests in a keyless factory call inspect the same two records.
No getter or host code runs, and neither observation changes the state. -/
theorem AbsentProperty.observe {s : State W} (h : AbsentProperty s a p k) (ordinaryParent : p ≠ functionProto) (call : Call W) :
    getProp call (.obj a) (.str k) s = .ok .undef s ∧
      hasProp (.str k) (.obj a) s = .ok (.bool false) s := by
  have lookup : lookupProp a (.str k) s = .ok none s := by
    simp [lookupProp, h.noProxy, h.find, h.noHostConstructor ordinaryParent]
  constructor
  · change getFrom call a (.obj a) (.str k) s = _
    rw [getFrom_of_noProxy call _ h.noProxy]
    simp only [getOrdinaryFromWith, M.bind_apply, lookup]; rfl
  · simp only [hasProp, M.bind_apply, show toKey (.str k) s = .ok (.str k) s from rfl, lookup]
    rfl

/-- A foreign receiver and prototype can be shared across the exchange. Only
the read footprint needs to agree. Each side can allocate in its own region. -/
theorem SeesObjects.observeAbsent {s t : State W} (view : SeesObjects r cells objects s t)
    (receiver : objects a) (parent : objects p) (absent : AbsentProperty s a p k) (ordinaryParent : p ≠ functionProto) (call : Call W) :
    getProp call (.obj a) (.str k) t = .ok .undef t ∧
      hasProp (.str k) (.obj a) t = .ok (.bool false) t :=
  (absent.transport (view.objectsAgree a receiver) (view.objectsAgree p parent)).observe ordinaryParent call

/-- A factory reading an own data slot only needs the receiver in its object
footprint. Its value can itself be an object or closure. -/
theorem SeesObjects.readOwnData {s t : State W} (view : SeesObjects r cells objects s t)
    (receiver : objects a) (present : s.objAt a = some o) (ordinary : o.proxy = none)
    (field : o.props.lookup (.str k) = some (.data v writable enumerable configurable)) (call : Call W) :
    getProp call (.obj a) (.str k) t = .ok v t :=
  getProp_ownData call ((view.objectsAgree a receiver).symm.trans present) ordinary field

end CoreJS

end
