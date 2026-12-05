import EsmSplit.CoreJS.HostProfile
import EsmSplit.CoreJS.Scope

/-! The limit of empty native WeakMap construction without the
`unreplaced-WeakMap` fact (`HostPromise.unreplacedCollection`). The theorem
adds no execution rule and assumes no pristine realm. -/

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

end CoreJS.WeakMapBoundary
