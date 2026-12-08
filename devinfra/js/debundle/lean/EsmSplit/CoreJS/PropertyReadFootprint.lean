module

public import EsmSplit.CoreJS.ClassParents
public import EsmSplit.CoreJS.Move

@[expose] public section

namespace CoreJS

variable {W : World}

/-- The receiver has no own descriptor for this name, and its only prototype
has neither the name nor a further prototype. These facts concern the actual
two heap records at the point of evaluation. -/
structure AbsentProperty (s : State W) (receiver parent : Addr) (key : String) : Prop where
  receiverRecord : ∃ o, s.objAt receiver = some o ∧ o.proto = some parent ∧ o.integerView = none ∧ o.props.lookup (.str key) = none
  parentRecord : ∃ p, s.objAt parent = some p ∧ p.proto = none ∧ p.integerView = none ∧ p.props.lookup (.str key) = none

theorem AbsentProperty.transport {s t : State W} (h : AbsentProperty s a p k)
    (receiver : s.objAt a = t.objAt a) (parent : s.objAt p = t.objAt p) : AbsentProperty t a p k := by
  exact ⟨receiver ▸ h.receiverRecord, parent ▸ h.parentRecord⟩

private theorem AbsentProperty.find {s : State W} (h : AbsentProperty s a p k) (n : Nat) :
    findProp s n a (.str k) = none := by
  obtain ⟨⟨_, obj, proto, view, field⟩, ⟨_, parent, last, rootView, absent⟩⟩ := h
  match n with
  | 0 => rfl
  | 1 => simp [findProp, propertyAt, obj, field, proto, view]
  | n + 2 => simp [findProp, propertyAt, obj, field, proto, view, parent, absent, last, rootView]

/-- Both tests in a keyless factory call inspect the same two records.
No getter or host code runs, and neither observation changes the state. -/
theorem AbsentProperty.observe {s : State W} (h : AbsentProperty s a p k) (call : Call W) :
    getProp call (.obj a) (.str k) s = .ok .undef s ∧
      hasProp (.str k) (.obj a) s = .ok (.bool false) s := by
  have lookup : lookupProp a (.str k) s = .ok none s := by
    change Res.ok (findProp s s.objectCount a (.str k)) s = _
    rw [h.find]
  constructor
  · change getFrom call a (.obj a) (.str k) s = _
    simp only [getFrom, getFromWith, M.bind_apply, lookup]; rfl
  · change Res.ok (Val.bool (findProp s s.objectCount a (.str k)).isSome) s = _
    rw [h.find]
    rfl

/-- A foreign receiver and prototype can be shared across the exchange. Only
the read footprint needs to agree. Each side can allocate in its own region. -/
theorem SeesObjects.observeAbsent {s t : State W} (view : SeesObjects r cells objects s t)
    (receiver : objects a) (parent : objects p) (absent : AbsentProperty s a p k) (call : Call W) :
    getProp call (.obj a) (.str k) t = .ok .undef t ∧
      hasProp (.str k) (.obj a) t = .ok (.bool false) t :=
  (absent.transport (view.objectsAgree a receiver) (view.objectsAgree p parent)).observe call

/-- A factory reading an own data slot only needs the receiver in its object
footprint. Its value can itself be an object or closure. -/
theorem SeesObjects.readOwnData {s t : State W} (view : SeesObjects r cells objects s t)
    (receiver : objects a) (present : s.objAt a = some o)
    (field : o.props.lookup (.str k) = some (.data v writable enumerable configurable)) (call : Call W) :
    getProp call (.obj a) (.str k) t = .ok v t :=
  getProp_ownData call ((view.objectsAgree a receiver).symm.trans present) field

end CoreJS

end
