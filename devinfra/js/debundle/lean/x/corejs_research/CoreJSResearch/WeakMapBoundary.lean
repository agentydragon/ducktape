import EsmSplit.CoreJS.HostProfile
import EsmSplit.CoreJS.Scope

/-! A limit on empty native WeakMap construction: with the `unreplaced-WeakMap`
fact (`HostPromise.unreplacedCollection`) the object record cannot carry the
native brand. It adds no execution rule and assumes no pristine realm. -/

namespace CoreJS.WeakMapBoundary

/-- The represented fields of an otherwise empty noncallable object without a Promise slot.
These describe both a new native weak map (`collectionObject .weakMap`) and an
ordinary lookalike, even if both prototypes have been changed to null. -/
private def PlainShape (proto : Option Addr) (o : Obj) : Prop :=
  o.proto = proto ∧
    o.props = [] ∧
    o.code = none ∧ o.array = false ∧ o.frozen = false ∧ o.regexp = none ∧ o.promise = none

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
