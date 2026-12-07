import EsmSplit.CoreJS.ClassInitializer
import EsmSplit.CoreJS.FreshPropertyWrite
import EsmSplit.CoreJS.HostPromise
import EsmSplit.CoreJS.ReadyCompletion

/-! A checked intrinsic initializer allocates in its running region. Its
ambient reads are stable and effect-free under the given host promises. -/

namespace CoreJS

namespace CollectionKind

def newExpr (k : CollectionKind) : Expr :=
  .new (.prim (.globalRef k.global) []) []

theorem evalNew {w : World} {k : CollectionKind}
    (h : w.StableRead (.binding k.global) (.identity k.identity)) (n : Nat) (env : Env) :
    evalExpr (W := w) (n + 3) env k.newExpr =
      (alloc (collectionObject k) >>= fun a => pure (.obj a)) := by
  change
    (readObservedRef (.binding k.global) >>= fun ctor => constructTarget (n + 2) ctor ctor [] :
        M w Val) =
      _
  have noRealmAddr : errorRealmAddr? (.host k.identity) = none := by cases k <;> decide
  rw [h.readObservedRef_eq_pure noRealmAddr, M.pure_bind]
  change constructHost _ k.identity (.host k.identity) [] = _
  unfold constructHost
  have notArray : (k.identity == "intrinsic.Array") = false := by cases k <;> decide
  have notRegExp : (k.identity == "intrinsic.RegExp") = false := by cases k <;> decide
  simp only [notArray, notRegExp, Bool.false_and]
  rw [ofIdentity?_identity]
  simp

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

/-- An initializer that writes only its running region, completes when the
region is present, and keeps its existing bindings unchanged. -/
structure AllocatingInitializer (promises : List HostPromise) (e : Expr) : Prop where
  frames : ∀ w, HostPromise.Worlds promises w → ∀ r fuel env,
    Local r (fun _ => False) (evalExpr (W := w) fuel env e)
  completes : ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ fuel env (s : State w), bound ≤ fuel → Sized s →
    ∃ v t, evalExpr (W := w) fuel env e s = .ok v t ∧ Sized t ∧ Extends s t

namespace AllocatingInitializer

private theorem ofAllocation {promises e} (object : Obj) (value : Addr → Val)
    (short : ∀ (w : World) fuel env, fuel < 3 →
      evalExpr (W := w) fuel env e = outOfFuel)
    (run : ∀ w, HostPromise.Worlds promises w → ∀ n env,
      evalExpr (W := w) (n + 3) env e = (alloc object >>= fun a => pure (value a))) :
    AllocatingInitializer promises e := by
  constructor
  · intro w hw r fuel env
    if h : fuel < 3 then
      rw [short w fuel env h]
      exact local_outOfFuel
    else
      obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
      rw [run w hw]
      exact (local_alloc _).bind' fun a => local_pure (value a)
  · refine ⟨3, fun w hw fuel env s enough hs => ?_⟩
    obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
    obtain ⟨a, t, allocated, ht, _⟩ := total_alloc (W := w) object s hs
    refine ⟨value a, t, ?_, ht, ?_⟩
    · rw [run w hw, M.bind_apply, allocated]
      rfl
    · exact (alloc_ok allocated).2

private def symbolExpr (text : JSString) : Expr :=
  .call (.prim (.globalRef "Symbol") []) [.str text]

private theorem evalSymbol {w : World}
    (h : w.StableRead (.binding "Symbol") (.identity "intrinsic.Symbol")) (n : Nat) (env : Env) :
    evalExpr (W := w) (n + 3) env (symbolExpr text) = allocSymbol := by
  change
    (readObservedRef (.binding "Symbol") >>= fun f => callFn (n + 2) f .undef [.str text] : M w Val)
      = _
  rw [h.readObservedRef_eq_pure (by decide), M.pure_bind]
  rfl

/-- Only the direct ambient `Symbol` call with a string literal is a candidate.
The same region rule proves zero-argument intrinsic collection constructors and
base classes with intrinsic iterator keys. -/
def check (promises : List HostPromise) (e : Expr) :
    Option (PLift (AllocatingInitializer promises e)) :=
  match e with
  | .call (.prim (.globalRef "Symbol") []) [.str text] =>
    if h : HostPromise.intrinsic .unreplacedSymbol ∈ HostPromise.closure promises then
      some ⟨ofAllocation { proto := none, props := [] } Val.symbol
        (fun _ fuel _ hf => by
          obtain (rfl | rfl | rfl) : fuel = 0 ∨ fuel = 1 ∨ fuel = 2 := by omega
          all_goals rfl)
        (fun _ hw n env => evalSymbol ((HostPromise.closure_worlds hw _ h).1) n env)⟩
    else none
  | .assign target rhs => do
    let ⟨proved⟩ ← FreshPropertyWrite.check (.assign target rhs)
    return ⟨fun w _ => proved.1 w, by
      obtain ⟨bound, completes⟩ := proved.2
      exact ⟨bound, fun w _ => completes w⟩⟩
  | .cls name self ctor members =>
    (classInitializer? promises (.cls name self ctor members)).map fun ⟨frames, completes⟩ => ⟨frames, completes⟩
  | other => do
    let ⟨k, eq, mem⟩ ← HostPromise.newCollection? promises other
    return ⟨eq ▸ ofAllocation (collectionObject k) Val.obj
      (fun _ fuel _ hf => by
        obtain (rfl | rfl | rfl) : fuel = 0 ∨ fuel = 1 ∨ fuel = 2 := by omega
        all_goals rfl)
      (fun _ hw n env => k.evalNew (HostPromise.newCollection_read hw mem) n env)⟩

end AllocatingInitializer

end CoreJS
