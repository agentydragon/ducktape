module

public import EsmSplit.CoreJS.AllocatingInitializer
public import EsmSplit.CoreJS.AllocationShape
public import EsmSplit.CoreJS.FreshReceiver
public import EsmSplit.CoreJS.ReadyCompletion
public import EsmSplit.CoreJS.ScopeKernel

@[expose] public section

namespace CoreJS.FreshPropertyWrite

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

theorem total_allocate : Total (Sized (W := w)) allocate :=
  (total_alloc _).bind fun a _ => (total_initializeObj a _).bind fun _ _ => total_pure _ a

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

end CoreJS.FreshPropertyWrite
