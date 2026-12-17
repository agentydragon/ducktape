module

public import EsmSplit.CoreJS.Runtime.Object.Access

public section

namespace CoreJS

variable {W : World}

theorem State.objectCount_pos_of_objAt {s : State W} {a : Addr} {o : Obj}
    (hObj : s.objAt a = some o) : 0 < s.objectCount := by
  unfold State.objAt at hObj
  obtain ⟨region, hRegion, hLookup⟩ := Option.bind_eq_some_iff.mp hObj
  have hIndex := (Array.getElem?_eq_some_iff.mp hLookup).1
  rw [State.objectCount, ← Array.foldl_toList, ← List.foldl_map (f := Array.size) (g := (· + ·)), ←
    List.sum_eq_foldl]
  exact
    List.sum_pos_iff_exists_pos_nat.mpr
      ⟨region.size,
        List.mem_map_of_mem (f := Array.size)
          (Array.mem_toList_iff.mpr (Array.mem_of_getElem? hRegion)),
        Nat.zero_lt_of_lt hIndex⟩

/-- An own data property resolves on the first lookup step in every world. Reading it
returns its value without calling a getter, traversing the prototype, or mutating the heap. -/
theorem getProp_ownData {s : State W} {a : Addr} {o : Obj} {key : String} {v : Val} {w e c : Bool}
    (call : Call W) (hObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (hp : o.props.lookup (PropertyKey.str key) = some (.data v w e c)) :
    getProp call (.obj a) (.str key) s = .ok v s := by
  have noProxy : proxyLookup s a key = none := by
    cases count : s.objectCount with
    | zero => simp [proxyLookup, count, findOnPrototype]
    | succ n => simp [proxyLookup, count, findOnPrototype, hObj, proxyLookupStep, ordinary, propertyAt, hp]
  have hLookup : lookupProp a key s = .ok (some (.data v w e c)) s := by
    simp only [lookupProp, noProxy]
    have hCount := State.objectCount_pos_of_objAt hObj
    cases hFuel : s.objectCount with
    | zero => simp [hFuel] at hCount
    | succ n => simp [findProp, propertyAt, hObj, hp, hostConstructorLookup, hostConstructorLookupStep,
        hFuel, findOnPrototype]
  change getFrom call a (.obj a) key s = _
  rw [getFrom_of_noProxy call _ noProxy]
  simp only [getOrdinaryFromWith, M.bind_apply, hLookup]
  rfl

end CoreJS

end
