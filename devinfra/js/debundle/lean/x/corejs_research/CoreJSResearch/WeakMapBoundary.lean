module

public import EsmSplit.CoreJS.HostProfile
public import EsmSplit.CoreJS.Scope

@[expose] public section

/-! A limit on empty native WeakMap construction: with the `unreplaced-WeakMap`
fact (`HostPromise.unreplacedCollection`) the object record cannot carry the
native brand. It adds no execution rule and assumes no pristine realm. -/

namespace CoreJS.WeakMapBoundary

/-- The represented fields of an empty noncallable object with default internal
slots and enumeration metadata. A new weak map (`collectionObject .weakMap`) and
an ordinary lookalike can have this shape with the same prototype. -/
def PlainShape (proto : Option Addr) (o : Obj) : Prop :=
  o.proto = proto ∧
    o.props = [] ∧
    o.code = none ∧ o.array = false ∧ o.integerView = none ∧ o.frozen = false ∧ o.regexp = none ∧ o.promise = none ∧
    o.setData = none ∧ o.mapData = none ∧ o.mapValueCursor = none ∧ o.forInRevision = none ∧ o.forInSnapshot = [] ∧
      o.proxy = none

/-- No brand observation based on these object records alone can accept the
native receiver while rejecting the ordinary one. This is a statement about
the present representation, not about an evaluator with another internal slot
or an address-indexed table. -/
theorem sameShape_sameObservation (p : Option Addr) (a b : Obj) (ha : PlainShape p a)
    (hb : PlainShape p b) (observe : Obj → Bool) : observe a = observe b := by
  cases a
  cases b
  simp_all [PlainShape]

end CoreJS.WeakMapBoundary

end
