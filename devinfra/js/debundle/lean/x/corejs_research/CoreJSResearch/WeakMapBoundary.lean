import EsmSplit.CoreJS.HostProfile
import EsmSplit.CoreJS.Scope

/-! Two limits on empty native WeakMap construction: without the
`unreplaced-WeakMap` fact (`HostPromise.unreplacedCollection`) it ends unknown,
and with it the object record cannot carry the native brand. Neither theorem
adds an execution rule or assumes a pristine realm. -/

namespace CoreJS.WeakMapBoundary

/-- An effect-free lookup of the `WeakMap` binding that returns anything but an
intrinsic collection constructor gives no construct operation. At sufficient
fuel the entire expression returns unknown with its input state, for every
world satisfying the lookup. -/
theorem stableRead_newEmpty {w : World} {identity : String}
    (h : w.StableRead (.binding "WeakMap") (.identity identity))
    (other : CollectionKind.ofIdentity? identity = none) (n : Nat) (env : Env) :
    evalExpr (W := w) (n + 3) env (.new (.prim (.globalRef "WeakMap") []) []) =
      unknown s!"host value {identity} is constructed" := by
  have binding : (readHostRef (.binding "WeakMap") : M w Val) = pure (.host identity) := by
    funext s
    simp only [readHostRef, h]
    rfl
  change
    (readHostRef (.binding "WeakMap") >>= fun ctor => constructTarget (n + 2) ctor ctor [] :
        M w Val) =
      _
  rw [binding, M.pure_bind]
  change constructHost identity (.host identity) [] = _
  unfold constructHost
  rw [other]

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
