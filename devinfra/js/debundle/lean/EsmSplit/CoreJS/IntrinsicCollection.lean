import EsmSplit.CoreJS.HostPromise
import EsmSplit.CoreJS.ReadyCompletion

/-! `new X()` with no arguments, where a promise keeps the global binding `X`
the intrinsic collection constructor `%X%`: one allocation in the running
region, which completes wherever that region exists. -/

namespace CoreJS

namespace CollectionKind

def newExpr (k : CollectionKind) : Expr :=
  .new (.prim (.globalRef k.global) []) []

theorem evalNew {w : World} {k : CollectionKind}
    (h : w.StableRead (.binding k.global) (.identity k.identity)) (n : Nat) (env : Env) :
    evalExpr (W := w) (n + 3) env k.newExpr = (do
      let a ← alloc (collectionObject k)
      pure (.obj a)) := by
  have binding : (readHostRef (.binding k.global) : M w Val) = pure (.host k.identity) := by
    funext s
    simp only [readHostRef, h]
    rfl
  change
    (readHostRef (.binding k.global) >>= fun ctor => constructTarget (n + 2) ctor ctor [] :
        M w Val) =
      _
  rw [binding, M.pure_bind]
  change constructHost _ k.identity (.host k.identity) [] = _
  unfold constructHost
  rw [ofIdentity?_identity]
  simp

/-- Writes only the region it runs in and reads no binding. -/
theorem evalNew_local {w : World} {k : CollectionKind}
    (h : w.StableRead (.binding k.global) (.identity k.identity)) (r : Nat) (R : Addr → Prop)
    (fuel : Nat) (env : Env) : Local r R (evalExpr (W := w) fuel env k.newExpr) := by
  match fuel with
  | 0 | 1 | 2 => exact local_outOfFuel
  | n + 3 =>
    rw [evalNew h]
    exact (local_alloc _).bind' fun _ => local_pure _

/-- Completes wherever the running region exists, leaving the bindings as they were. -/
theorem evalNew_ok {w : World} {k : CollectionKind}
    (h : w.StableRead (.binding k.global) (.identity k.identity)) (n : Nat) (env : Env)
    (s : State w) (hs : Sized s) :
    ∃ v t, evalExpr (W := w) (n + 3) env k.newExpr s = .ok v t ∧ Sized t ∧ t.cells = s.cells := by
  obtain ⟨a, t, run, ht, _⟩ := total_alloc (W := w) (collectionObject k) s hs
  refine ⟨.obj a, t, ?_, ht, ?_⟩
  · rw [evalNew h, M.bind_apply, run]
    rfl
  · unfold alloc at run
    split at run <;> cases run
    rfl

end CollectionKind

namespace HostPromise

/-- The collection kind `e` constructs, if `e` is `new X()` for a collection
constructor whose binding `promises` keep unreplaced. -/
def newCollection? (promises : List HostPromise) (e : Expr) :
    Option ((k : CollectionKind) ×' (e = k.newExpr ∧ unreplacedCollection k ∈ closure promises)) :=
  match e with
  | .new (.prim (.globalRef b) []) [] =>
    CollectionKind.all.findSome? fun k =>
      if h : b = k.global ∧ unreplacedCollection k ∈ closure promises then
        some ⟨k, by rw [h.1]; rfl, h.2⟩
      else none
  | _ => none

theorem newCollection_read {promises : List HostPromise} {w : World} (hw : Worlds promises w)
    {k : CollectionKind} (mem : unreplacedCollection k ∈ closure promises) :
    w.StableRead (.binding k.global) (.identity k.identity) :=
  closure_worlds hw _ mem

end HostPromise

end CoreJS
