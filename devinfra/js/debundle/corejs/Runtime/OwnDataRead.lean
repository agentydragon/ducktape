module

public import CoreJS.Runtime.Property.Access

public section

namespace CoreJS

variable {W : World}

theorem index_lt_objectCount {s : State W} {a : Addr} {o : Obj}
    (hObj : s.objAt a = some o) : a.index < s.objectCount := by
  unfold State.objAt at hObj
  obtain ⟨region, hRegion, hLookup⟩ := Option.bind_eq_some_iff.mp hObj
  have hIndex := (Array.getElem?_eq_some_iff.mp hLookup).1
  rw [State.objectCount, ← Array.foldl_toList, ← List.foldl_map (f := Array.size) (g := (· + ·)), ←
    List.sum_eq_foldl]
  have leSum : ∀ xs : List Nat, region.size ∈ xs → region.size ≤ xs.sum := by
    intro xs hm
    induction xs with
    | nil => contradiction
    | cons x xs ih =>
      simp only [List.mem_cons, List.sum_cons] at hm ⊢
      rcases hm with hx | hxs
      · omega
      · have := ih hxs
        omega
  exact Nat.lt_of_lt_of_le hIndex (leSum _ (List.mem_map_of_mem (f := Array.size)
    (Array.mem_toList_iff.mpr (Array.mem_of_getElem? hRegion))))

theorem State.objectCount_pos_of_objAt {s : State W} {a : Addr} {o : Obj}
    (hObj : s.objAt a = some o) : 0 < s.objectCount :=
  Nat.lt_of_le_of_lt (Nat.zero_le a.index) (index_lt_objectCount hObj)

/-- An observed own property ends both prototype walks at the receiver. -/
private theorem lookup_own {s : State W} {a : Addr} {o : Obj} {key : String} {p : Property}
    (hObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (hp : propertyAt s o key = some (.known (some p))) :
    proxyLookup s a key = none ∧ lookupProp a key s = .ok (some p) s := by
  have noProxy : proxyLookup s a key = none := by
    cases count : s.objectCount with
    | zero => simp [proxyLookup, count, findOnPrototype_zero]
    | succ n => simp [proxyLookup, count, findOnPrototype_succ, hObj, proxyLookupStep, ordinary, hp]
  have hLookup : lookupProp a key s = .ok (some p) s := by
    simp only [lookupProp, noProxy]
    have hCount := State.objectCount_pos_of_objAt hObj
    cases hFuel : s.objectCount with
    | zero => simp [hFuel] at hCount
    | succ n => simp [findProp, hObj, hp, hostConstructorLookup, hostConstructorLookupStep,
        hFuel, findOnPrototype_succ]
  exact ⟨noProxy, hLookup⟩

/-- An own data property resolves on the first lookup step in every world. Reading it
returns its value without calling a getter, traversing the prototype, or mutating the heap. -/
theorem getProp_ownData {s : State W} {a : Addr} {o : Obj} {key : String} {v : Val} {w e c : Bool}
    (call : Call W) (hObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (hp : o.props.lookup (PropertyKey.str key) = some (.data v w e c)) :
    getProp call (.obj a) (.str key) s = .ok v s := by
  obtain ⟨noProxy, hLookup⟩ := lookup_own (key := key) (p := .data v w e c) hObj ordinary
    (by simp only [propertyAt, hp])
  change getFrom call a (.obj a) key s = _
  rw [getFrom_of_noProxy call _ noProxy]
  simp only [getOrdinaryFromWith, M.bind_apply, hLookup]
  rfl

/-- OrdinaryGet calls a local getter with the receiver as its this value. -/
theorem getProp_ownGetter {s : State W} {a g : Addr} {o : Obj} {key : String} {setter : Val} {e c : Bool}
    (call : Call W) (hObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (hp : o.props.lookup (PropertyKey.str key) = some (.accessor (.obj g) setter e c)) :
    getProp call (.obj a) (.str key) s = call (.obj g) (.obj a) [] s := by
  obtain ⟨noProxy, hLookup⟩ := lookup_own (key := key) (p := .accessor (.obj g) setter e c) hObj ordinary
    (by simp only [propertyAt, hp])
  change getFrom call a (.obj a) key s = _
  rw [getFrom_of_noProxy call _ noProxy]
  simp only [getOrdinaryFromWith, M.bind_apply, hLookup]

end CoreJS

end
