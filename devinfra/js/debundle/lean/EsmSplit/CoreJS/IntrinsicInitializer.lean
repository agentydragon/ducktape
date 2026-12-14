module

public import EsmSplit.CoreJS.AllocatingInitializer
public import EsmSplit.CoreJS.ClassInitializer
public import EsmSplit.CoreJS.FreezeInitializer
public import EsmSplit.CoreJS.FreshEnum
public import EsmSplit.CoreJS.FreshPropertyWrite
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.LiteralValue
public import EsmSplit.CoreJS.ReadyCompletion
public import EsmSplit.CoreJS.RecordInitializer

public section

/-! A checked intrinsic initializer allocates in its running region. Its
ambient reads are stable and effect-free under the given host promises. -/

namespace CoreJS

namespace CollectionKind

@[expose] def newExpr (k : CollectionKind) : Expr :=
  .new (.prim (.globalRef k.global) []) []

private theorem constructEmpty (k : CollectionKind) (fallback : M w Val) :
    constructHost fallback k.identity (.host k.identity) [] =
      (alloc (collectionObject k) >>= fun a => pure (.obj a)) := by
  unfold constructHost
  have notArray : (k.identity == IntrinsicName.array) = false := by cases k <;> decide
  have notRegExp : (k.identity == IntrinsicName.regExp) = false := by cases k <;> decide
  have notProxy : (k.identity == "Proxy") = false := by cases k <;> decide
  simp only [notArray, notRegExp, notProxy, Bool.false_and]
  rw [ofHostHandle?_identity]
  simp

/-- At this evaluation site the global lookup returns the intrinsic without
changing host state. The same binding may have a different value elsewhere. -/
theorem evalNewAt {w : World} {k : CollectionKind} (s : State w)
    (read : w.hostRef (.binding k.global) s.world.state = some (.identity k.identity, s.world.state))
    (n : Nat) (env : Env) :
    evalExpr (W := w) (n + 3) env k.newExpr s =
      (alloc (collectionObject k) >>= fun a => pure (.obj a)) s := by
  have raw : (readHostRef (.binding k.global) : M w Val) s = .ok (.host k.identity) s := by
    simp only [readHostRef, worldAnswer, World.observeRef, read]; rfl
  have look : (readObservedRef (.binding k.global) : M w Val) s = .ok (.host k.identity) s := by
    unfold readObservedRef
    rw [M.bind_apply, raw]
    have noInteger : integerViewRealmAddr? (.host k.identity) = none := by cases k <;> decide
    have noError : errorRealmAddr? (.host k.identity) = none := by cases k <;> decide
    have noFunction : (Val.host k.identity == .host IntrinsicName.functionPrototypeToString) = false :=
      by cases k <;> decide
    simp only [noInteger, noError, noFunction, Option.elim, ite_self, Bool.false_eq_true, if_false]; rfl
  change
    (readObservedRef (.binding k.global) >>= fun ctor => constructTarget (n + 2) ctor ctor [] : M w Val) s = _
  simp only [M.bind_apply, look]
  change constructHost _ k.identity (.host k.identity) [] s = _
  exact congrFun (constructEmpty k _) s

/-- The same linked declaration with the constructor lookup discharged at its
entry state. Keep the region, lexical binding, and declaration kind. -/
@[expose] def allocDecl (k : CollectionKind) (env : Env) (id : Nat) (kind : DeclKind) (name : Name) : M w Flow :=
  inRegion id do
    let value ← (alloc (collectionObject k) >>= fun a => pure (.obj a))
    if kind == .var then writeVar env name value else initVar env name value
    pure .normal

theorem runDeclAt (k : CollectionKind) (s : State w)
    (read : w.hostRef (.binding k.global) s.world.state = some (.identity k.identity, s.world.state))
    (n : Nat) (env : Env) (id : Nat) (kind : DeclKind) (name : Name) :
    runUnit (n + 4) env id (.decl kind name k.newExpr) s = k.allocDecl env id kind name s := by
  have eq := evalNewAt (k := k) (s := {s with region := id + 1}) read n env
  cases kind <;> simp only [runUnit, inRegion, execStmt, allocDecl, M.bind_apply, modifyState, eq]
  all_goals rfl

/-- Replay a direct empty collection declaration as a local allocation only if
the caller can establish the read at this site. Other units run normally.
A recognized constructor with no witness is an error, not a generic fallback. -/
@[expose] def replayStep {w : World} (n : Nat)
    (native? : (k : CollectionKind) → (t : w.σ) → Option
      (PLift (w.hostRef (.binding k.global) t = some (.identity k.identity, t))))
    (u : LinkedUnit) (s : State w) : Except String
      ((r : Res w Flow) ×' Option (Nat × String) × PLift (runUnit (n + 4) u.env u.id u.stmt s = r)) := do
  match stmt : u.stmt with
  | .decl kind name (.new (.prim (.globalRef binding) []) []) =>
    if let some ⟨k, ⟨same⟩⟩ := all.findSome? (fun k =>
        if h : binding = k.global then some (⟨k, ⟨h⟩⟩ : (k : CollectionKind) ×' PLift (binding = k.global))
        else none) then
      let some ⟨read⟩ := native? k s.world.state |
        throw s!"unit {u.id}: cannot discharge the native {binding} lookup at this site"
      return ⟨k.allocDecl u.env u.id kind name s, some (u.id, binding), ⟨by
        rw [stmt, same]; exact k.runDeclAt s read n u.env u.id kind name⟩⟩
  | _ => pure ()
  return ⟨_, none, ⟨rfl⟩⟩

theorem evalNew {w : World} {k : CollectionKind}
    (h : w.StableRead (.binding k.global) (.identity k.identity)) (n : Nat) (env : Env) :
    evalExpr (W := w) (n + 3) env k.newExpr =
      (alloc (collectionObject k) >>= fun a => pure (.obj a)) :=
  funext fun s => evalNewAt s (h s.world.state) n env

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
    (h : w.StableRead (.binding "Symbol") (.identity IntrinsicName.symbol)) (n : Nat) (env : Env) :
    evalExpr (W := w) (n + 3) env (symbolExpr text) = allocSymbol := by
  change
    (readObservedRef (.binding "Symbol") >>= fun f => callFn (n + 2) f .undef [.str text] : M w Val)
      = _
  rw [h.readObservedRef_eq_pure (by decide), pure_bind]
  rfl

private def checkCollection (promises : List HostPromise) (e : Expr) :
    Option (PLift (AllocatingInitializer promises e)) := do
  let ⟨k, eq, mem⟩ ← HostPromise.newCollection? promises e
  return ⟨eq ▸ ofAllocation (collectionObject k) Val.obj
    (fun _ fuel _ hf => by
      obtain (rfl | rfl | rfl) : fuel = 0 ∨ fuel = 1 ∨ fuel = 2 := by omega
      all_goals rfl)
    (fun _ hw n env => k.evalNew (HostPromise.newCollection_read hw mem) n env)⟩

private def checkDataValue (promises : List HostPromise) (e : Expr) :
    Option (PLift (AllocatingInitializer promises e)) :=
  if h : e.literalValue?.isSome then
    some ⟨by
      obtain ⟨v, literal⟩ := Option.isSome_iff_exists.mp h
      constructor
      · intro w _ r fuel env
        cases fuel with
        | zero => exact local_outOfFuel
        | succ n =>
          rw [evalExpr_literalValue literal n env]
          exact local_pure v
      · refine ⟨1, ?_⟩
        intro w _ fuel env s enough sized
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 1 := ⟨fuel - 1, by omega⟩
        exact ⟨v, s, by rw [evalExpr_literalValue literal n env]; rfl, sized, Extends.refl s⟩⟩
  else checkCollection promises e

/-- Only the direct ambient `Symbol` call with a string literal is a candidate.
The same region rule proves zero-argument intrinsic collection constructors,
including in records, and base classes with intrinsic iterator keys. -/
def check (promises : List HostPromise) (e : Expr) :
    Option (PLift (AllocatingInitializer promises e)) :=
  match e with
  | .call (.prim (.globalRef "Symbol") []) [.str text] =>
    if h : HostPromise.intrinsic .unreplacedSymbol ∈ HostPromise.closure promises then
      some ⟨ofAllocation { proto := none, props := [] } (fun a => Val.symbol (.fresh a))
        (fun _ fuel _ hf => by
          obtain (rfl | rfl | rfl) : fuel = 0 ∨ fuel = 1 ∨ fuel = 2 := by omega
          all_goals rfl)
        (fun _ hw n env => evalSymbol ((HostPromise.closure_worlds hw _ h).1) n env)⟩
    else none
  | .callMethod base key args => FreezeInitializer.check promises (.callMethod base key args)
  | .call (.func f) args => FreshEnum.check (.call (.func f) args)
  | .assign target rhs => FreshPropertyWrite.check (.assign target rhs)
  | .cls name self ctor members =>
    (classInitializer? promises (.cls name self ctor members)).map fun ⟨frames, completes⟩ => ⟨frames, completes⟩
  | .obj props => RecordInitializer.check (checkDataValue promises) props
  | other => checkCollection promises other

end AllocatingInitializer

end CoreJS
