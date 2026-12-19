module

public import EsmSplit.CoreJS.AllocatingInitializer
public import EsmSplit.CoreJS.AllocationShape
public import EsmSplit.CoreJS.ClassInitializer
public import EsmSplit.CoreJS.EvalLiteralValue
public import EsmSplit.CoreJS.FreezeInitializer
public import EsmSplit.CoreJS.FreshEnum
public import EsmSplit.CoreJS.FreshPropertyWrite
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.ReadyCompletion
public import EsmSplit.CoreJS.RecordInitializer

public section

/-! A checked intrinsic initializer allocates in its running region. Its
ambient reads are stable and effect-free under the given host promises. -/

namespace CoreJS

namespace CollectionKind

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
    exact readHostRef_direct s read
  have look : (readObservedRef (.binding k.global) : M w Val) s = .ok (.host k.identity) s := by
    unfold readObservedRef
    rw [M.bind_apply, raw]
    have noInteger : integerViewRealmAddr? (.host k.identity) = none := by cases k <;> decide
    have noError : errorRealmAddr? (.host k.identity) = none := by cases k <;> decide
    have noFunction : (Val.host k.identity == .host IntrinsicName.functionPrototypeToString) = false :=
      by cases k <;> decide
    simp only [noInteger, noError, noFunction, Option.elim, ite_self, Bool.false_eq_true, ite_false]; rfl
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

/-- Inspect the live host read at this site before executing a direct empty
collection declaration. A recognized constructor with no witness is an
error, even when an effectful getter would return the original identity. -/
@[expose] def checkSite {w : World}
    (native? : (k : CollectionKind) → (t : w.σ) → Option
      (PLift (w.hostRef (.binding k.global) t = some (.identity k.identity, t))))
    (u : LinkedUnit) (s : State w) : Except String (Option (Nat × String)) := do
  if let .decl _ _ (.new (.prim (.globalRef binding) []) []) := u.stmt then
    if let some k := all.find? (fun k => binding == k.global) then
      let some _ := native? k s.world.state |
        throw s!"unit {u.id}: cannot discharge the native {binding} lookup at this site"
      return some (u.id, binding)
  return none

theorem evalNew {w : World} {k : CollectionKind}
    (h : w.StableRead (.binding k.global) (.identity k.identity)) (n : Nat) (env : Env) :
    evalExpr (W := w) (n + 3) env k.newExpr =
      (alloc (collectionObject k) >>= fun a => pure (.obj a)) :=
  funext fun s => evalNewAt s (h s.world.state) n env

end CollectionKind

namespace HostPromise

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

private theorem collection {ps k} (mem : HostPromise.unreplacedCollection k ∈ HostPromise.closure ps) :
    AllocatingInitializer ps k.newExpr :=
  ofAllocation (collectionObject k) Val.obj
    (fun _ fuel _ hf => by
      obtain (rfl | rfl | rfl) : fuel = 0 ∨ fuel = 1 ∨ fuel = 2 := by omega
      all_goals rfl)
    (fun _ hw n env => k.evalNew (HostPromise.newCollection_read hw mem) n env)

private theorem dataValue {ps e} (data : InitialData ps e) : AllocatingInitializer ps e := by
  cases data with
  | collection mem => exact collection mem
  | literal h =>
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
      exact ⟨v, s, by rw [evalExpr_literalValue literal n env]; rfl, sized, Extends.refl s⟩

theorem ofShape {ps e} (shape : AllocationShape ps e) : AllocatingInitializer ps e := by
  cases shape with
  | symbol text h =>
    exact ofAllocation { proto := none, props := [] } (fun a => Val.symbol (.fresh a))
      (fun _ fuel _ hf => by
        obtain (rfl | rfl | rfl) : fuel = 0 ∨ fuel = 1 ∨ fuel = 2 := by omega
        all_goals rfl)
      (fun _ hw n env => evalSymbol ((HostPromise.closure_worlds hw _ h).1) n env)
  | freeze mem total alloc reads keys => exact FreezeInitializer.checked mem total alloc reads keys
  | enumInit padded fn p value valid =>
    exact ⟨fun _ _ r fuel env => FreshEnum.frames padded env fn p valid fuel r, 8,
      fun _ _ fuel env s enough hs => by
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 8 := ⟨fuel - 8, by omega⟩
        exact FreshEnum.completes padded env fn p valid n s hs⟩
  | write value valid =>
    exact ⟨fun _ _ => FreshPropertyWrite.frames valid value, 5, fun _ _ fuel env s enough hs => by
      obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 5 := ⟨fuel - 5, by omega⟩
      exact FreshPropertyWrite.completes valid value n env s hs⟩
  | @cls name self ctor ms valid mem =>
    exact ⟨fun _ hw => classInitializer_local ((HostPromise.closure_worlds hw _ mem).1) valid,
      ms.length + 4, fun _ hw fuel env s enough hs =>
        classInitializer_completes ((HostPromise.closure_worlds hw _ mem).1) valid env fuel enough s hs⟩
  | record fields unique => exact RecordInitializer.checked dataValue fields unique
  | collection mem => exact collection mem

def check (promises : List HostPromise) (e : Expr) : Option (PLift (AllocatingInitializer promises e)) :=
  (allocationShape? promises e).map fun ⟨shape⟩ => ⟨ofShape shape⟩

end AllocatingInitializer

end CoreJS
