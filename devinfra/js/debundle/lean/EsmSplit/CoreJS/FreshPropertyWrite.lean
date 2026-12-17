module

public import EsmSplit.CoreJS.AllocatingInitializer
public import EsmSplit.CoreJS.ReadyCompletion
public import EsmSplit.CoreJS.ScopeKernel

@[expose] public section

namespace CoreJS.FreshPropertyWrite

def emptyObject : Obj := { proto := some objectProto, props := [] }

def withoutPrototype (o : Obj) : Obj := { o with proto := none }

def literal : Expr := .obj [.proto .null]

def allocate : M w Addr := do
  let a ← alloc emptyObject
  initializeObj a withoutPrototype
  return a

structure Created (s t : State w) (a : Addr) : Prop where
  fresh : s.objAt a = none
  object : t.objAt a = some { proto := none, props := [] }
  extendsState : Extends s t
  region : a.region = s.region

theorem created {s t : State w} {a : Addr} (h : allocate s = .ok a t) : Created s t a := by
  obtain ⟨_, mid, allocates, rest⟩ := bind_ok h
  obtain ⟨u, _, modifies, eq⟩ := bind_ok rest
  cases eq
  cases u
  have fresh := (alloc_ok allocates).1
  have extended := (alloc_ok allocates).2
  have current := (alloc_region allocates).trans extended.region.symm
  have keep := initializeObj_keeps _ withoutPrototype extended fresh
  rw [modifies] at keep
  simp only [initializeObj, current, ↓reduceIte] at modifies
  exact ⟨fresh, modifyObj_self (alloc_objAt allocates) modifies, keep, alloc_region allocates⟩

theorem local_allocate : Local r (fun _ => False) (allocate : M w Addr) := by
  refine (local_alloc _).bind fun a ⟨s, t, hr, ha⟩ => ?_
  exact (local_initializeObj ((alloc_region ha).trans hr) _).bind' fun _ => local_pure _

theorem total_allocate : Total (Sized (W := w)) allocate :=
  (total_alloc _).bind fun a _ => (total_initializeObj a _).bind fun _ _ => total_pure _ a

def insertField (k : PropertyKey) (v : Val) (o : Obj) : Obj :=
  { o with props := setOwn o.props k (.data v true true true) }

/-- On an extensible ordinary receiver with no prototype and no own key, the
first strict assignment inserts an own data property. Its lookup cannot call
a setter. The ordinary write guard still applies. -/
theorem setFrom_nullProto {w : World} {s : State w} {a : Addr} {o : Obj} (call : Call w)
    (k : PropertyKey) (v : Val) (atReceiver : s.objAt a = some o)
    (proto : o.proto = none) (noProxy : o.proxy = none) (absent : o.props.lookup k = none)
    (ordinary : o.array = false) (noView : o.integerView = none) (extensible : o.extensible = true) :
    setFrom call a (.obj a) k v s = writeObj a (insertField k v) s := by
  have lookup : lookupProp a k s = .ok none s := by
    cases count : s.objectCount with
    | zero => simp [lookupProp, proxyLookup, hostConstructorLookup, count, findOnPrototype, findProp]
    | succ n => simp [lookupProp, proxyLookup, hostConstructorLookup, hostConstructorLookupStep, count, findOnPrototype, proxyLookupStep,
        findProp, atReceiver, propertyAt, absent, noView, noProxy, proto]
  have ordinaryMiss : missingIntegerIndexOwner s a k = none := by
    unfold missingIntegerIndexOwner
    split
    · cases s.objectCount <;> simp [findOnPrototype, atReceiver, noView, proto]
    · rfl
  simp only [setFrom, ordinarySetOutcome, SetOutcome.requireSuccess, M.bind_apply, lookup, inspectMissingIntegerIndex, ordinaryMiss, setOnReceiverOutcome, getNonProxyObj, atReceiver, noProxy, Option.isSome_none, Bool.false_eq_true, ↓reduceIte, absent,
    ordinarySetWithOwnDescriptorReceiver, defineOwnForSet, defineOwnWith, extensible, Bool.not_true,
    ordinary, Bool.false_and, Bool.false_eq_true, ↓reduceIte,
    ownIndexWrite, noView, Option.isSome_none, Bool.false_and, Option.isNone_some, Option.getD_some]
  change ((writeObj a (insertField k v) >>= fun _ => pure SetOutcome.applied) >>=
    SetOutcome.requireSuccess) s = writeObj a (insertField k v) s
  simp only [M.bind_apply]
  cases writeObj a (insertField k v) s <;> rfl

def expression (key value : JSString) : Expr :=
  .assign (.member literal (.str key)) (.str value)

private def run (k : PropertyKey) (v : Val) : M w Val := do
  let a ← allocate
  writeObj a (insertField k v)
  pure v

private theorem eval_write (env : Env) (n : Nat) {text : JSString} {key : String}
    (decodes : text.toString? = some key) (value : JSString) :
    evalExpr (W := w) (n + 5) env (expression text value) = run (.str key) (.str value) := by
  simp only [expression, literal, evalExpr, evalTarget, evalProps, pure_bind, bind_assoc, run, allocate]
  apply M.bind_congr_ok
  intro s a s1 allocates
  have current := (alloc_region allocates).trans (alloc_ok allocates).2.region.symm
  simp only [M.bind_apply, initializeObj, current, ↓reduceIte, modifyObj]
  let s2 : State w := { s1 with heap := s1.heap.modify s1.region (·.modify a.index withoutPrototype) }
  have modified : modifyObj a withoutPrototype s1 = .ok () s2 := by
    simp only [modifyObj, current, s2]
  have receiver := modifyObj_self (alloc_objAt allocates) modified
  have directProxy : inspectProxy (.obj a) s2 = .ok none s2 := by
    simp [inspectProxy, State.proxyOf, receiver, withoutPrototype]
  have noProxyLookup : proxyLookup s2 a (.str key) = none := by
    cases count : s2.objectCount with
    | zero => simp [proxyLookup, count, findOnPrototype]
    | succ n =>
      simp [proxyLookup, count, findOnPrototype, proxyLookupStep, propertyAt, receiver, withoutPrototype]
  have inspectLookup : inspectProxyLookup a (.str key) s2 = .ok none s2 := by
    simp [inspectProxyLookup, noProxyLookup]
  have get : getNonProxyObj a s2 = .ok (withoutPrototype emptyObject) s2 := by
    simp [getNonProxyObj, receiver, withoutPrototype, emptyObject]
  change (setProp (callFn (n + 4)) (.obj a) (.str text) (.str value) >>= fun _ => pure (Val.str value)) s2 =
    (writeObj a (insertField (.str key) (.str value)) >>= fun _ => pure (Val.str value)) s2
  have step : setProp (callFn (n + 4)) (.obj a) (.str text) (.str value) s2 =
      writeObj a (insertField (.str key) (.str value)) s2 := by
    have dispatch :
        setFromWith (callFn (n + 4)) a (.obj a) (.str key) (.str value) s2 =
          setFrom (callFn (n + 4)) a (.obj a) (.str key) (.str value) s2 := by
      change setFromWithFuel proxySetDispatchLimit (callFn (n + 4)) a (.obj a) (.str key) (.str value) s2 = _
      rw [setFromWithFuel.eq_1]
      rw [setFromWithOutcomeFuel.eq_1]
      simp only [M.bind_apply, inspectLookup, directProxy, setFrom]
    simp only [setProp, M.bind_apply, toKey_literal decodes, directProxy, get, withoutPrototype, emptyObject,
      Obj.integerView, ObjKind.integerView?]
    rw [dispatch]
    exact setFrom_nullProto _ _ _ receiver rfl rfl rfl rfl rfl rfl
  simp only [M.bind_apply, step]

theorem frames {text : JSString} {key : String} (decodes : text.toString? = some key)
    (value : JSString) (r fuel : Nat) (env : Env) :
    Local r (fun _ => False) (evalExpr (W := w) fuel env (expression text value)) := by
  match fuel with
  | 0 | 1 | 2 => exact local_outOfFuel
  | 3 | 4 =>
    simp only [expression, literal, evalExpr, evalTarget, evalProps, pure_bind, bind_assoc]
    apply (local_alloc _).bind'
    intro a
    exact local_outOfFuel
  | n + 5 =>
    rw [eval_write env n decodes]
    apply local_allocate.bind
    rintro a ⟨s, t, hr, ha⟩
    exact (local_writeObj ((created ha).region.trans hr) _).bind' fun _ => local_pure _

theorem completes {text : JSString} {key : String} (decodes : text.toString? = some key)
    (value : JSString) (n : Nat) (env : Env) (s : State w) (hs : Sized s) :
    ∃ v t, evalExpr (n + 5) env (expression text value) s = .ok v t ∧ Sized t ∧ Extends s t := by
  rw [eval_write env n decodes]
  obtain ⟨a, t, ha, ht, _⟩ := total_allocate s hs
  have receiver := created ha
  have region : a.region ≠ 0 := receiver.region ▸ hs.2.2
  let f := Obj.withWrite (insertField (.str key) (.str value))
  obtain ⟨_, final, hw, hfinal, _⟩ := total_modifyObj a f t ht
  have kept := modifyObj_keeps a f receiver.extendsState receiver.fresh
  rw [hw] at kept
  refine ⟨.str value, final, ?_, hfinal, kept⟩
  simp only [run, M.bind_apply, ha, writeObj_of_region region, show Obj.withWrite _ = f from rfl, hw]
  rfl

/-- This assignment creates its own receiver. Every linked position evaluates
the prototype initializer before putting the field, with no intervening call. -/
def check {promises : List HostPromise} (e : Expr) : Option (PLift (AllocatingInitializer promises e)) :=
  match e with
  | .assign (.member (.obj [.proto .null]) (.str key)) (.str value) =>
    match h : key.toString? with
    | none => none
    | some name =>
      some ⟨⟨fun _ _ => frames h value, 5, fun _ _ fuel env s enough hs => by
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 5 := ⟨fuel - 5, by omega⟩
        exact completes h value n env s hs⟩⟩
  | _ => none

end CoreJS.FreshPropertyWrite
